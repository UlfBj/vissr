/**
* (C) 2024 Ford Motor Company
*
* All files and artifacts are licensed under the provisions of the license provided by the LICENSE file in this repository.
*
**/

package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/akamensky/argparse"
	"github.com/bradfitz/gomemcache/memcache"
	"github.com/covesa/vissr/utils"
	"github.com/covesa/vissr/utils/sqlitedb"
	"github.com/go-redis/redis"
)

// mapString returns m[key] as a string. Returns "", false on absent, nil, or wrong type.
// Used throughout to replace the unchecked .(string) assertions that previously
// panicked the feeder on any malformed message from the server.
func mapString(m map[string]interface{}, key string) (string, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return "", false
	}
	s, ok := v.(string)
	if !ok {
		return "", false
	}
	return s, true
}

// The actions of the messages on the channels to and from the vehicle interface manager
// (section 8.4.1 of the southbound API specification). The empty action is a write, which
// is all that there was before the actions were introduced.
const (
	ActionWrite     = ""          // feeder to vehicle: set the signal. Vehicle to feeder: a report of the signal
	ActionRead      = "read"      // feeder to vehicle: report the value of the signal now
	ActionSubscribe = "subscribe" // feeder to vehicle: report all signals, at the pace of the vehicle side
)

// DomainData is the unit of data on the channels to and from the vehicle interface manager.
type DomainData struct {
	Name   string
	Value  string
	Action string // one of the Action constants. Only the feeder sends read and subscribe.
}

type FeederMap struct {
	MapIndex     uint16
	Name         string
	Type         int8
	Datatype     int8
	ConvertIndex uint16
}

type ConfigData struct {
	Name     string   `json:"name"`
	InfoType string   `json:"infotype"`
	Scope    []string `json:"scope"`
}

var scalingDataList []string

var redisClient *redis.Client
var memcacheClient *memcache.Client
var dbHandle *sql.DB
var stateDbType string

var notificationList []string

func fileExists(filename string) bool {
	info, err := os.Stat(filename)
	if err != nil {
		// Treat any stat error (IsNotExist, permission denied, etc.) as "missing"
		// so callers don't have to distinguish. Pre-fix this nil-deref'd info on
		// a non-IsNotExist error.
		return false
	}
	return !info.IsDir()
}

func readscalingDataList(listFilename string) []string {
	if !fileExists(listFilename) {
		utils.Error.Printf("readscalingDataList: The file %s does not exist.", listFilename)
		return nil
	}
	data, err := os.ReadFile(listFilename)
	if err != nil {
		utils.Error.Printf("readscalingDataList:Error reading %s: %s", listFilename, err)
		return nil
	}
	var convertData []string
	err = json.Unmarshal([]byte(data), &convertData)
	if err != nil {
		utils.Error.Printf("readscalingDataList:Error unmarshal json=%s", err)
		return nil
	}
	return convertData
}

func readFeederConfig(configFilename string) ConfigData {
	var configData ConfigData
	data, err := os.ReadFile(configFilename)
	if err != nil {
		utils.Error.Printf("Could not open %s for reading feeder config data", configFilename)
		configData.InfoType = "error"
		return configData
	}
	err = json.Unmarshal([]byte(data), &configData)
	if err != nil {
		utils.Error.Printf("readFeederConfig:Error unmarshal json=%s", err)
		configData.InfoType = "error"
		return configData
	}
	configData.InfoType = "Data" // The only supported information type
	return configData
}

func readFeederMap(mapFilename string) []FeederMap {
	var feederMap []FeederMap
	treeFp, err := os.OpenFile(mapFilename, os.O_RDONLY, 0644)
	if err != nil {
		utils.Error.Printf("Could not open %s for reading map data: %v", mapFilename, err)
		return nil
	}
	defer treeFp.Close()
	for {
		mapElement, ok := readElement(treeFp)
		if !ok || mapElement.Name == "" {
			break
		}
		feederMap = append(feederMap, mapElement)
	}
	// Sort by Name so callers using sort.Search work correctly.
	sort.Slice(feederMap, func(i, j int) bool { return feederMap[i].Name < feederMap[j].Name })
	return feederMap
}

// readElement reads one FeederMap entry. Returns (zero, false) on short/corrupt
// read so the caller stops cleanly instead of inheriting a half-populated element.
func readElement(treeFp *os.File) (FeederMap, bool) {
	var feederMap FeederMap
	mapIndex, ok := readUint16(treeFp)
	if !ok {
		return feederMap, false
	}
	feederMap.MapIndex = mapIndex

	nameLen, ok := readUint8(treeFp)
	if !ok {
		return feederMap, false
	}
	nameBytes, ok := readBytes(uint32(nameLen), treeFp)
	if !ok {
		return feederMap, false
	}
	feederMap.Name = string(nameBytes)

	typeByte, ok := readUint8(treeFp)
	if !ok {
		return feederMap, false
	}
	feederMap.Type = int8(typeByte)

	dataTypeByte, ok := readUint8(treeFp)
	if !ok {
		return feederMap, false
	}
	feederMap.Datatype = int8(dataTypeByte)

	convertIndex, ok := readUint16(treeFp)
	if !ok {
		return feederMap, false
	}
	feederMap.ConvertIndex = convertIndex
	return feederMap, true
}

// MaxReadBytes caps per-call allocation so a corrupt file with a large
// length prefix cannot trigger a multi-GiB allocation.
const MaxReadBytes = 1 << 20 // 1 MiB

func readBytes(numOfBytes uint32, treeFp *os.File) ([]byte, bool) {
	if numOfBytes == 0 {
		return nil, true
	}
	if numOfBytes > MaxReadBytes {
		utils.Error.Printf("readBytes: refusing to allocate %d bytes (cap=%d)", numOfBytes, MaxReadBytes)
		return nil, false
	}
	buf := make([]byte, numOfBytes)
	if _, err := io.ReadFull(treeFp, buf); err != nil {
		if err != io.EOF && err != io.ErrUnexpectedEOF {
			utils.Error.Printf("readBytes: read failed: %v", err)
		}
		return nil, false
	}
	return buf, true
}

func readUint8(treeFp *os.File) (uint8, bool) {
	buf, ok := readBytes(1, treeFp)
	if !ok {
		return 0, false
	}
	return buf[0], true
}

func readUint16(treeFp *os.File) (uint16, bool) {
	buf, ok := readBytes(2, treeFp)
	if !ok {
		return 0, false
	}
	return uint16(buf[1])*256 + uint16(buf[0]), true
}

func deSerializeUInt(buf []byte) interface{} {
	switch len(buf) {
	case 1:
		var intVal uint8
		intVal = (uint8)(buf[0])
		return intVal
	case 2:
		var intVal uint16
		intVal = (uint16)((uint16)((uint16)(buf[1])*256) + (uint16)(buf[0]))
		return intVal
	case 4:
		var intVal uint32
		intVal = (uint32)((uint32)((uint32)(buf[3])*16777216) + (uint32)((uint32)(buf[2])*65536) + (uint32)((uint32)(buf[1])*256) + (uint32)(buf[0]))
		return intVal
	default:
		utils.Error.Printf("Buffer length=%d is of an unknown size", len(buf))
		return nil
	}
}

func feederRegister(regSockFile string, configData ConfigData) string {
	conn, err := net.Dial("unix", regSockFile)
	if err != nil {
		utils.Error.Printf("feederRegister:Failed to UDS connect to the server. Err=%s", err)
		return ""
	}
	defer conn.Close()
	request := `{"action": "reg", "name": "` + configData.Name + `"}`
	if _, err := conn.Write([]byte(request)); err != nil {
		utils.Error.Printf("feederRegister:Write failed, err = %s", err)
		return ""
	}
	buf := make([]byte, 512)
	n, err := conn.Read(buf)
	if err != nil {
		utils.Error.Printf("feederRegister:Read failed, err = %s", err)
		return ""
	}
	utils.Info.Printf("feederRegister:Reg response from server: %s", string(buf[:n]))
	var responseMap map[string]interface{}
	if err := json.Unmarshal(buf[:n], &responseMap); err != nil {
		utils.Error.Printf("feederRegister:Unmarshal error=%s", err)
		return ""
	}
	action, ok := mapString(responseMap, "action")
	if !ok {
		utils.Error.Printf("feederRegister:Missing/invalid action field in response")
		return ""
	}
	if action == "error" {
		utils.Error.Printf("feederRegister:Server responded with error")
		return ""
	}
	sockfile, ok := mapString(responseMap, "sockfile")
	if !ok {
		utils.Error.Printf("feederRegister:Missing/invalid sockfile field in response")
		return ""
	}
	return sockfile
}

func initVSSInterfaceMgr(inputChan chan DomainData, outputChan chan DomainData, configData ConfigData) {
	sockFile := feederRegister("/var/tmp/vissv2/feederReg.sock", configData)
	os.Remove(sockFile)
	listener, err := net.Listen("unix", sockFile)
	if err != nil {
		utils.Error.Printf("initVSSInterfaceMgr:UDS listen failed, err = %s", err)
		os.Exit(-1)
	}
	conn, err := listener.Accept()
	if err != nil {
		utils.Error.Printf("initVSSInterfaceMgr:UDS accept failed, err = %s", err)
		os.Exit(-1)
	}
	udsChan := make(chan string)
	go udsReader(conn, inputChan, udsChan, configData)
	go udsWriter(conn, udsChan)
	for {
		select {
		case outData := <-outputChan:
			if len(outData.Name) == 0 {
				continue
			}
			status := statestorageSet(outData.Name, outData.Value, utils.GetRfcTime())
			if status != 0 {
				utils.Error.Printf("initVSSInterfaceMgr():State storage write failed")
			} else {
				if onNotificationList(outData.Name) != -1 {
					message := `{"action": "subscription", "path":"` + outData.Name + `"}`
					udsChan <- message
					utils.Info.Printf("Server notified that data written to %s", outData.Name)
				}
			}
		}
	}
}

// statestorageSet writes the datapoint to the configured state storage and returns 0 on
// success and -1 on failure (also if no state storage is configured).
func statestorageSet(path string, val string, ts string) int {
	var err error
	switch stateDbType {
	case "sqlite":
		err = sqliteSet(dbHandle, path, val, ts)
	case "redis":
		err = redisSet(redisClient, path, val, ts)
	case "memcache":
		err = memcacheSet(memcacheClient, path, val, ts)
	default:
		return -1
	}
	if err != nil {
		utils.Error.Printf("statestorageSet: write to %s state storage failed for %q, err = %s", stateDbType, path, err)
		return -1
	}
	return 0
}

// The per backend writers take the storage handle as a parameter so that they can be
// tested against a temporary database or a fake server instead of the process wide ones.

// sqliteSet updates the current value and time stamp of path in the VSS_MAP table.
// Note that a path that has no row in the table is not an error: the update then matches
// no row and nothing is stored.
func sqliteSet(db *sql.DB, path string, val string, ts string) error {
	if db == nil { // main only logs, and carries on, if the database file is missing
		return fmt.Errorf("sqlite state storage not initialised")
	}
	stmt, err := db.Prepare("UPDATE VSS_MAP SET c_value=?, c_ts=? WHERE `path`=?")
	if err != nil {
		return fmt.Errorf("could not prepare for statestorage updating: %w", err)
	}
	defer stmt.Close()
	if _, err = stmt.Exec(val, ts, path); err != nil {
		return fmt.Errorf("could not update statestorage: %w", err)
	}
	return nil
}

// redisSet stores the datapoint, as {"value":..., "ts":...}, under the key path.
func redisSet(client *redis.Client, path string, val string, ts string) error {
	if client == nil {
		return fmt.Errorf("redis state storage not initialised")
	}
	dp, err := marshalDatapointJSON(val, ts)
	if err != nil {
		return fmt.Errorf("marshal error: %w", err)
	}
	return client.Set(path, dp, time.Duration(0)).Err()
}

// memcacheSet stores the datapoint, as {"value":..., "ts":...}, under the key path.
func memcacheSet(client *memcache.Client, path string, val string, ts string) error {
	if client == nil {
		return fmt.Errorf("memcache state storage not initialised")
	}
	dp, err := marshalDatapointJSON(val, ts)
	if err != nil {
		return fmt.Errorf("marshal error: %w", err)
	}
	return client.Set(&memcache.Item{Key: path, Value: []byte(dp)})
}

// marshalDatapointJSON encodes the {"value":..., "ts":...} datapoint using
// encoding/json so values containing quotes / backslashes / control chars
// can't produce malformed JSON. The pre-fix string-concat path corrupted
// any value with a `"` in it.
func marshalDatapointJSON(val, ts string) (string, error) {
	b, err := json.Marshal(map[string]string{"value": val, "ts": ts})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// inFeederScope tells if testpath is in the scope of the feeder. A path is in the scope if it is
// equal to a scope entry, or is below it. The comparison is on whole path segments (southbound API
// 5.4), so the scope "Vehicle" includes "Vehicle.Speed" but not "VehicleX.Speed" (D14).
func inFeederScope(testpath string, scope []string) bool {
	for i := 0; i < len(scope); i++ {
		scopepath := scope[i]
		if len(scopepath) == 0 {
			continue
		}
		if testpath == scopepath || strings.HasPrefix(testpath, scopepath+".") {
			utils.Info.Printf("%s in scope=%s", testpath, scopepath)
			return true
		}
	}
	utils.Info.Printf("%s not in scope", testpath)
	return false
}

// processFeederServerMessage handles a single decoded server message
// (one JSON object received over the feeder's UDS connection).
// Extracted from udsReader's inline action-switch so the per-action
// behaviour (set / subscribe / unsubscribe / update) can be unit-
// tested independently of the goroutine / socket machinery.
//
// Safety fixes applied: all bare type assertions replaced with comma-ok
// form; blocking channel sends replaced with non-blocking select/default;
// unsubscribe now deletes from notificationList (not pathList) index.
func processFeederServerMessage(serverMessageMap map[string]interface{}, inputChan chan DomainData, udsChan chan string, configData ConfigData) {
	action, ok := mapString(serverMessageMap, "action")
	if !ok {
		utils.Error.Printf("processFeederServerMessage: missing/invalid action field")
		return
	}
	switch action {
	case "set":
		dataMap, ok := serverMessageMap["data"].(map[string]interface{})
		if !ok {
			utils.Error.Printf("processFeederServerMessage: set message missing/invalid data field")
			return
		}
		domainData, ts, ok := splitToDomainDataAndTs(dataMap)
		if !ok {
			return
		}
		if inFeederScope(domainData.Name, configData.Scope) {
			if mongoSinkInst != nil {
				mongoSinkInst.Write(domainData.Name, domainData.Value, setGrouper.GroupTs(ts, time.Now()))
			}
			select {
			case inputChan <- domainData:
			default:
				utils.Error.Printf("processFeederServerMessage: inputChan full, dropping set for %q", domainData.Name)
			}
		}
	case "subscribe":
		pathList, ok := serverMessageMap["path"].([]interface{})
		if !ok {
			utils.Error.Printf("processFeederServerMessage: subscribe missing/invalid path array")
			return
		}
		addNotifications(pathList)
		select {
		case udsChan <- `{"action": "subscribe", "status": "ok"}`:
		default:
			utils.Error.Printf("processFeederServerMessage: udsChan full, subscribe response dropped")
		}
	case "unsubscribe":
		pathList, ok := serverMessageMap["path"].([]interface{})
		if !ok {
			utils.Error.Printf("processFeederServerMessage: unsubscribe missing/invalid path array")
			return
		}
		removeNotifications(pathList)
	case "update":
		defaultArray, ok := serverMessageMap["defaultList"].([]interface{})
		if !ok {
			utils.Error.Printf("processFeederServerMessage: update missing/invalid defaultList array")
			return
		}
		for i := 0; i < len(defaultArray); i++ {
			elem, ok := defaultArray[i].(map[string]interface{})
			if !ok {
				utils.Error.Printf("processFeederServerMessage: update element %d not an object", i)
				continue
			}
			path, _ := mapString(elem, "path")
			defVal, _ := mapString(elem, "default")
			if path == "" {
				continue
			}
			// All feeders get the defaults of all trees, a feeder must only write the ones that
			// it is responsible for (southbound API 6.2, D17).
			if !inFeederScope(path, configData.Scope) {
				continue
			}
			statestorageSet(path, defVal, utils.GetRfcTime())
		}
	default:
		utils.Error.Printf("processFeederServerMessage: action unknown = %s", action)
	}
}

// udsReader reads newline-delimited JSON messages from the server over the
// feeder's UDS connection. UDS SOCK_STREAM sockets, like TCP, do not
// preserve message boundaries: two back-to-back server writes (e.g. the two
// "set" messages emitted for a VISSv3.2 multi-set request) can arrive
// concatenated in a single Read(), as "{...}{...}" with no separator, which
// previously made json.Unmarshal fail on the trailing data and silently
// dropped both messages. udsWriter (both here and on the server side) now
// terminates every message with '\n', and bufio.Scanner's default
// bufio.ScanLines split function reassembles partial reads and splits
// coalesced ones on that delimiter, so each Scan() yields exactly one
// message regardless of how the underlying reads were chunked.
func udsReader(conn net.Conn, inputChan chan DomainData, udsChan chan string, configData ConfigData) {
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 8192), MaxReadBytes)
	for scanner.Scan() {
		message := scanner.Bytes()
		if len(message) == 0 {
			continue
		}
		utils.Info.Printf("udsReader:Message from server: %s", string(message))
		handleServerMessage(message, inputChan, udsChan, configData)
	}
	if err := scanner.Err(); err != nil {
		utils.Error.Printf("udsReader:Read failed, err = %s", err)
	}
}

// handleServerMessage parses one UDS message and dispatches by action. Extracted
// from udsReader so the dispatch logic is unit-testable and every type assertion
// uses comma-ok form. Pre-fix, ~10 bare type assertions on attacker-controlled
// JSON panicked the feeder.
func handleServerMessage(raw []byte, inputChan chan DomainData, udsChan chan string, configData ConfigData) {
	var serverMessageMap map[string]interface{}
	if err := json.Unmarshal(raw, &serverMessageMap); err != nil {
		utils.Error.Printf("udsReader:Unmarshal error=%s", err)
		return
	}
	_, ok := mapString(serverMessageMap, "action")
	if !ok {
		utils.Error.Printf("udsReader:Message missing/invalid action field")
		return
	}
	processFeederServerMessage(serverMessageMap, inputChan, udsChan, configData)
}

// addNotifications appends each string element of pathList to notificationList
// unless already present. Non-string elements are skipped.
func addNotifications(pathList []interface{}) {
	for i := 0; i < len(pathList); i++ {
		p, ok := pathList[i].(string)
		if !ok {
			utils.Error.Printf("addNotifications: element %d not a string", i)
			continue
		}
		if onNotificationList(p) == -1 {
			notificationList = append(notificationList, p)
		}
	}
}

// removeNotifications drops each path in pathList from notificationList.
// Bug fix: pre-fix code did slices.Delete(notificationList, i, i+1) using the
// input-pathList index i instead of the matching index in notificationList,
// deleting the wrong element. It also never decremented i after deletion so
// shifted entries were skipped.
func removeNotifications(pathList []interface{}) {
	for i := 0; i < len(pathList); i++ {
		p, ok := pathList[i].(string)
		if !ok {
			utils.Error.Printf("removeNotifications: element %d not a string", i)
			continue
		}
		idx := onNotificationList(p)
		if idx == -1 {
			continue
		}
		notificationList = slices.Delete(notificationList, idx, idx+1)
	}
}

// udsWriter writes messages from udsChan to the server over the feeder's UDS
// connection, terminating each with '\n' so the server's line-delimited
// reader (see serviceMgr's feederReader) can tell where one message ends
// and the next begins on the stream socket. See udsReader for why this
// delimiter is required.
//
// udsWriter returns, and closes conn, when udsChan is closed. (Without the
// check a closed channel yields "" immediately and forever, which made the
// loop write an endless stream of bare newlines.) A failed write is only
// logged and the loop continues: the senders on udsChan block until the
// message is taken, so a writer that stopped on a write error would block
// them forever.
func udsWriter(conn net.Conn, udsChan chan string) {
	defer conn.Close()
	for message := range udsChan {
		utils.Info.Printf("udsWriter:Message to server: %s", message)
		_, err := conn.Write([]byte(message + "\n"))
		if err != nil {
			utils.Error.Printf("udsWriter:Write failed, err = %s", err)
		}
	}
}

func onNotificationList(path string) int {
	for i := 0; i < len(notificationList); i++ {
		if notificationList[i] == path {
			return i
		}
	}
	return -1
}

// splitToDomainDataAndTs parses a server datapoint of the shape
//
//	{"dp": {"ts": "Z","value": "Y"},"path": "X"}
//
// and returns the extracted DomainData, the timestamp string, and ok=true.
// On any parse / shape error, returns zero values and ok=false (without
// panicking) so callers can keep processing further messages.
func splitToDomainDataAndTs(serverMessageMap map[string]interface{}) (DomainData, string, bool) {
	var domainData DomainData
	name, ok := mapString(serverMessageMap, "path")
	if !ok {
		utils.Error.Printf("splitToDomainDataAndTs: missing/invalid path")
		return domainData, "", false
	}
	dpMap, ok := serverMessageMap["dp"].(map[string]interface{})
	if !ok {
		utils.Error.Printf("splitToDomainDataAndTs: missing/invalid dp object")
		return domainData, "", false
	}
	value, ok := mapString(dpMap, "value")
	if !ok {
		utils.Error.Printf("splitToDomainDataAndTs: missing/invalid value")
		return domainData, "", false
	}
	ts, ok := mapString(dpMap, "ts")
	if !ok {
		utils.Error.Printf("splitToDomainDataAndTs: missing/invalid ts")
		return domainData, "", false
	}
	domainData.Name = name
	domainData.Value = value
	return domainData, ts, true
}

func convertDomainData(north2SouthConv bool, inData DomainData, feederMap []FeederMap) DomainData {
	var outData DomainData
	if len(feederMap) == 0 || inData.Name == "" {
		return inData
	}
	matchIndex := sort.Search(len(feederMap), func(i int) bool { return feederMap[i].Name >= inData.Name })
	if matchIndex == len(feederMap) || feederMap[matchIndex].Name != inData.Name {
		utils.Error.Printf("convertDomainData:Failed to map= %s", inData.Name)
		inData.Value = utils.InlineErrorDataConversionFailed
		return inData
	}
	// Defensive: MapIndex from disk can be out of range.
	mapIdx := int(feederMap[matchIndex].MapIndex)
	if mapIdx < 0 || mapIdx >= len(feederMap) {
		utils.Error.Printf("convertDomainData:MapIndex %d for %q out of range [0,%d)", mapIdx, inData.Name, len(feederMap))
		inData.Value = utils.InlineErrorDataConversionFailed
		return inData
	}
	outData.Name = feederMap[mapIdx].Name
	outData.Value = convertValue(inData.Value, feederMap[matchIndex].ConvertIndex,
		feederMap[matchIndex].Datatype, feederMap[mapIdx].Datatype, north2SouthConv)
	return outData
}

// convertValue converts value between the VSS and vehicle domains using
// the scaling table entry at convertIndex. On any conversion failure
// (out-of-range index, malformed scaling entry, or a value not covered
// by the entry -- e.g. an enum key/value that isn't in the table) it
// returns utils.InlineErrorDataConversionFailed rather than "". A prior
// version of this code returned "" on failure, which convertDomainData
// then propagated into outData.Value unchanged; because that empty
// string doesn't fail any of the caller's emptiness checks (only
// outData.Name is checked before writing to state storage), it ended up
// silently written to the state storage backend as-is, invisibly
// discarding the actual set value while still reporting write success.
// Writing the in-line error sentinel instead surfaces the failure to
// a subsequent get, per the VISS in-line error reporting convention.
func convertValue(value string, convertIndex uint16, inDatatype int8, outDatatype int8, north2SouthConv bool) string {
	if convertIndex == 0 { // no conversion
		return value
	}
	// Bug fix: previously scalingDataList[convertIndex-1] indexed without
	// bounds check; nil/short list plus any non-zero index panicked.
	idx := int(convertIndex) - 1
	if idx < 0 || idx >= len(scalingDataList) {
		utils.Error.Printf("convertValue: convertIndex %d out of range for scalingDataList(len=%d)", convertIndex, len(scalingDataList))
		return utils.InlineErrorDataConversionFailed
	}
	var convertDataMap interface{}
	if err := json.Unmarshal([]byte(scalingDataList[idx]), &convertDataMap); err != nil {
		utils.Error.Printf("convertValue:Error unmarshal scalingDataList item=%s", scalingDataList[idx])
		return utils.InlineErrorDataConversionFailed
	}
	switch vv := convertDataMap.(type) {
	case map[string]interface{}:
		return enumConversion(vv, north2SouthConv, value)
	case []interface{}:
		// Bug fix: previous `case interface{}` arm matched every type and then
		// blindly asserted .([]interface{}), panicking on strings/numbers.
		return linearConversion(vv, north2SouthConv, value)
	default:
		utils.Error.Printf("convertValue: convert data=%s has unknown format (got %T)", scalingDataList[idx], convertDataMap)
		return utils.InlineErrorDataConversionFailed
	}
}

func enumConversion(enumObj map[string]interface{}, north2SouthConv bool, inValue string) string { // enumObj = {"Key1":"value1", .., "KeyN":"valueN"}, k is VSS value
	for k, v := range enumObj {
		s, ok := v.(string)
		if !ok {
			utils.Error.Printf("enumConversion: non-string value for key %q (got %T)", k, v)
			continue
		}
		if north2SouthConv {
			if k == inValue {
				return s
			}
		} else {
			if s == inValue {
				return k
			}
		}
	}
	// inValue has no matching entry in enumObj (e.g. a set request's value
	// isn't one of the enum's defined VSS keys). See convertValue's doc
	// comment for why this must not be "".
	utils.Error.Printf("enumConversion: value=%s is out of range.", inValue)
	return utils.InlineErrorDataConversionFailed
}

func linearConversion(coeffArray []interface{}, north2SouthConv bool, inValue string) string { // coeffArray = [A, B], y = Ax +B, y is VSS value
	if len(coeffArray) < 2 {
		utils.Error.Printf("linearConversion: coefficient array too short (len=%d, need 2)", len(coeffArray))
		return utils.InlineErrorDataConversionFailed
	}
	x, err := strconv.ParseFloat(inValue, 64)
	if err != nil {
		utils.Error.Printf("linearConversion: input value=%s cannot be converted to float.", inValue)
		return utils.InlineErrorDataConversionFailed
	}
	A, okA := coeffArray[0].(float64)
	B, okB := coeffArray[1].(float64)
	if !okA || !okB {
		utils.Error.Printf("linearConversion: coefficients must be numbers (got A=%T, B=%T)", coeffArray[0], coeffArray[1])
		return utils.InlineErrorDataConversionFailed
	}
	var y float64
	if north2SouthConv {
		y = A*x + B
	} else {
		if A == 0 {
			utils.Error.Printf("linearConversion: south-to-north divide-by-zero (A=0)")
			return utils.InlineErrorDataConversionFailed
		}
		y = (x - B) / A
	}
	return strconv.FormatFloat(y, 'f', -1, 32)
}

func main() {
	// Create new parser object
	parser := argparse.NewParser("print", "Data feeder template version 3")
	configFile := parser.String("c", "configfile", &argparse.Options{
		Required: false,
		Help:     "Feeder configuration filename",
		Default:  "feederConfig.json"})
	mapFile := parser.String("m", "mapfile", &argparse.Options{
		Required: false,
		Help:     "VSS-Vehicle mapping data filename",
		Default:  "VssVehicle.cvt"})
	sclDataFile := parser.String("s", "scldatafile", &argparse.Options{
		Required: false,
		Help:     "VSS-Vehicle scaling data filename",
		Default:  "VssVehicleScaling.json"})
	logFile := parser.Flag("", "logfile", &argparse.Options{Required: false, Help: "outputs to logfile in ./logs folder"})
	logLevel := parser.Selector("", "loglevel", []string{"trace", "debug", "info", "warn", "error", "fatal", "panic"}, &argparse.Options{
		Required: false,
		Help:     "changes log output level",
		Default:  "info"})
	noConversion := parser.Flag("n", "noconversion", &argparse.Options{Required: false,
		Help: "No conversion: the map and scale function is not used, the vehicle interface manager exchanges VSS names and values with the feeder"})
	stateDB := parser.Selector("d", "statestorage", []string{"sqlite", "redis", "memcache"}, &argparse.Options{Required: false,
		Help: "Statestorage must be either sqlite, redis, or memcache", Default: "redis"})
	dbFile := parser.String("f", "dbfile", &argparse.Options{
		Required: false,
		Help:     "statestorage database filename",
		Default:  "../../server/vissv2server/serviceMgr/statestorage.db"})
	mongoSinkEnable := parser.Flag("", "mongosink", &argparse.Options{Required: false, Help: "store set requests from the server in MongoDB, connection string read from the MONGODB_URI environment variable"})
	mongoDbName := parser.String("", "mongodb", &argparse.Options{
		Required: false,
		Help:     "MongoDB database name used by --mongosink",
		Default:  "vissr"})
	mongoCollName := parser.String("", "mongocoll", &argparse.Options{
		Required: false,
		Help:     "MongoDB collection name used by --mongosink",
		Default:  "feederSets"})
	// The vehicle interface manager may have options of its own, which it registers here.
	// Which manager it is, is decided by the file vehIfMgr_xxx.go that is in this directory.
	applyVehIfMgrFlags := RegisterVehIfMgrFlags(parser)
	// Parse input
	err := parser.Parse(os.Args)
	if err != nil {
		fmt.Print(parser.Usage(err))
		os.Exit(1)
	}
	applyVehIfMgrFlags()

	utils.InitLog("feeder-log.txt", "./logs", *logFile, *logLevel)

	stateDbType = *stateDB
	conversionDisabled = *noConversion

	switch stateDbType {
	case "sqlite":
		var dbErr error
		if utils.FileExists(*dbFile) {
			dbHandle, dbErr = sqlitedb.Open(*dbFile)
			if dbErr != nil {
				utils.Error.Printf("Could not open state storage file = %s, err = %s", *dbFile, dbErr)
				os.Exit(1)
			} else {
				utils.Info.Printf("SQLite state storage initialised.")
			}
		} else {
			utils.Error.Printf("Could not find state storage file = %s", *dbFile)
		}
	case "redis":
		redisClient = redis.NewClient(&redis.Options{
			Network:  "unix",
			Addr:     "/var/tmp/vissv2/redisDB.sock",
			Password: "",
			DB:       1,
		})
		err := redisClient.Ping().Err()
		if err != nil {
			utils.Error.Printf("Could not initialise redis DB, err = %s", err)
			os.Exit(1)
		} else {
			utils.Info.Printf("Redis state storage initialised.")
		}
	case "memcache":
		memcacheClient = memcache.New("/var/tmp/vissv2/memcacheDB.sock")
		err := memcacheClient.Ping()
		if err != nil {
			utils.Info.Printf("Memcache daemon not alive. Trying to start it")
			cmd := exec.Command("/usr/bin/bash", "memcacheNativeInit.sh")
			err := cmd.Run()
			if err != nil {
				utils.Error.Printf("Memcache daemon startup failed, err=%s", err)
				os.Exit(1)
			}
		}
		utils.Info.Printf("Memcache daemon alive.")
	default:
		utils.Error.Printf("Unknown state storage type = %s", stateDbType)
		os.Exit(1)
	}

	if *mongoSinkEnable {
		mongoUri := os.Getenv("MONGODB_URI")
		if len(mongoUri) == 0 {
			utils.Error.Printf("--mongosink requires the MONGODB_URI environment variable")
			os.Exit(1)
		}
		var mongoErr error
		mongoSinkInst, mongoErr = newMongoSink(mongoUri, *mongoDbName, *mongoCollName)
		if mongoErr != nil {
			utils.Error.Printf("Could not connect to MongoDB, err = %s", mongoErr)
			os.Exit(1)
		}
		utils.Info.Printf("MongoDB sink initialised, db=%s, collection=%s", *mongoDbName, *mongoCollName)
	}

	vssInputChan := make(chan DomainData, 3)
	vssOutputChan := make(chan DomainData, 3)
	vehicleInputChan := make(chan DomainData, 3)
	vehicleOutputChan := make(chan DomainData, 3)

	feederConfig := readFeederConfig(*configFile)
	//	utils.Info.Printf("Initializing the feeder for mapping file %s.", *mapFile)
	var feederMap []FeederMap
	if !conversionDisabled {
		feederMap = readFeederMap(*mapFile)
		scalingDataList = readscalingDataList(*sclDataFile)
	}
	go initVSSInterfaceMgr(vssInputChan, vssOutputChan, feederConfig)
	go initVehicleInterfaceMgr(feederMap, vehicleInputChan, vehicleOutputChan)
	vehicleOutputChan <- DomainData{Action: ActionSubscribe} // the vehicle side decides which signals to report, and how often

	runFeederLoop(vssInputChan, vssOutputChan, vehicleInputChan, vehicleOutputChan, feederMap, conversionDisabled, nil)
}

// conversionDisabled is set by the option -n. The map and scale function is then not used, and
// the names and values are passed on as they are in both directions.
var conversionDisabled bool

// runFeederLoop is the map and scale function between the server/state storage side of the
// feeder and the vehicle interface manager. With noConversion it passes the data on as it is.
// It returns when stop is closed, which is for the tests: the feeder passes nil and it does not return.
func runFeederLoop(vssInputChan, vssOutputChan, vehicleInputChan, vehicleOutputChan chan DomainData, feederMap []FeederMap, noConversion bool, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case vssInData := <-vssInputChan:
			if noConversion {
				vehicleOutputChan <- vssInData
			} else {
				vehicleOutputChan <- convertDomainData(true, vssInData, feederMap)
			}
		case vehicleInData := <-vehicleInputChan:
			if noConversion {
				vssOutputChan <- vehicleInData
			} else {
				vssOutputChan <- convertDomainData(false, vehicleInData, feederMap)
			}
		}
	}
}
