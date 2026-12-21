# (C) 2026 Ford Motor Company
#
# All files and artifacts in the repository at https://github.com/covesa/vissr
# are licensed under the provisions of the license provided by the LICENSE
# file in this repository.
"""
Tests of the template node evic_node.py, without a feeder and without a network.

    python3 -m unittest test_evic_node          (in this directory)
"""

import asyncio
import json
import random
import unittest

import evic_node
from evic_node import Node, SimulatedVehicle, VehicleInterface, parse_request, report


class RecordingVehicle(VehicleInterface):
    def __init__(self):
        self.values = {"A": "1", "B": "2"}
        self.writes = []
        self.changes = []

    def signals(self):
        return dict(self.values)

    def read(self, name):
        return self.values.get(name)

    def write(self, name, value):
        self.writes.append((name, value))

    def poll_changes(self):
        return self.changes.pop(0) if self.changes else {}


def drain(node):
    out = []
    while not node.reports.empty():
        out.append(json.loads(node.reports.get_nowait()))
    return out


class ParseRequestTest(unittest.TestCase):
    def test_valid_requests(self):
        self.assertEqual(parse_request('{"action": "subscribe"}')["action"], "subscribe")
        self.assertEqual(parse_request('{"action": "read", "path": "A"}')["path"], "A")
        self.assertEqual(parse_request('{"path": "A", "value": "1"}')["value"], "1")
        # unknown members are ignored
        self.assertIsNotNone(parse_request('{"action": "subscribe", "extra": 1}'))

    def test_invalid_requests(self):
        for message in ['not json', '[]', '5', 'null', '{}', '{"path": "A"}', '{"value": "1"}',
                        '{"path": 1, "value": "1"}', '{"path": "A", "value": 1}',
                        '{"action": "read"}', '{"action": "read", "path": 3}',
                        '{"action": "frobnicate"}', None, b'\xff\xfe']:
            self.assertIsNone(parse_request(message), message)

    def test_report_is_the_wire_format_of_the_feeder(self):
        self.assertEqual(json.loads(report("VehSpd", "100")), {"path": "VehSpd", "value": "100"})
        self.assertEqual(json.loads(report("A", 'say "hi"'))["value"], 'say "hi"')


class NodeTest(unittest.TestCase):
    def setUp(self):
        self.loop = asyncio.new_event_loop()
        asyncio.set_event_loop(self.loop)
        self.addCleanup(self.loop.close)
        self.vehicle = RecordingVehicle()
        self.node = Node(self.vehicle)

    def test_nothing_is_reported_before_subscribe(self):
        self.assertEqual(drain(self.node), [])
        self.assertFalse(self.node.subscribed)

    def test_subscribe_reports_every_signal_once(self):
        self.node.handle_request('{"action": "subscribe"}')
        self.assertEqual(sorted(r["path"] for r in drain(self.node)), ["A", "B"])
        self.assertTrue(self.node.subscribed)

    def test_a_second_subscribe_is_treated_as_the_first(self):
        # the feeder subscribes at startup and again each time that it has connected
        self.node.handle_request('{"action": "subscribe"}')
        drain(self.node)
        self.node.handle_request('{"action": "subscribe"}')
        self.assertEqual(drain(self.node), [])

    def test_read_reports_the_one_signal_also_when_not_subscribed(self):
        self.node.handle_request('{"action": "read", "path": "B"}')
        self.assertEqual(drain(self.node), [{"path": "B", "value": "2"}])

    def test_read_of_an_unknown_signal_reports_nothing(self):
        self.node.handle_request('{"action": "read", "path": "Nope"}')
        self.assertEqual(drain(self.node), [])

    def test_write_goes_to_the_vehicle_and_is_not_reported_by_itself(self):
        self.node.handle_request('{"path": "A", "value": "9"}')
        self.assertEqual(self.vehicle.writes, [("A", "9")])
        self.assertEqual(drain(self.node), [])

    def test_invalid_requests_are_ignored_and_do_not_stop_the_node(self):
        for message in ['junk', '{"path": "A"}', '{"action": "read"}', '[]']:
            self.node.handle_request(message)
        self.assertEqual(self.vehicle.writes, [])
        self.node.handle_request('{"action": "subscribe"}')
        self.assertEqual(len(drain(self.node)), 2)

    def test_a_full_report_queue_drops_instead_of_blocking(self):
        small = Node(self.vehicle)
        small.reports = asyncio.Queue(maxsize=1)
        small.handle_request('{"action": "subscribe"}')  # two signals, room for one
        self.assertEqual(small.reports.qsize(), 1)

    def test_changes_are_reported_by_the_capture_loop_only_while_subscribed(self):
        self.vehicle.changes = [{"A": "5"}, {"A": "6"}]
        self.node.period = 0.01

        async def scenario():
            task = asyncio.ensure_future(self.node.capture_loop())
            await asyncio.sleep(0.05)
            self.assertEqual(drain(self.node), [])  # not subscribed: the vehicle is not polled
            self.assertEqual(len(self.vehicle.changes), 2)
            self.node.handle_request('{"action": "subscribe"}')
            drain(self.node)
            await asyncio.sleep(0.08)
            task.cancel()
            reports = drain(self.node)
            self.assertEqual(reports[:2], [{"path": "A", "value": "5"}, {"path": "A", "value": "6"}])

        self.loop.run_until_complete(scenario())


class SimulatedVehicleTest(unittest.TestCase):
    def test_the_signals_are_those_of_the_example_conversion_file(self):
        self.assertEqual(sorted(SimulatedVehicle().signals()), sorted(["VehSpd", "TrMetRead", "GpsLong", "LVoltSysSt", "GpsFxTy"]))

    def test_values_are_strings_and_a_write_takes_effect(self):
        v = SimulatedVehicle(random.Random(1))
        self.assertTrue(all(isinstance(x, str) for x in v.signals().values()))
        v.write("GpsFxTy", "3")
        self.assertEqual(v.read("GpsFxTy"), "3")
        v.write("NotASignal", "1")
        self.assertIsNone(v.read("NotASignal"))

    def test_poll_changes_returns_one_changed_signal_with_a_string_value(self):
        v = SimulatedVehicle(random.Random(1))
        for _ in range(10):
            changes = v.poll_changes()
            self.assertEqual(len(changes), 1)
            (name, value), = changes.items()
            self.assertIsInstance(value, str)
            self.assertEqual(v.read(name), value)


if __name__ == "__main__":
    unittest.main()
