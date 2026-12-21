# vehIfMgr_evic: an External Vehicle Interface Client

A vehicle interface manager for the feeder template [feederv4](../README.md) where the vehicle interface is a separate program, a *node*, that can be written in any language.
It is the model of the [EVIC feeder](../../../feeder-evic/README.md), with the same wire format, extended with the actions `subscribe` and `read`.
A node written for the EVIC feeder works with it, as a message without an action is a write or a report, which is all that the EVIC feeder knows.

A scenario where it is of interest is that an interface to the vehicle exists, in a language other than Go, e.g. a CAN driver in Python. The node does not have to know anything
about VISSR, the signals, or the conversion. It only reports the signals of the vehicle, and performs the writes that it is asked for.

The files of this alternative are `vehIfMgr_evic.go` and `vehIfMgr_evic_test.go`. Copy them into the feeder directory to use it (the tool `vehifmgrctl use evic` does it).
`evic_node.py` and `test_evic_node.py` are the template of a node in Python, and are not copied.

## The wire protocol
There are two WebSocket channels, one for each direction, as in the EVIC feeder. The messages are JSON text messages. All members are strings. Not TLS protected, which should be added for more than demonstration.

| Channel | Server | Client | Default address |
|---------|--------|--------|-----------------|
| reports, node to feeder | the feeder | the node | `ws://localhost:8001` |
| requests, feeder to node | the node | the feeder | `ws://localhost:8002` |

| Message | Direction | Meaning |
|---------|-----------|---------|
| `{"path": "VehSpd", "value": "100"}` | node to feeder | A report: the value of a signal. |
| `{"path": "VehSpd", "value": "100"}` | feeder to node | A write: set the signal to the value. |
| `{"action": "subscribe"}` | feeder to node | Report all the signals that you have access to, and report them when they change. The node decides which signals, and how often. |
| `{"action": "read", "path": "VehSpd"}` | feeder to node | Report the value of the signal now. |

The names and values are those of the vehicle domain, as the feeder converts them, or VSS names and values if the feeder is started with `-n`.
A node must ignore members that it does not know, and messages that it does not understand.

The feeder subscribes when it starts. As it is not known in which order the feeder and the node are started, the feeder also sends `subscribe` each time that it has connected to the node, so a node that
is started later, or restarted, is subscribed to at once. A node must therefore accept more than one subscribe, and treat them as one. Both sides keep trying to connect to the other, every two seconds,
so they can be started in any order. A request that the feeder has queued while the node was away is sent when the node is back.

A node that gets a subscribe SHOULD report the current value of each of its signals, so that a Get request gets a value from the state storage without waiting for a change.

## Options of the feeder
| Option | Default | Meaning |
|--------|---------|---------|
| `--evicrxport` | `8001` | The port that the feeder listens on for the reports. |
| `-u`, `--evicurl` | `localhost:8002` | The address of the node, that listens for requests. |

## The Python template node
`evic_node.py` is a template of a node. It needs the package `websockets` (`pip install websockets`, version 13 or later).
The only part that is specific to a vehicle is the class `VehicleInterface`: how to read the signals, how to write one, and which signals have changed.
The class `SimulatedVehicle` is a stand-in with the five signals of the example map file, so the node runs without a vehicle:
```
python3 evic_node.py [--feeder-url ws://localhost:8001] [--listen-port 8002] [--period 1.0]
```
It can be used with a feeder that has this alternative:
```
go run ./feeder/feeder-template/vehifmgrctl use evic
cd feeder/feeder-template/feederv4 && go build && ./feederv4
```
To write your own node, make a subclass of `VehicleInterface` and give it to `main()`, or use the protocol above from another language: the node is about 100 lines of logic.

## Tests
`go test` of the feeder with this alternative in use, or `go run ./feeder/feeder-template/vehifmgrctl check evic`, tests the wire format and the bus against a node written in Go, and
against the Python node if there is Python with `websockets` (the environment variable `EVIC_PYTHON` can name the Python to use, otherwise the tests of the Python node are skipped).
`python3 -m unittest test_evic_node` in this directory tests the Python node on its own.