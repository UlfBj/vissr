/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
*
* ----------------------------------------------------------------------------
*
* vehIfMgr_evic: a vehicle interface manager for an External Vehicle Interface Client.
*
* The vehicle interface is implemented as a separate program, a node, that can be written in any
* language, and that talks to the feeder over WebSocket. It is the model of feeder-evic, which
* has the same wire format, extended with the actions subscribe and read. See README.md in this
* directory, and the Python template node in evic_node.py.
*
* Two WebSocket channels are used, one for each direction, as in feeder-evic:
*
*   node to feeder (reports):  the feeder is the server, the node is the client.
*                              The feeder listens on the port of the option --evicrxport, default 8001.
*   feeder to node (requests): the node is the server, the feeder is the client.
*                              The feeder dials the address of the option --evicurl, default localhost:8002.
*
* A message is a JSON text message with string members:
*   {"path": "<name>", "value": "<value>"}   a report (node to feeder), or a write request (feeder to node)
*   {"action": "subscribe"}                 feeder to node: report all your signals, at your own pace
*   {"action": "read", "path": "<name>"}    feeder to node: report this signal now
* A message that has no action is a write/report, which is all that feeder-evic knows.
*
* Once the feeder has subscribed (it does so at startup) it sends subscribe to the node each time that it has
* connected to it, so a node that is started later, or that is restarted, reports its signals as soon as it
* is available. A node must accept more than one subscribe, and treat them as one.
**/
package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/akamensky/argparse"
	"github.com/covesa/vissr/utils"
	"github.com/gorilla/websocket"
)

var evicRxPort string  // the port that the feeder listens on for reports from the node
var evicNodeUrl string // host:port of the node, that listens for requests from the feeder

// RegisterVehIfMgrFlags is called by the feeder before the command line is parsed, so that this
// implementation can define the options that it needs. See feederv4.go.
func RegisterVehIfMgrFlags(parser *argparse.Parser) func() {
	rxPort := parser.String("", "evicrxport", &argparse.Options{
		Required: false,
		Help:     "EVIC: the port that the feeder listens on for the reports from the external vehicle interface node",
		Default:  "8001"})
	nodeUrl := parser.String("u", "evicurl", &argparse.Options{
		Required: false,
		Help:     "EVIC: the address host:port that the external vehicle interface node listens on for requests from the feeder",
		Default:  "localhost:8002"})
	return func() {
		evicRxPort = *rxPort
		evicNodeUrl = *nodeUrl
	}
}

// initVehicleInterfaceMgr is the vehicle interface manager, see section 8.4.1 of the specification.
func initVehicleInterfaceMgr(fMap []FeederMap, inputChan chan DomainData, outputChan chan DomainData) {
	bus := newEvicBus(evicRxPort, evicNodeUrl)
	if err := bus.Start(); err != nil {
		utils.Error.Printf("initVehicleInterfaceMgr: cannot listen for the vehicle interface node, err = %s", err)
		os.Exit(1)
	}
	runVehicleInterfaceMgr(bus, inputChan, outputChan)
}

// ---------------------------------------------------------------------------------------------
// The wire format
// ---------------------------------------------------------------------------------------------

type evicMessage struct {
	Action string `json:"action,omitempty"`
	Path   string `json:"path,omitempty"`
	Value  string `json:"value,omitempty"`
}

// encodeEvicRequest creates the message to the node for a request of the feeder.
func encodeEvicRequest(action string, name string, value string) ([]byte, bool) {
	var m evicMessage
	switch action {
	case ActionSubscribe:
		m.Action = "subscribe"
	case ActionRead:
		if len(name) == 0 {
			return nil, false
		}
		m.Action = "read"
		m.Path = name
	default: // a write
		if len(name) == 0 {
			return nil, false
		}
		m.Path = name
		m.Value = value
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, false
	}
	return b, true
}

// decodeEvicReport parses a report from the node. A message is accepted if it has a path and a
// string value, anything else is dropped, so that a faulty node cannot stop the feeder.
func decodeEvicReport(message []byte) (DomainData, bool) {
	var raw map[string]interface{}
	if err := json.Unmarshal(message, &raw); err != nil {
		utils.Error.Printf("evic: report is not JSON, err = %s", err)
		return DomainData{}, false
	}
	if action, present := raw["action"]; present && action != "" {
		utils.Error.Printf("evic: unexpected action %v in a report from the node", action)
		return DomainData{}, false
	}
	name, ok := raw["path"].(string)
	if !ok || len(name) == 0 {
		utils.Error.Printf("evic: report without a path: %s", message)
		return DomainData{}, false
	}
	value, ok := raw["value"].(string)
	if !ok {
		utils.Error.Printf("evic: report of %s without a string value: %s", name, message)
		return DomainData{}, false
	}
	return DomainData{Name: name, Value: value}, true
}

// ---------------------------------------------------------------------------------------------
// The bus: the node that is the vehicle
// ---------------------------------------------------------------------------------------------

type evicBus struct {
	rxPort  string
	nodeUrl string

	reports   chan DomainData // reports from the node
	requests  chan []byte     // requests to the node
	done      chan struct{}
	closeOnce sync.Once

	listener  *http.Server
	connected chan struct{} // receives a value each time that the feeder has connected to the node

	mu         sync.Mutex
	subscribed bool            // the feeder has asked for subscription
	conn       *websocket.Conn // the connection to the node, nil if there is none
}

func newEvicBus(rxPort string, nodeUrl string) *evicBus {
	return &evicBus{
		rxPort:    rxPort,
		nodeUrl:   nodeUrl,
		reports:   make(chan DomainData, 64),
		requests:  make(chan []byte, 64),
		done:      make(chan struct{}),
		connected: make(chan struct{}, 1),
	}
}

// Start listens for the node and connects to it. It returns when the listening has started.
func (b *evicBus) Start() error {
	upgrader := websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		CheckOrigin:     func(r *http.Request) bool { return true }, // not TLS protected, as feeder-evic
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Upgrade") != "websocket" {
			utils.Error.Printf("evic: the node must set up a Websocket session.")
			return
		}
		conn, err := upgrader.Upgrade(w, req, http.Header{})
		if err != nil {
			utils.Error.Printf("evic: upgrade error: %s", err)
			return
		}
		go b.receiveSession(conn)
	})
	l, err := net.Listen("tcp", ":"+b.rxPort)
	if err != nil {
		return err
	}
	b.listener = &http.Server{Handler: mux}
	go b.listener.Serve(l)
	go b.requestClient()
	return nil
}

// receiveSession reads the reports from one connection of the node.
func (b *evicBus) receiveSession(conn *websocket.Conn) {
	defer conn.Close()
	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			utils.Info.Printf("evic: report session ended: %s", err)
			return
		}
		d, ok := decodeEvicReport(msg)
		if !ok {
			continue
		}
		select {
		case b.reports <- d:
		case <-b.done:
			return
		default:
			utils.Error.Printf("evic: reports are not consumed, dropping %s", d.Name)
		}
	}
}

// requestClient keeps a connection to the node for the requests, and reconnects if it is lost.
// Each time it has connected it sends subscribe, so that a node that was started later, or restarted,
// reports its signals. A request that was queued while it was not connected is kept for the next connection.
func (b *evicBus) requestClient() {
	dialer := websocket.Dialer{HandshakeTimeout: time.Second, ReadBufferSize: 1024, WriteBufferSize: 1024}
	nodeUrl := url.URL{Scheme: "ws", Host: b.nodeUrl}
	for {
		select {
		case <-b.done:
			return
		default:
		}
		conn, _, err := dialer.Dial(nodeUrl.String(), nil)
		if err != nil {
			utils.Info.Printf("evic: cannot connect to the node at %s, err = %s. Retrying", nodeUrl.String(), err)
			select {
			case <-time.After(2 * time.Second):
			case <-b.done:
				return
			}
			continue
		}
		utils.Info.Printf("evic: connected to the node at %s", nodeUrl.String())
		select {
		case b.connected <- struct{}{}:
		default:
		}
		b.mu.Lock()
		b.conn = conn
		subscribed := b.subscribed
		b.mu.Unlock()
		if subscribed {
			if err := b.writeSubscribe(conn); err != nil {
				b.dropConn(conn)
				continue
			}
		}
		closed := b.writeLoop(conn)
		b.dropConn(conn)
		if closed {
			return
		}
	}
}

func (b *evicBus) dropConn(conn *websocket.Conn) {
	b.mu.Lock()
	if b.conn == conn {
		b.conn = nil
	}
	b.mu.Unlock()
	conn.Close()
}

func (b *evicBus) writeSubscribe(conn *websocket.Conn) error {
	msg, _ := encodeEvicRequest(ActionSubscribe, "", "")
	return conn.WriteMessage(websocket.TextMessage, msg)
}

// writeLoop sends the requests to the node. It returns true if the bus is closed, and false if the
// connection is lost.
func (b *evicBus) writeLoop(conn *websocket.Conn) bool {
	lost := make(chan struct{})
	go func() { // a read is needed to find out that the node has closed the connection
		defer close(lost)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	for {
		select {
		case <-b.done:
			return true
		case <-lost:
			utils.Info.Printf("evic: the connection to the node was lost")
			return false
		case msg := <-b.requests:
			if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				utils.Error.Printf("evic: write to the node failed, err = %s", err)
				select { // the request is not lost
				case b.requests <- msg:
				default:
				}
				return false
			}
		}
	}
}

func (b *evicBus) Receive() (DomainData, bool) {
	select {
	case d := <-b.reports:
		return d, true
	case <-b.done:
		return DomainData{}, false
	}
}

func (b *evicBus) send(action string, name string, value string) {
	msg, ok := encodeEvicRequest(action, name, value)
	if !ok {
		utils.Error.Printf("evic: invalid request, action=%q name=%q", action, name)
		return
	}
	select {
	case b.requests <- msg:
	default:
		utils.Error.Printf("evic: the node is not consuming requests, dropping %q %s", action, name)
	}
}

func (b *evicBus) Write(data DomainData) { b.send(ActionWrite, data.Name, data.Value) }
func (b *evicBus) Read(name string)      { b.send(ActionRead, name, "") }

// Subscribe asks the node to report all its signals. It is sent through the request queue, so
// that it is ordered with the other requests, and again each time that the feeder has connected to the node.
func (b *evicBus) Subscribe() {
	b.mu.Lock()
	b.subscribed = true
	connected := b.conn != nil
	b.mu.Unlock()
	if connected { // otherwise it is sent when the connection is made
		b.send(ActionSubscribe, "", "")
	}
}

func (b *evicBus) Close() {
	b.closeOnce.Do(func() {
		close(b.done)
		if b.listener != nil {
			b.listener.Close()
		}
	})
}
