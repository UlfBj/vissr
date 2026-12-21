/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
*
* ----------------------------------------------------------------------------
*
* The simulated vehicle together with the map and scale function of the feeder (runFeederLoop,
* see feederv4_loop_test.go), with trip data in the vehicle native format and in the VSS format.
**/
package main

import (
	"testing"
	"time"
)

// The whole chain of the simulation with trip data in the native format: vehicle simulation ->
// vehicle interface manager -> map and scale -> the VSS side, and a Set from the VSS side back to the vehicle.
func TestSimulationWithNativeTripData_ReachesTheVssSideConverted(t *testing.T) {
	fm := readFeederMap("VssVehicle.cvt")
	scalingDataList = readscalingDataList("VssVehicleScaling.json")
	a, b := simTripPeriod, simRandomPeriod
	simTripPeriod, simRandomPeriod = 5*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { simTripPeriod, simRandomPeriod = a, b })

	trip := readSimulatedData("vehIfMgr_sim/tripdata-native.json")
	c := startLoop(t, false, fm)
	startManager(t, c, newSimBus(fm, trip, nil))
	c.vehOut <- DomainData{Action: ActionSubscribe} // as main() does

	vss := map[string]string{}
	deadline := time.After(5 * time.Second)
	for len(vss) < 5 {
		select {
		case d := <-c.vssOut:
			vss[d.Name] = d.Value
		case <-deadline:
			t.Fatalf("the VSS side got only %v", vss)
		}
	}
	for _, name := range []string{"Vehicle.Speed", "Vehicle.TripMeterReading", "Vehicle.CurrentLocation.Longitude", "Vehicle.LowVoltageSystemState", "Vehicle.CurrentLocation.GNSSReceiver.FixType"} {
		if v, ok := vss[name]; !ok || len(v) >= 11 && v[:11] == "viss-inline" {
			t.Errorf("%s = %q, %v; want a converted VSS value", name, v, ok)
		}
	}

	// a Set from the server side is converted to the vehicle name and value, and the vehicle reports the actuation
	c.vssIn <- DomainData{Name: "Vehicle.TripMeterReading", Value: "2000.0"}
	deadline = time.After(5 * time.Second)
	for {
		select {
		case d := <-c.vssOut:
			if d.Name == "Vehicle.TripMeterReading" && numericallyEqual(d.Value, "2000.0") {
				return
			}
		case <-deadline:
			t.Fatal("the actuation of the Set was never reported")
		}
	}
}

// The same with VSS trip data and -n: no map is needed.
func TestSimulationWithVssTripDataAndNoConversion(t *testing.T) {
	a, b := simTripPeriod, simRandomPeriod
	simTripPeriod, simRandomPeriod = 5*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { simTripPeriod, simRandomPeriod = a, b })
	trip := readSimulatedData("vehIfMgr_sim/tripdata-vss-mapped.json")
	c := startLoop(t, true, nil)
	startManager(t, c, newSimBus(nil, trip, nil))
	c.vehOut <- DomainData{Action: ActionSubscribe}
	seen := map[string]bool{}
	deadline := time.After(5 * time.Second)
	for len(seen) < 5 {
		select {
		case d := <-c.vssOut:
			seen[d.Name] = true
		case <-deadline:
			t.Fatalf("the VSS side got only %v", seen)
		}
	}
	if !seen["Vehicle.Speed"] || !seen["Vehicle.LowVoltageSystemState"] {
		t.Errorf("signals = %v", seen)
	}
}
