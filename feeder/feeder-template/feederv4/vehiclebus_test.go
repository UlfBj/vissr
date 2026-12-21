/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
*
* ----------------------------------------------------------------------------
*
* Tests of the part of the vehicle interface manager that is the same for all implementations of
* it: runVehicleInterfaceMgr, which connects a vehicle bus to the channels of the feeder.
**/
package main

import (
	"testing"
	"time"
)

func recvWithin(t *testing.T, ch chan DomainData, d time.Duration) (DomainData, bool) {
	t.Helper()
	select {
	case v := <-ch:
		return v, true
	case <-time.After(d):
		return DomainData{}, false
	}
}

// fakeBus records what the interface manager does to the vehicle.
type fakeBus struct {
	reports   chan DomainData
	writes    chan DomainData
	subscribe chan struct{}
	reads     chan string
	closed    chan struct{}
}

func newFakeBus() *fakeBus {
	return &fakeBus{reports: make(chan DomainData, 16), writes: make(chan DomainData, 16), subscribe: make(chan struct{}, 4), reads: make(chan string, 16), closed: make(chan struct{})}
}
func (f *fakeBus) Receive() (DomainData, bool) {
	select {
	case d := <-f.reports:
		return d, true
	case <-f.closed:
		return DomainData{}, false
	}
}
func (f *fakeBus) Write(d DomainData) { f.writes <- d }
func (f *fakeBus) Read(name string)   { f.reads <- name }
func (f *fakeBus) Subscribe()         { f.subscribe <- struct{}{} }
func (f *fakeBus) Close() {
	select {
	case <-f.closed:
	default:
		close(f.closed)
	}
}

func TestRunVehicleInterfaceMgr_RoutesSubscribeWriteAndReports(t *testing.T) {
	bus := newFakeBus()
	in, out := make(chan DomainData, 3), make(chan DomainData, 3)
	go runVehicleInterfaceMgr(bus, in, out)

	out <- DomainData{Action: ActionSubscribe}
	select {
	case <-bus.subscribe:
	case <-time.After(time.Second):
		t.Fatal("subscribe did not reach the vehicle")
	}
	out <- DomainData{Name: "VehSpd", Value: "55"}
	if d, ok := recvWithin(t, bus.writes, time.Second); !ok || d.Name != "VehSpd" || d.Value != "55" {
		t.Fatalf("write = %+v, %v", d, ok)
	}
	bus.reports <- DomainData{Name: "VehSpd", Value: "56"}
	if d, ok := recvWithin(t, in, time.Second); !ok || d.Name != "VehSpd" || d.Value != "56" {
		t.Fatalf("report = %+v, %v", d, ok)
	}
	close(out)
	select {
	case <-bus.closed:
	case <-time.After(time.Second):
		t.Fatal("the bus was not closed when the feeder side closed")
	}
}

// Requirement 2 of section 8.4.1.3: a Set that could not be converted must not reach the vehicle.
func TestRunVehicleInterfaceMgr_DropsRequestsThatCouldNotBeConverted(t *testing.T) {
	bus := newFakeBus()
	in, out := make(chan DomainData, 3), make(chan DomainData, 3)
	go runVehicleInterfaceMgr(bus, in, out)
	out <- DomainData{Name: "", Value: "1"}
	out <- DomainData{Name: "VehSpd", Value: "viss-inline:Data-conversion-failed"}
	out <- DomainData{Name: "Good", Value: "1"}
	if d, ok := recvWithin(t, bus.writes, time.Second); !ok || d.Name != "Good" {
		t.Fatalf("first write to the vehicle = %+v, %v; want Good", d, ok)
	}
	if d, ok := recvWithin(t, bus.writes, 100*time.Millisecond); ok {
		t.Errorf("unexpected write to the vehicle: %+v", d)
	}
}

// Requirement 5: with a vehicle that reports constantly and a feeder that does not read, the manager
// must still read outputChan. The reports wait for the feeder, and none is lost.
func TestRunVehicleInterfaceMgr_ReadsOutputChanWhileInputChanIsFull(t *testing.T) {
	bus := newFakeBus()
	in, out := make(chan DomainData), make(chan DomainData) // nothing reads in
	done := make(chan struct{})
	go func() { runVehicleInterfaceMgr(bus, in, out); close(done) }()
	go func() { // the vehicle reports constantly
		for i := 0; i < 50; i++ {
			select {
			case bus.reports <- DomainData{Name: "X", Value: "1"}:
			case <-bus.closed:
				return
			}
		}
	}()
	for i := 0; i < 5; i++ {
		select {
		case out <- DomainData{Name: "Y", Value: "1"}:
		case <-time.After(time.Second):
			t.Fatalf("the manager stopped reading outputChan after %d messages", i)
		}
	}
	// the reports that waited are delivered when the feeder reads, in order and none lost
	for i := 0; i < 50; i++ {
		if d, ok := recvWithin(t, in, time.Second); !ok || d.Name != "X" {
			t.Fatalf("report %d of 50: %+v, %v", i, d, ok)
		}
	}
	bus.Close()
	close(out)
	<-done
}

// A read request reaches the vehicle as a read of that signal, and is not a write.
func TestRunVehicleInterfaceMgr_RoutesReadRequests(t *testing.T) {
	bus := newFakeBus()
	in, out := make(chan DomainData, 3), make(chan DomainData, 3)
	go runVehicleInterfaceMgr(bus, in, out)
	out <- DomainData{Action: ActionRead, Name: "VehSpd"}
	select {
	case n := <-bus.reads:
		if n != "VehSpd" {
			t.Errorf("read of %q; want VehSpd", n)
		}
	case <-time.After(time.Second):
		t.Fatal("the read request did not reach the vehicle")
	}
	if d, ok := recvWithin(t, bus.writes, 100*time.Millisecond); ok {
		t.Errorf("a read request was also written to the vehicle: %+v", d)
	}
}
