/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
*
* ----------------------------------------------------------------------------
*
* Tests of the map and scale function of the feeder (runFeederLoop), which is the same for all
* vehicle interface managers, together with the vehicle interface manager that is in use. The
* channel to the state storage and the server are the ones that the test plays, so no server or database is needed.
**/
package main

import (
	"testing"
	"time"
)

type loopChans struct {
	vssIn, vssOut, vehIn, vehOut chan DomainData
}

// startManager runs the vehicle interface manager on the loop channels, and ends it when the test ends.
func startManager(t *testing.T, c *loopChans, bus vehicleBus) {
	t.Helper()
	done := make(chan struct{})
	go func() { runVehicleInterfaceMgr(bus, c.vehIn, c.vehOut); close(done) }()
	t.Cleanup(func() { bus.Close(); close(c.vehOut); <-done })
}

func startLoop(t *testing.T, noConversion bool, fm []FeederMap) *loopChans {
	t.Helper()
	c := &loopChans{vssIn: make(chan DomainData, 3), vssOut: make(chan DomainData, 3), vehIn: make(chan DomainData, 3), vehOut: make(chan DomainData, 3)}
	stop := make(chan struct{})
	loopDone := make(chan struct{})
	go func() { runFeederLoop(c.vssIn, c.vssOut, c.vehIn, c.vehOut, fm, noConversion, stop); close(loopDone) }()
	// Everything that a test starts is ended before the next test begins: the conversion reads
	// the globals that other tests set.
	t.Cleanup(func() { close(stop); <-loopDone })
	return c
}

func within(t *testing.T, ch chan DomainData, what string) DomainData {
	t.Helper()
	select {
	case d := <-ch:
		return d
	case <-time.After(2 * time.Second):
		t.Fatalf("timeout waiting for %s", what)
	}
	return DomainData{}
}

func TestRunFeederLoop_ConvertsBothWaysByDefault(t *testing.T) {
	fm := readFeederMap("VssVehicle.cvt")
	scalingDataList = readscalingDataList("VssVehicleScaling.json")
	c := startLoop(t, false, fm)
	c.vehIn <- DomainData{Name: "VehSpd", Value: "100"}
	if d := within(t, c.vssOut, "the VSS side"); d.Name != "Vehicle.Speed" || d.Value != "160.9344" {
		t.Errorf("vehicle to VSS: %+v", d)
	}
	c.vssIn <- DomainData{Name: "Vehicle.LowVoltageSystemState", Value: "ON"}
	if d := within(t, c.vehOut, "the vehicle side"); d.Name != "LVoltSysSt" || d.Value != "4" {
		t.Errorf("VSS to vehicle: %+v", d)
	}
}

// The option -n: the names and values pass as they are, in both directions, also when there is a map.
func TestRunFeederLoop_NoConversionPassesDataAsItIs(t *testing.T) {
	fm := readFeederMap("VssVehicle.cvt")
	scalingDataList = readscalingDataList("VssVehicleScaling.json")
	for _, withMap := range []bool{false, true} {
		var m []FeederMap
		if withMap {
			m = fm
		}
		c := startLoop(t, true, m)
		c.vehIn <- DomainData{Name: "Vehicle.Speed", Value: "100"}
		if d := within(t, c.vssOut, "the VSS side"); d.Name != "Vehicle.Speed" || d.Value != "100" {
			t.Errorf("withMap=%v vehicle to VSS: %+v", withMap, d)
		}
		c.vssIn <- DomainData{Name: "Vehicle.Speed", Value: "100"}
		if d := within(t, c.vehOut, "the vehicle side"); d.Name != "Vehicle.Speed" || d.Value != "100" {
			t.Errorf("withMap=%v VSS to vehicle: %+v", withMap, d)
		}
		c.vehIn <- DomainData{Name: "Vehicle.NotInAnyMap", Value: "x"}
		if d := within(t, c.vssOut, "the VSS side"); d.Value != "x" {
			t.Errorf("withMap=%v: a name that is not in the map must not be an error with -n: %+v", withMap, d)
		}
	}
}
