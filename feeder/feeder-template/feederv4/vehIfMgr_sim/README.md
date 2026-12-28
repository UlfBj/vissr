# vehIfMgr_sim: a simulated vehicle

A vehicle interface manager for the feeder template [feederv4](../README.md) that simulates a vehicle.
It is the one that is in use as delivered. See the README of the feeder for how to change the vehicle interface manager.

The files of this alternative are `vehIfMgr_sim.go`, `vehIfMgr_sim_test.go` and `vehIfMgr_sim_nativedata_test.go`, and the trip data files.
Copy the `.go` files into the feeder directory to use it (the tool `vehifmgrctl use sim` does it).

## What it simulates
The simulated vehicle is silent until the feeder subscribes to it, which the feeder does at startup. It then reports its signals:

* **With a trip data file** (option `-t <file>`), all the signals of the file once per second, sample by sample, from the first sample to the last, and then it starts over.
* **Without a file**, one random signal of the map file, every third second. A random signal is one of the vehicle side signals of the map, which needs a feeder without `-n`.

A write to the vehicle, a Set request, is simulated as an actuation that takes time. With trip data, the signal is reported in ten steps, one per second, from 0 to the requested value.
Without trip data the signal is reported in ten steps that count up to the requested value, and then random data is reported again. A read request gives nothing,
as the simulated vehicle reports everything by itself.

## Trip data files
A file has the format `[{"path": "X", "dp": [{"ts": "T", "value": "V"}, ..]}, ..]`. All signals should have the same number of samples, the timestamps are not used.
The names and values are those that the feeder is given by the vehicle interface manager. They are in the **vehicle native format** if the feeder converts the data (the default), and in the
**VSS format** if the feeder is started with the option `-n`.

| File | Format | Use |
|------|--------|-----|
| `tripdata-native.json` | vehicle native | `./feederv4 -t vehIfMgr_sim/tripdata-native.json`. The signals of the example map file `VssVehicle.cvt`. |
| `tripdata-vss-mapped.json` | VSS | `./feederv4 -n -t vehIfMgr_sim/tripdata-vss-mapped.json`. The same trip as the native file. |
| `tripdata-vss.json` | VSS | `-n`. The original example, with signals that the example map file does not have. |
| `speed-sawtooth-vss.json` | VSS | `-n`. Used by `runtest.sh`. |
| `speed-sawtooth-native.json` | vehicle native | The same data. Used by `runtest.sh startme --native`. |
| `truck-trailer-sim-vss.json` | VSS | `-n`. For a feeder with the scope `Vehicle` and a second one with `Trailer1`, see `runstack.sh`. |

The native trip file was made from the VSS one through the conversion of the feeder, so a test (`vehIfMgr_sim_nativedata_test.go`) can check that the two are the same trip, and that every value of the native file can be converted.
If you use another map file, make a native trip data file for it: the signal names and values are those of the vehicle domain of that file.

## Options
| Option | Meaning |
|--------|---------|
| `-t`, `--tripdatafile` | The trip data file. If it is not given the simulator generates random data. |