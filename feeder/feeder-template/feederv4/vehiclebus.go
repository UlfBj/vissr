/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
*
* ----------------------------------------------------------------------------
*
* The part of the vehicle interface manager that is the same for all implementations of it
* (vehIfMgr_xxx.go): the connection between a vehicle bus and the channels of the feeder.
* See section 8.4.1 of the southbound API specification (viss-southbound-api).
*
* An implementation only has to provide a vehicleBus, and call runVehicleInterfaceMgr from
* its initVehicleInterfaceMgr. This file is not replaced when the implementation is replaced.
**/
package main

import (
	"strings"

	"github.com/covesa/vissr/utils"
)

// vehicleBus is what the interface manager talks to: the vehicle, or whatever represents it.
// It is the vehicleBus of section 8.4.1.4 of the specification.
type vehicleBus interface {
	// Receive blocks until the vehicle reports a signal. ok is false when the bus is closed.
	Receive() (data DomainData, ok bool)
	// Write requests the vehicle to set the signal to the value.
	Write(data DomainData)
	// Read requests the vehicle to report the signal now.
	Read(name string)
	// Subscribe tells the vehicle to report all its signals, at the pace of its own choice.
	Subscribe()
	// Close stops the bus.
	Close()
}

// runVehicleInterfaceMgr connects a vehicle bus to the channels of the feeder. It returns when
// outputChan is closed.
//
// The reports of the vehicle are sent to the feeder with a blocking send, so that no report is lost
// when the feeder is busy, e.g. waiting for a state storage write. This is safe because the vehicle
// to feeder direction has a goroutine of its own: outputChan is read all the time, so the feeder, which
// handles both directions in one loop, can never be blocked sending to the vehicle (requirement 5 of
// section 8.4.1.3 of the specification).
func runVehicleInterfaceMgr(bus vehicleBus, inputChan chan DomainData, outputChan chan DomainData) {
	stop := make(chan struct{})
	defer close(stop)
	go func() { // vehicle to feeder
		for {
			data, ok := bus.Receive()
			if !ok {
				return
			}
			select {
			case inputChan <- data:
			case <-stop:
				return
			}
		}
	}()
	for out := range outputChan { // feeder to vehicle
		switch out.Action {
		case ActionSubscribe:
			bus.Subscribe()
		case ActionRead:
			bus.Read(out.Name)
		default:
			if len(out.Name) == 0 || strings.HasPrefix(out.Value, utils.InlineErrorPrefix) {
				continue // a Set request that could not be converted, it must not reach the vehicle
			}
			utils.Info.Printf("Data for calling the vehicle interface: Name=%s, Value=%s", out.Name, out.Value)
			bus.Write(out)
		}
	}
	bus.Close()
}
