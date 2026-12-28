/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
*
* ----------------------------------------------------------------------------
*
* Reader of the conversion file (.cvt) that the Domain Conversion Tool (DCT) creates, see
* tools/DomainConversionTool/README.md, "Conversion file format". It reads both versions:
*
*   Format 1, the original format: no header, and records
*     mapIndex uint16 | nameLength uint8 | name | type uint8 | datatype uint8 | convertIndex uint16
*
*   Format 2: a 9 byte header
*     0xFF 0xFF 0x00 'C' 'V' 'T' | formatVersion uint8 | recordCount uint16
*   followed by recordCount records that have the format 1 fields and then
*     capturePeriod uint16
*
* All integers are little endian. The first three bytes of a format 2 file cannot start a format 1
* record, which is how the formats are told apart. A version that is not known is rejected.
**/
package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"sort"

	"github.com/covesa/vissr/utils"
)

const (
	cvtFormat1    = 1
	cvtFormat2    = 2
	cvtHeaderSize = 9
	// the longest name that a record can have is 255 bytes, so a record is at most 3+255+6 = 264 bytes
	cvtMaxRecord = 3 + 255 + 6
)

// The capture period is a uint16: 0 = no read requests, 1..14999 = milliseconds, 15000 = reserved,
// 15001..65535 = seconds after 15000 is subtracted (southbound DCT README, "Capture periods").
const (
	capturePeriodMsLimit = 15000
	// CaptureNone is the capture period of a signal for which the feeder shall not issue read requests,
	// and also what a signal has when the file is format 1 and so has no capture period.
	CaptureNone = 0
)

// decodeCapturePeriodMs converts the capturePeriod field to milliseconds. ok is false for the reserved
// value, which a reader shall treat as invalid.
func decodeCapturePeriodMs(v uint16) (ms int, ok bool) {
	switch {
	case v < capturePeriodMsLimit:
		return int(v), true
	case v == capturePeriodMsLimit:
		return 0, false
	}
	return int(v-capturePeriodMsLimit) * 1000, true
}

// parseCvt parses the content of a conversion file of format 1 or 2. It returns the entries sorted by
// name, as the conversion needs, with MapIndex referring to the index in the sorted slice. The first
// problem that is found is an error, no partial data is returned.
func parseCvt(data []byte) ([]FeederMap, int, error) {
	if len(data) == 0 {
		return nil, 0, fmt.Errorf("the file is empty")
	}
	format := cvtFormat1
	pos := 0
	count := -1
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xFF && data[2] == 0x00 {
		if len(data) < cvtHeaderSize || string(data[3:6]) != "CVT" {
			return nil, 0, fmt.Errorf("the header of the file is not complete or not a conversion file header")
		}
		format = int(data[6])
		if format != cvtFormat2 {
			return nil, 0, fmt.Errorf("unknown conversion file format version %d, this feeder reads versions %d and %d", format, cvtFormat1, cvtFormat2)
		}
		count = int(binary.LittleEndian.Uint16(data[7:9]))
		pos = cvtHeaderSize
	}
	fixed := 4 // type, datatype, convertIndex
	if format == cvtFormat2 {
		fixed = 6 // and capturePeriod
	}
	var entries []FeederMap
	for pos < len(data) {
		if pos+3 > len(data) {
			return nil, 0, fmt.Errorf("record %d is truncated", len(entries))
		}
		var e FeederMap
		e.MapIndex = binary.LittleEndian.Uint16(data[pos:])
		nameLen := int(data[pos+2])
		pos += 3
		if nameLen == 0 {
			return nil, 0, fmt.Errorf("record %d has an empty name", len(entries))
		}
		if pos+nameLen+fixed > len(data) {
			return nil, 0, fmt.Errorf("record %d is truncated", len(entries))
		}
		e.Name = string(data[pos : pos+nameLen])
		pos += nameLen
		e.Type = int8(data[pos])
		e.Datatype = int8(data[pos+1])
		e.ConvertIndex = binary.LittleEndian.Uint16(data[pos+2:])
		e.CapturePeriod = CaptureNone
		if format == cvtFormat2 {
			raw := binary.LittleEndian.Uint16(data[pos+4:])
			if ms, ok := decodeCapturePeriodMs(raw); ok {
				e.CapturePeriod = ms
			} else {
				return nil, 0, fmt.Errorf("record %q has the reserved capture period value %d", e.Name, raw)
			}
		}
		pos += fixed
		entries = append(entries, e)
	}
	if count >= 0 && count != len(entries) {
		return nil, 0, fmt.Errorf("the header says %d records, the file has %d", count, len(entries))
	}
	if len(entries) == 0 {
		return nil, 0, fmt.Errorf("the file has no records")
	}
	for _, e := range entries {
		if int(e.MapIndex) >= len(entries) {
			return nil, 0, fmt.Errorf("record %q has mapIndex %d, outside the %d records", e.Name, e.MapIndex, len(entries))
		}
	}
	return sortFeederMap(entries), format, nil
}

// sortFeederMap sorts the entries by name, for sort.Search, and changes MapIndex to the index in the sorted
// slice. The file is already sorted by DCT, so this is normally no change, but a file made in another way
// is read correctly too.
func sortFeederMap(entries []FeederMap) []FeederMap {
	order := make([]int, len(entries)) // order[i] = the file index of the i:th entry in sorted order
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return entries[order[a]].Name < entries[order[b]].Name })
	newIndex := make([]int, len(entries)) // newIndex[file index] = sorted index
	for sorted, file := range order {
		newIndex[file] = sorted
	}
	out := make([]FeederMap, len(entries))
	for sorted, file := range order {
		out[sorted] = entries[file]
		out[sorted].MapIndex = uint16(newIndex[entries[file].MapIndex])
	}
	return out
}

// readFeederMap reads a conversion file of format 1 or 2. It returns nil, and logs why, if the file
// cannot be read or is not correct: the conversion would otherwise silently use wrong, or no, data.
func readFeederMap(mapFilename string) []FeederMap {
	data, err := os.ReadFile(mapFilename)
	if err != nil {
		utils.Error.Printf("Could not read %s for map data: %v", mapFilename, err)
		return nil
	}
	feederMap, format, err := parseCvt(data)
	if err != nil {
		utils.Error.Printf("Conversion file %s is not valid: %v", mapFilename, err)
		return nil
	}
	utils.Info.Printf("Conversion file %s: format %d, %d signals", mapFilename, format, len(feederMap))
	return feederMap
}

// FastCapturePeriod returns the fast capture period of the vehicle domain signal at index i of the
// map, which is held by the record of the VSS signal that it is paired with, and the normal period
// of the signal is its own. Both are in milliseconds, and CaptureNone for a file of format 1.
func FastCapturePeriod(feederMap []FeederMap, i int) int {
	if i < 0 || i >= len(feederMap) {
		return CaptureNone
	}
	partner := int(feederMap[i].MapIndex)
	if partner < 0 || partner >= len(feederMap) {
		return CaptureNone
	}
	return feederMap[partner].CapturePeriod
}
