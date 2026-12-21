/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
*
* ----------------------------------------------------------------------------
*
* The vehicle native trip data of vehIfMgr_sim (tripdata-native.json) must be data that the feeder
* can convert with the shipped map and scaling files, and it must give the VSS values that are
* given in tripdata-vss-mapped.json, so that the two files describe the same trip. The feeder
* is started with the native file as it is, and with tripdata-vss-mapped.json together with the option -n.
**/
package main

import (
	"strconv"
	"testing"
)

func numericallyEqual(a, b string) bool {
	if a == b {
		return true
	}
	x, e1 := strconv.ParseFloat(a, 64)
	y, e2 := strconv.ParseFloat(b, 64)
	return e1 == nil && e2 == nil && x == y
}

func TestNativeTripData_ConvertsToTheVssSignalsWithTheShippedMap(t *testing.T) {
	fm := readFeederMap("VssVehicle.cvt")
	scalingDataList = readscalingDataList("VssVehicleScaling.json")
	native := readSimulatedData("vehIfMgr_sim/tripdata-native.json")
	if len(native) == 0 {
		t.Fatal("tripdata-native.json is missing or empty")
	}
	for _, item := range native {
		if len(item.Dp) == 0 {
			t.Errorf("%s has no samples", item.Path)
		}
		for i, dp := range item.Dp {
			vss := convertDomainData(false, DomainData{Name: item.Path, Value: dp.Value}, fm)
			if vss.Name == item.Path || vss.Value == "" || len(vss.Value) > 11 && vss.Value[:11] == "viss-inline" {
				t.Errorf("%s sample %d = %q does not convert to a VSS signal: %+v", item.Path, i, dp.Value, vss)
				continue
			}
			back := convertDomainData(true, vss, fm)
			if back.Name != item.Path || !numericallyEqual(back.Value, dp.Value) {
				t.Errorf("%s sample %d: %q -> %+v -> %+v does not give the value back", item.Path, i, dp.Value, vss, back)
			}
		}
	}
}

// The VSS data file of the same trip (the one that the feeder uses with the option -n) has
// the same VSS signals and values as the native file has after the conversion.
func TestNativeTripData_IsTheSameTripAsTheVssFile(t *testing.T) {
	fm := readFeederMap("VssVehicle.cvt")
	scalingDataList = readscalingDataList("VssVehicleScaling.json")
	native := readSimulatedData("vehIfMgr_sim/tripdata-native.json")
	vssFile := readSimulatedData("vehIfMgr_sim/tripdata-vss-mapped.json")
	vssByName := map[string][]DpItem{}
	for _, it := range vssFile {
		vssByName[it.Path] = it.Dp
	}
	for _, item := range native {
		vssName := convertDomainData(false, DomainData{Name: item.Path, Value: item.Dp[0].Value}, fm).Name
		ref, ok := vssByName[vssName]
		if !ok {
			continue // the VSS file has more, or other, signals: only the ones in both are compared
		}
		for i := 0; i < len(item.Dp) && i < len(ref); i++ {
			got := convertDomainData(false, DomainData{Name: item.Path, Value: item.Dp[i].Value}, fm).Value
			if !numericallyEqual(got, ref[i].Value) {
				t.Errorf("%s sample %d: native %q gives %q, the VSS file has %q", vssName, i, item.Dp[i].Value, got, ref[i].Value)
			}
		}
	}
}
