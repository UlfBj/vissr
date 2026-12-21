/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
*
* Tests for the parts of feederv4 that used to be hard to test:
*   - udsWriter, driven over net.Pipe
*
* The tests of the simulation are in vehIfMgr_sim_test.go, together with the simulator.
**/
package main

import (
	"bufio"
	"net"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// udsWriter
// ---------------------------------------------------------------------------

func TestUdsWriter_WritesEachMessageNewlineTerminated(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	udsChan := make(chan string)
	done := make(chan struct{})
	go func() { udsWriter(server, udsChan); close(done) }()

	reader := bufio.NewReader(client)
	msgs := []string{`{"action": "subscribe", "status": "ok"}`, `{"action": "subscription", "path":"Vehicle.Speed"}`}
	for _, m := range msgs {
		udsChan <- m
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read failed: %v", err)
		}
		if line != m+"\n" {
			t.Errorf("got %q; want %q", line, m+"\n")
		}
	}
	close(udsChan)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("udsWriter did not return after udsChan was closed")
	}
}

// Closing the channel ends the writer and closes the connection; it must not write anything
// after the last message (a closed channel used to yield "" forever, i.e. endless newlines).
func TestUdsWriter_ClosedChannelStopsWriterAndClosesConn(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	udsChan := make(chan string)
	done := make(chan struct{})
	go func() { udsWriter(server, udsChan); close(done) }()

	close(udsChan)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("udsWriter did not return after udsChan was closed")
	}
	client.SetReadDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 16)
	n, err := client.Read(buf)
	if n != 0 {
		t.Errorf("read %q after close; want no data", buf[:n])
	}
	if err == nil {
		t.Error("read after close returned no error; want EOF (connection closed)")
	}
}

// A write that fails must not stop the writer: the senders block on the unbuffered channel
// until their message is taken, so a stopped writer would wedge them.
func TestUdsWriter_WriteErrorDoesNotStopTheWriter(t *testing.T) {
	server, client := net.Pipe()
	client.Close() // every write on server now fails
	udsChan := make(chan string)
	done := make(chan struct{})
	go func() { udsWriter(server, udsChan); close(done) }()

	for i := 0; i < 3; i++ {
		select {
		case udsChan <- "msg":
		case <-time.After(10 * time.Second):
			t.Fatalf("send %d blocked: the writer stopped after a failed write", i)
		}
	}
	close(udsChan)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("udsWriter did not return after udsChan was closed")
	}
}
