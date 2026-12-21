/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
*
* ----------------------------------------------------------------------------
*
* Tests of vehIfMgr_evic: the wire format, the bus against a fake node written in Go, and
* against the Python template node (evic_node.py) if Python with the package websockets is available.
* The Python executable is taken from the environment variable EVIC_PYTHON, or else python3 / python.
**/
package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func evicFreePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("tcp is not available: ", err)
	}
	defer l.Close()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
}

func evicWait[T any](t *testing.T, ch chan T, d time.Duration, what string) (T, bool) {
	t.Helper()
	select {
	case v := <-ch:
		return v, true
	case <-time.After(d):
		var zero T
		return zero, false
	}
}

// --- the wire format ---

func TestEncodeEvicRequest(t *testing.T) {
	cases := []struct {
		action, name, value string
		want                string
		ok                  bool
	}{
		{ActionSubscribe, "", "", `{"action":"subscribe"}`, true},
		{ActionRead, "VehSpd", "", `{"action":"read","path":"VehSpd"}`, true},
		{ActionRead, "", "", "", false},
		{ActionWrite, "VehSpd", "100", `{"path":"VehSpd","value":"100"}`, true},
		{ActionWrite, "VehSpd", `a "quoted" value`, `{"path":"VehSpd","value":"a \"quoted\" value"}`, true},
		{ActionWrite, "", "1", "", false},
	}
	for _, c := range cases {
		got, ok := encodeEvicRequest(c.action, c.name, c.value)
		if ok != c.ok || (ok && string(got) != c.want) {
			t.Errorf("encode(%q,%q,%q) = %s, %v; want %s, %v", c.action, c.name, c.value, got, ok, c.want, c.ok)
		}
	}
}

func TestDecodeEvicReport(t *testing.T) {
	good := map[string]DomainData{
		`{"path":"VehSpd","value":"100"}`:             {Name: "VehSpd", Value: "100"},
		`{"path":"A","value":""}`:                     {Name: "A", Value: ""},
		`{"path":"A","value":"1","unknown":"member"}`: {Name: "A", Value: "1"}, // unknown members are ignored
		`{"action":"","path":"A","value":"1"}`:        {Name: "A", Value: "1"}, // the empty action is a report
	}
	for in, want := range good {
		if got, ok := decodeEvicReport([]byte(in)); !ok || got != want {
			t.Errorf("decode(%s) = %+v, %v; want %+v", in, got, ok, want)
		}
	}
	for _, in := range []string{
		`not json`, `[]`, `{}`, `{"path":"A"}`, `{"value":"1"}`, `{"path":"","value":"1"}`,
		`{"path":1,"value":"1"}`, `{"path":"A","value":5}`, `{"path":"A","value":null}`,
		`{"action":"subscribe"}`, `{"action":"read","path":"A","value":"1"}`,
	} {
		if got, ok := decodeEvicReport([]byte(in)); ok {
			t.Errorf("decode(%s) accepted: %+v", in, got)
		}
	}
}

// --- a fake node, written in Go ---

type fakeNode struct {
	t        *testing.T
	port     string
	srv      *http.Server
	received chan string // the requests from the feeder, as text
	mu       sync.Mutex
	conns    []*websocket.Conn
}

func startFakeNode(t *testing.T, port string) *fakeNode {
	t.Helper()
	n := &fakeNode{t: t, port: port, received: make(chan string, 64)}
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		n.mu.Lock()
		n.conns = append(n.conns, c)
		n.mu.Unlock()
		go func() {
			for {
				_, m, err := c.ReadMessage()
				if err != nil {
					return
				}
				n.received <- string(m)
			}
		}()
	})
	l, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Skip("cannot listen: ", err)
	}
	n.srv = &http.Server{Handler: mux}
	go n.srv.Serve(l)
	t.Cleanup(n.stop)
	return n
}

// stop ends the node, and closes its connections, as a node that terminates does.
func (n *fakeNode) stop() {
	n.srv.Close()
	n.mu.Lock()
	for _, c := range n.conns {
		c.Close()
	}
	n.conns = nil
	n.mu.Unlock()
}

// report sends a report to the feeder, which is the server of that channel.
func evicReport(t *testing.T, rxPort string, messages ...string) {
	t.Helper()
	var c *websocket.Conn
	var err error
	for i := 0; i < 50; i++ {
		c, _, err = websocket.DefaultDialer.Dial("ws://127.0.0.1:"+rxPort, nil)
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("cannot connect to the feeder: %v", err)
	}
	defer c.Close()
	for _, m := range messages {
		if err := c.WriteMessage(websocket.TextMessage, []byte(m)); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(100 * time.Millisecond) // let the feeder read them before the connection is closed
}

func newTestBus(t *testing.T, nodePort string) (*evicBus, string) {
	t.Helper()
	rx := evicFreePort(t)
	b := newEvicBus(rx, "127.0.0.1:"+nodePort)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return b, rx
}

func TestEvicBus_ReportsFromTheNodeAreReceived(t *testing.T) {
	node := startFakeNode(t, evicFreePort(t))
	b, rx := newTestBus(t, node.port)
	evicReport(t, rx, `{"path":"VehSpd","value":"10"}`, `garbage`, `{"path":"GpsLong","value":"5.5"}`, `{"path":"X","value":7}`)
	got := make(chan DomainData, 8)
	go func() {
		for {
			d, ok := b.Receive()
			if !ok {
				return
			}
			got <- d
		}
	}()
	a, _ := evicWait(t, got, time.Second, "first report")
	c, _ := evicWait(t, got, time.Second, "second report")
	if a != (DomainData{Name: "VehSpd", Value: "10"}) || c != (DomainData{Name: "GpsLong", Value: "5.5"}) {
		t.Errorf("reports = %+v, %+v; the malformed ones must be dropped without ending the session", a, c)
	}
	if d, ok := evicWait(t, got, 150*time.Millisecond, "extra"); ok {
		t.Errorf("unexpected report %+v", d)
	}
}

// The feeder subscribes at startup, which can be before the node is there: the subscription is then
// made when the connection is.
func TestEvicBus_SubscribeBeforeTheNodeIsUpIsSentWhenItConnects(t *testing.T) {
	port := evicFreePort(t)
	b, _ := newTestBus(t, port) // no node yet
	b.Subscribe()
	time.Sleep(300 * time.Millisecond)
	node := startFakeNode(t, port)
	msg, ok := evicWait(t, node.received, 6*time.Second, "subscribe")
	if !ok || msg != `{"action":"subscribe"}` {
		t.Fatalf("the node got %q, %v; want the subscribe", msg, ok)
	}
}

func TestEvicBus_SubscribeAfterTheNodeIsUp(t *testing.T) {
	node := startFakeNode(t, evicFreePort(t))
	b, _ := newTestBus(t, node.port)
	time.Sleep(300 * time.Millisecond) // connected
	if m, ok := evicWait(t, node.received, 200*time.Millisecond, "unexpected"); ok {
		t.Fatalf("a request before any was made: %s", m)
	}
	b.Subscribe()
	if m, ok := evicWait(t, node.received, time.Second, "subscribe"); !ok || m != `{"action":"subscribe"}` {
		t.Fatalf("the node got %q, %v; want the subscribe", m, ok)
	}
}

func TestEvicBus_WriteAndReadRequestsReachTheNode(t *testing.T) {
	node := startFakeNode(t, evicFreePort(t))
	b, _ := newTestBus(t, node.port)
	time.Sleep(300 * time.Millisecond)
	b.Write(DomainData{Name: "VehSpd", Value: "55"})
	b.Read("GpsLong")
	m1, _ := evicWait(t, node.received, time.Second, "write")
	m2, _ := evicWait(t, node.received, time.Second, "read")
	if m1 != `{"path":"VehSpd","value":"55"}` || m2 != `{"action":"read","path":"GpsLong"}` {
		t.Errorf("the node got %q and %q", m1, m2)
	}
	b.Write(DomainData{Name: "", Value: "1"}) // invalid: not sent
	b.Read("")
	if m, ok := evicWait(t, node.received, 150*time.Millisecond, "invalid"); ok {
		t.Errorf("an invalid request was sent: %s", m)
	}
}

// A node that is restarted must be subscribed again, without the feeder being told to.
func TestEvicBus_ReconnectsAndSubscribesAgainWhenTheNodeRestarts(t *testing.T) {
	port := evicFreePort(t)
	node := startFakeNode(t, port)
	b, _ := newTestBus(t, port)
	b.Subscribe()
	if m, ok := evicWait(t, node.received, 2*time.Second, "first subscribe"); !ok || m != `{"action":"subscribe"}` {
		t.Fatalf("first: %q, %v", m, ok)
	}
	node.stop()
	time.Sleep(200 * time.Millisecond)
	node2 := startFakeNode(t, port)
	if m, ok := evicWait(t, node2.received, 8*time.Second, "second subscribe"); !ok || m != `{"action":"subscribe"}` {
		t.Fatalf("after the restart: %q, %v; want a new subscribe", m, ok)
	}
	b.Write(DomainData{Name: "A", Value: "1"})
	if m, ok := evicWait(t, node2.received, time.Second, "write"); !ok || m != `{"path":"A","value":"1"}` {
		t.Errorf("write after the reconnect: %q, %v", m, ok)
	}
}

func TestEvicBus_CloseEndsReceive(t *testing.T) {
	b, _ := newTestBus(t, evicFreePort(t))
	b.Close()
	b.Close()
	done := make(chan bool)
	go func() { _, ok := b.Receive(); done <- ok }()
	if ok, _ := evicWait(t, done, time.Second, "receive"); ok {
		t.Error("Receive on a closed bus returned ok")
	}
}

// Through the interface manager, as the feeder uses it.
func TestEvicBus_ThroughTheInterfaceManager(t *testing.T) {
	node := startFakeNode(t, evicFreePort(t))
	b, rx := newTestBus(t, node.port)
	in, out := make(chan DomainData, 3), make(chan DomainData, 3)
	go runVehicleInterfaceMgr(b, in, out)
	out <- DomainData{Action: ActionSubscribe}
	if m, ok := evicWait(t, node.received, 3*time.Second, "subscribe"); !ok || m != `{"action":"subscribe"}` {
		t.Fatalf("subscribe: %q, %v", m, ok)
	}
	out <- DomainData{Name: "VehSpd", Value: "12"}
	if m, ok := evicWait(t, node.received, time.Second, "write"); !ok || m != `{"path":"VehSpd","value":"12"}` {
		t.Fatalf("write: %q, %v", m, ok)
	}
	out <- DomainData{Name: "VehSpd", Value: "viss-inline:Data-conversion-failed"}
	if m, ok := evicWait(t, node.received, 150*time.Millisecond, "dropped"); ok {
		t.Fatalf("a failed conversion was sent to the node: %s", m)
	}
	evicReport(t, rx, `{"path":"VehSpd","value":"13"}`)
	if d, ok := evicWait(t, in, time.Second, "report"); !ok || d != (DomainData{Name: "VehSpd", Value: "13"}) {
		t.Fatalf("report: %+v, %v", d, ok)
	}
}

// --- the Python template node ---

func evicPython(t *testing.T) string {
	t.Helper()
	candidates := []string{"python3", "python"}
	if p := os.Getenv("EVIC_PYTHON"); p != "" {
		candidates = []string{p}
	}
	for _, c := range candidates {
		path, err := exec.LookPath(c)
		if err != nil {
			continue
		}
		if exec.Command(path, "-c", "import websockets.asyncio.server").Run() == nil {
			return path
		}
	}
	t.Skip("no Python with the package websockets (13 or later): set EVIC_PYTHON, or pip install websockets")
	return ""
}

func startPythonNode(t *testing.T, feederRxPort string, nodePort string) {
	t.Helper()
	py := evicPython(t)
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, py, filepath.Join(evicDir(t), "evic_node.py"),
		"--feeder-url", "ws://127.0.0.1:"+feederRxPort, "--listen-host", "127.0.0.1", "--listen-port", nodePort, "--period", "0.05")
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); cmd.Wait() })
}

// evicDir finds the directory of evic_node.py: next to this file in the directory of the alternative,
// and also when the files are copied into the feeder directory.
func evicDir(t *testing.T) string {
	t.Helper()
	for _, d := range []string{".", "vehIfMgr_evic"} {
		if _, err := os.Stat(filepath.Join(d, "evic_node.py")); err == nil {
			return d
		}
	}
	t.Skip("evic_node.py not found")
	return ""
}

func TestEvicBus_WithThePythonTemplateNode(t *testing.T) {
	nodePort := evicFreePort(t)
	b, rx := newTestBus(t, nodePort)
	startPythonNode(t, rx, nodePort)
	in, out := make(chan DomainData, 64), make(chan DomainData, 3)
	go runVehicleInterfaceMgr(b, in, out)
	out <- DomainData{Action: ActionSubscribe}

	// the subscription gives the current value of every signal that the node has
	seen := map[string]string{}
	deadline := time.After(15 * time.Second)
	for len(seen) < 5 {
		select {
		case d := <-in:
			seen[d.Name] = d.Value
		case <-deadline:
			t.Fatalf("after the subscribe the node reported only %v", seen)
		}
	}
	for _, name := range []string{"VehSpd", "TrMetRead", "GpsLong", "LVoltSysSt", "GpsFxTy"} {
		if _, ok := seen[name]; !ok {
			t.Errorf("no report of %s: %v", name, seen)
		}
	}

	// a write is performed by the node, and a read gives the new value
	out <- DomainData{Name: "GpsFxTy", Value: "3"}
	time.Sleep(200 * time.Millisecond)
	out <- DomainData{Action: ActionRead, Name: "GpsFxTy"}
	deadline = time.After(10 * time.Second)
	for {
		select {
		case d := <-in:
			if d.Name == "GpsFxTy" && d.Value == "3" {
				return
			}
		case <-deadline:
			t.Fatal("the read of the written signal did not give the written value")
		}
	}
}

// The node is started before the feeder, and keeps trying to reach it.
func TestEvicBus_PythonNodeStartedBeforeTheFeeder(t *testing.T) {
	evicPython(t)
	nodePort := evicFreePort(t)
	rx := evicFreePort(t)
	startPythonNode(t, rx, nodePort)
	time.Sleep(500 * time.Millisecond) // the node is up, and cannot reach the feeder
	b := newEvicBus(rx, "127.0.0.1:"+nodePort)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	in, out := make(chan DomainData, 64), make(chan DomainData, 3)
	go runVehicleInterfaceMgr(b, in, out)
	out <- DomainData{Action: ActionSubscribe}
	select {
	case d := <-in:
		if len(d.Name) == 0 {
			t.Errorf("empty report %+v", d)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("no report from a node that was started before the feeder")
	}
}

var _ = json.Marshal
