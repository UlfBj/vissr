**(C) 2026 Ford Motor Company**<br>

# VISSR feeder template version 4

This version supports multiple feeders to be used together with the server / state storage.
The server exposes  a feede registration interface over UDS using the sock file "/var/tmp/vissv2/feederReg.sock".
The feeder reads by default the file "feederConfig.json" at startup and uses the information in it to register with the server.
It is possible to configure a different file to be read by the CLI parameter "-c <filename>".
This can be used when starting multiple feeders.

A feeder registers by issuing the following request:
```
Reg-request:{"action": "reg", "name": "xxxx"}
```
If successful the server rsponds with
```
Reg-response:{"action": "reg"", "name": "xxxx", "sockfile": "/x/y/z.sock"}
```
where the sockfile shall be used by the feeder to set up a UDS server listening to requests from the server.
The communication over this UDS channel is identical to the server-feederv3 communication.

A feeder can also at any point de-register with the server by issung the request:
```
Dereg-request:{"action": "dereg", "name": "xxxx"}
```
which if successful get the following response:
```
Dereg-response:{"action": "dereg", "name": "xxxx"}
```
Non-successful requests gets the following error response from the server:
```
Error-response:{"action": "error"}
```
The feeder stops, with a message that says why, if it cannot register: the server must be running, and no other feeder with the same name may be registered.
It deregisters when it is stopped (Ctrl-C, `kill`, or the end of its terminal or screen session), so that it can be started again without restarting the server.
A feeder that is killed with `kill -9`, or crashes, cannot deregister, and then the server must be restarted.

The server does not hold information on which Set request shall be sent to which feeder that is responsible for forwarding it to the underlying vehicle system.
It therefore sends the request to all registered feeders, and then it is the responsibility of the feeders to evaluate which Set requests it shall act on, or just drop.

The current logic used by the feederv4 supports any tree/branch to be defined as the feeder scope,
but it does not support the exclusion of parts of the tree/branch.
This will be added at some later point.

## The vehicle interface manager
The feeder is the same for all vehicles. The part that is specific to how the data is read from, and written to, the vehicle is the *vehicle interface manager*,
and it is the one part that is replaced when the feeder is adapted to a vehicle. It is described in section 8.4.1 of the
[southbound API specification](../../../viss-southbound-api/viss-southbound-api.md).

Each alternative is stored in a directory of its own, `vehIfMgr_xxx`, where xxx tells which interface it supports, together with the files that it needs:

| Alternative | What it is |
|-------------|------------|
| `vehIfMgr_sim` | A simulated vehicle. It replays a trip data file, or generates random data for the signals of the map file. This is the one that is in use as delivered. |
| `vehIfMgr_evic` | An External Vehicle Interface Client. The vehicle interface is a separate program, a node, that can be written in any language, and it talks to the feeder over WebSocket. A template node in Python is included. |

The alternative that is in use is the one whose Go files are in the feeder directory, as `vehIfMgr_xxx.go` and its test file. `feederv4.go` is the same for all of them,
it does not have to be edited to change alternative. To change, copy the `.go` files of the alternative from its directory into this directory, and remove the ones of the previous alternative,
or let the tool do it, from the root of the repository:
```
go run ./feeder/feeder-template/vehifmgrctl list          # the alternatives, and the one in use
go run ./feeder/feeder-template/vehifmgrctl use evic      # make evic the one in use
go run ./feeder/feeder-template/vehifmgrctl verify        # the files in use are those in the directory of the alternative?
go run ./feeder/feeder-template/vehifmgrctl check         # vet and test every alternative, in a temporary copy
```
`use` does not overwrite a file that you have changed, unless it is given the option `-f`. Develop your own alternative as a copy of one of these, in a directory `vehIfMgr_xxx`,
with a file `vehIfMgr_xxx.go`. Each directory has a `go.mod` so that the go tool does not take the files in it for a part of the feeder.

An alternative has the function `initVehicleInterfaceMgr`, and the function `RegisterVehIfMgrFlags` with which it adds the command line options that it needs. The part that is the same for all alternatives
(`vehiclebus.go`) connects a vehicle bus, which is what the alternative implements, to the channels of the feeder, and is not replaced.

The vehicle interface has three operations, and the feeder uses them as follows:

| Operation | Meaning |
|-----------|---------|
| write | set the signal to the value. This is how the Set requests of clients reach the vehicle. |
| read | report the value of the signal now. |
| subscribe | report all the signals that the vehicle side has access to. The vehicle side decides which signals to report, and how often. The feeder subscribes once, at startup. |

Subscribe makes the vehicle side as little intrusive as possible, as it needs no knowledge of the signals that the feeder is interested in. The simulation is silent until it is subscribed to.

### The conversion file (map file)
The map file, `-m`, is the one that the [Domain Conversion Tool](../../../tools/DomainConversionTool) (DCT) creates, and the feeder reads **both formats** of it:

| Format | How DCT creates it | |
|--------|--------------------|-|
| 1 | `--cvtformat 1` | The original format. The example `VssVehicle.cvt` is in this format. |
| 2 | `--cvtformat 2`, which is the default | Has a header, and a capture period for each signal. |

The feeder tells the formats apart itself. It does not start if the file cannot be read, is of a format that it does not know, or is not consistent (e.g. truncated), and it says why: running with a wrong, or no, map would write the vehicle names and values
to the state storage. To run without a map, use `-n`.

A format 2 file has the **capture period** of each signal, which tells how often the vehicle signal is to be read. The feeder reads it and makes it available (`FeederMap.CapturePeriod`, and `FastCapturePeriod` for the fast period, which DCT stores on the
VSS signal that the vehicle signal is paired with), but it does **not** use it: it sends no read requests, as the vehicle interface manager is subscribed to and the vehicle side decides what to report and how often.
The files that the tests use are in `testdata`, they were made by DCT.
### No conversion, option -n
The feeder converts the names and values between the vehicle domain and the VSS domain, with the map file (`-m`) and the scaling file (`-s`). With the option `-n` this *map and scale* function is not used.
The vehicle interface manager then exchanges VSS names and values with the feeder, and the map and scaling files are not read. This is what is wanted when the vehicle side already delivers VSS data.
The simulation can therefore replay both kinds of trip data: a file in the vehicle native format as it is (the default), and a file in the VSS format together with `-n`.

The trip data files of `vehIfMgr_sim` are
| File | Content |
|------|---------|
| `tripdata-native.json` | A trip in the vehicle native format: the vehicle signal names and values of the example map file `VssVehicle.cvt`. Use it without `-n`. |
| `tripdata-vss-mapped.json` | The same trip in the VSS format. Use it with `-n`. |
| `speed-sawtooth-native.json` | The same data as `speed-sawtooth-vss.json`, in the native format. Use it without `-n`, as `runtest.sh startme --native` does. |
| `tripdata-vss.json`, `speed-sawtooth-vss.json`, `truck-trailer-sim-vss.json` | Examples in the VSS format, for use with `-n`. |

Example: `./feederv4 -t vehIfMgr_sim/tripdata-native.json` and `./feederv4 -n -t vehIfMgr_sim/tripdata-vss-mapped.json` give the same data in the state storage.
A test checks that the two files are the same trip.
The runstack.sh bash script is updated to support registration of or or two feeders.
The case wih two feeders is showing a scenario where a truck has Vehicle and Trailer1 trees and a corresponding Vehicle and Trailer1 feeders.

## MongoDB sink
The feeder can additionally store the Set requests it receives from the server in a MongoDB collection.
The sink is disabled by default. Only Set requests that are in the feeder scope are stored.
```
MONGODB_URI=<connection string> ./feederv4 --mongosink [--mongodb <database>] [--mongocoll <collection>]
```
The database and collection names default to "vissr" and "feederSets".

The server delivers a Set request with multiple data points to the feeder as one message per data point.
Data points arriving within 200 ms of each other are treated as the same Set request and are upserted into one document,
with the timestamp of its first data point as _id. The dot-separated path becomes a nested document,
and numeric and boolean values are stored with their native type, also inside array values such as ["118", "95", "75"], e.g. Vehicle.Speed=50 is stored as
```
{"_id": "2026-10-05T23:02:44.611Z", "ts": "2026-10-05T23:02:44.611Z", "Vehicle": {"Speed": 50}, "updatedAt": <date>}
```
Writes are asynchronous, a slow or unreachable database does not block the feeder. If the write queue is full, data points are dropped and an error is logged.
