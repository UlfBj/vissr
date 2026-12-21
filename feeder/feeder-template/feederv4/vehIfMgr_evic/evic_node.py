#!/usr/bin/env python3
# (C) 2026 Ford Motor Company
#
# All files and artifacts in the repository at https://github.com/covesa/vissr
# are licensed under the provisions of the license provided by the LICENSE
# file in this repository.
"""
Template of an external vehicle interface node, the other end of vehIfMgr_evic of the feeder.

The feeder (feederv4 with vehIfMgr_evic.go) and this node talk over two WebSocket channels,
one for each direction, with JSON text messages that have string members, see README.md:

    node to feeder:  the node is the WebSocket client, the feeder listens (default ws://localhost:8001)
        {"path": "VehSpd", "value": "100"}          a report of a signal

    feeder to node:  the node is the WebSocket server (default ws://localhost:8002)
        {"action": "subscribe"}                      report all your signals, at your own pace
        {"action": "read", "path": "VehSpd"}         report this signal now
        {"path": "VehSpd", "value": "100"}           write: set the signal to the value

The names and values are those of the vehicle domain, as the feeder converts them. If the feeder
is started with the option -n they are VSS names and values.

To use the template, implement the class VehicleInterface, which is the only part that is specific to
the vehicle: how signals are read from, and written to, the vehicle. The class that is provided,
SimulatedVehicle, is a stand-in that makes the node run without a vehicle.

    python3 evic_node.py [--feeder-url ws://localhost:8001] [--listen-port 8002]

Requires the package websockets (pip install websockets), version 13 or later.
"""

import argparse
import asyncio
import json
import logging
import random
from typing import Callable, Dict, Optional

from websockets.asyncio.client import connect
from websockets.asyncio.server import serve

log = logging.getLogger("evic_node")


class VehicleInterface:
    """What to implement for a vehicle. All values are strings."""

    def signals(self) -> Dict[str, str]:
        """The current value of every signal that the node has access to: {name: value}."""
        raise NotImplementedError

    def read(self, name: str) -> Optional[str]:
        """The current value of the signal, or None if the node has no such signal."""
        raise NotImplementedError

    def write(self, name: str, value: str) -> None:
        """Request the vehicle to set the signal. The vehicle reports the result by its own means,
        e.g. a new value of the signal on the vehicle bus, which is then reported to the feeder."""
        raise NotImplementedError

    def poll_changes(self) -> Dict[str, str]:
        """Called regularly while the feeder is subscribed. Returns the signals that have a new
        value since the last call: {name: value}. This is where the node decides the pace."""
        raise NotImplementedError


class SimulatedVehicle(VehicleInterface):
    """A stand-in for a vehicle: a few signals of the example conversion file of the feeder
    templates (VssVehicle.cvt) with values that change, and writes that take effect at once."""

    def __init__(self, rng: Optional[random.Random] = None):
        self._rng = rng or random.Random()
        self._values = {"VehSpd": "0", "TrMetRead": "1000.0", "GpsLong": "56.0202", "LVoltSysSt": "4", "GpsFxTy": "5"}

    def signals(self) -> Dict[str, str]:
        return dict(self._values)

    def read(self, name: str) -> Optional[str]:
        return self._values.get(name)

    def write(self, name: str, value: str) -> None:
        if name in self._values:
            self._values[name] = value

    def poll_changes(self) -> Dict[str, str]:
        name = self._rng.choice(["VehSpd", "TrMetRead"])
        if name == "VehSpd":
            self._values[name] = str(self._rng.randint(0, 120))
        else:
            self._values[name] = "%.1f" % (float(self._values[name]) + 1)
        return {name: self._values[name]}


def parse_request(message) -> Optional[dict]:
    """Parse a request from the feeder. Returns None if it is not a valid request. Unknown members
    are ignored, so that the feeder can be extended."""
    try:
        request = json.loads(message)
    except (TypeError, ValueError):
        return None
    if not isinstance(request, dict):
        return None
    action = request.get("action", "")
    if action not in ("", "subscribe", "read"):
        return None
    if action in ("", "read") and not isinstance(request.get("path"), str):
        return None
    if action == "" and not isinstance(request.get("value"), str):
        return None
    return request


def report(name: str, value: str) -> str:
    return json.dumps({"path": name, "value": value})


class Node:
    """The node. The feeder and the vehicle are connected by two queues, so that the vehicle
    interface does not depend on the WebSocket library."""

    def __init__(self, vehicle: VehicleInterface, period: float = 1.0):
        self.vehicle = vehicle
        self.period = period                # the pace of the reports while subscribed
        self.subscribed = False
        self.reports: "asyncio.Queue[str]" = asyncio.Queue(maxsize=1000)

    def handle_request(self, message) -> None:
        """Handle one message from the feeder."""
        request = parse_request(message)
        if request is None:
            log.warning("ignoring invalid request: %r", message)
            return
        action = request.get("action", "")
        if action == "subscribe":
            # A feeder sends subscribe each time it connects, so it may come more than once.
            if not self.subscribed:
                self.subscribed = True
                self._queue_all()
        elif action == "read":
            value = self.vehicle.read(request["path"])
            if value is None:
                log.warning("read of unknown signal %s", request["path"])
            else:
                self._queue(request["path"], value)
        else:
            self.vehicle.write(request["path"], request["value"])

    def _queue(self, name: str, value: str) -> None:
        try:
            self.reports.put_nowait(report(name, value))
        except asyncio.QueueFull:
            log.warning("the feeder is not consuming reports, dropping %s", name)

    def _queue_all(self) -> None:
        for name, value in self.vehicle.signals().items():
            self._queue(name, value)

    async def capture_loop(self) -> None:
        """Reports the changes of the vehicle, at the pace of the node, as long as it is subscribed."""
        while True:
            await asyncio.sleep(self.period)
            if self.subscribed:
                for name, value in self.vehicle.poll_changes().items():
                    self._queue(name, value)

    async def serve_requests(self, websocket) -> None:
        """One connection from the feeder. A new connection is a feeder that has (re)started, so the
        subscription is renewed by the subscribe message that it sends."""
        log.info("feeder connected")
        self.subscribed = False
        try:
            async for message in websocket:
                self.handle_request(message)
        finally:
            log.info("feeder disconnected")

    async def send_reports(self, feeder_url: str) -> None:
        """Keeps a connection to the feeder for the reports, and reconnects if it is lost."""
        while True:
            try:
                async with connect(feeder_url) as websocket:
                    log.info("connected to the feeder at %s", feeder_url)
                    while True:
                        await websocket.send(await self.reports.get())
            except OSError as e:
                log.info("cannot connect to the feeder at %s (%s), retrying", feeder_url, e)
                await asyncio.sleep(2)
            except Exception as e:  # the connection was lost
                log.info("connection to the feeder lost (%s), reconnecting", e)
                await asyncio.sleep(1)

    async def run(self, feeder_url: str, host: str, port: int) -> None:
        async with serve(self.serve_requests, host, port):
            log.info("listening for the feeder on ws://%s:%d", host, port)
            await asyncio.gather(self.send_reports(feeder_url), self.capture_loop())


def main(argv=None, vehicle_factory: Callable[[], VehicleInterface] = SimulatedVehicle) -> None:
    parser = argparse.ArgumentParser(description="External vehicle interface node for the VISSR feeder")
    parser.add_argument("--feeder-url", default="ws://localhost:8001", help="where the feeder listens for reports")
    parser.add_argument("--listen-host", default="localhost", help="the address to listen on for requests from the feeder")
    parser.add_argument("--listen-port", type=int, default=8002, help="the port to listen on for requests from the feeder")
    parser.add_argument("--period", type=float, default=1.0, help="seconds between the reports of the changes of the vehicle")
    parser.add_argument("--loglevel", default="INFO")
    args = parser.parse_args(argv)
    logging.basicConfig(level=args.loglevel.upper(), format="%(asctime)s %(levelname)s %(message)s")
    node = Node(vehicle_factory(), args.period)
    try:
        asyncio.run(node.run(args.feeder_url, args.listen_host, args.listen_port))
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()
