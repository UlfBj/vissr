#!/bin/bash

usage() {
	echo "usage: $0 startme [--native] | stopme"
	echo "  --native  start the feeder without -n, with trip data in the vehicle native format, so that the"
	echo "            data is converted by the map and scale function. Without it the data is in the VSS format."
}

startme() {
	# The simulated vehicle of the feeder replays the same data in both cases. By default it is in the VSS
	# format, and the feeder passes it on without conversion (-n). With --native it is in the vehicle native
	# format (VehSpd, mph), and the feeder converts it to VSS (Vehicle.Speed, km/h) with VssVehicle.cvt and
	# VssVehicleScaling.json.
	feederArgs="-n -t vehIfMgr_sim/speed-sawtooth-vss.json"
	if [ "$1" = "--native" ]; then
		feederArgs="-t vehIfMgr_sim/speed-sawtooth-native.json"
	fi

	# VIN used in the MQTT server topic /<VIN>/Vehicle. The server and the testClient
	# must use the same value (both read MQTT_VIN), so it is set here.
	export MQTT_VIN="${MQTT_VIN:-WVWZZZ1KZEW000000}"
	# MQTT broker: by default a local Mosquitto broker is started in Docker
	# (see paho-mqtt/local-broker.sh). To use the public broker instead, run:
	#   MQTT_BROKER_ADDR=test.mosquitto.org ./runtest.sh startme
	export MQTT_BROKER_ADDR="${MQTT_BROKER_ADDR:-127.0.0.1}"
	./paho-mqtt/local-broker.sh start || exit 1

	echo "Building server..."
	cd server/vissv2server
	go build && mkdir -p logs
	cd ../../
	echo "Starting server"
	screen -S vissv2server -dm bash -c "pushd server/vissv2server && ./vissv2server -m -d &> ./logs/vissv2server-log.txt && popd"

	echo "Building feederv4..."
	cd feeder/feeder-template/feederv4
	go build && mkdir -p logs
	cd ../../../
	sleep 1s
	echo "Starting feederv4"
	screen -S feederv4 -dm bash -c "pushd feeder/feeder-template/feederv4 && ./feederv4 $feederArgs &> ./logs/feederv4-log.txt && popd"

	sleep 2s
	echo "Building testClient..."
	cd client/client-1.0/testClient
	go build
	cd ../../../
	echo "Starting testClient"
	screen -S testClient bash -c "pushd client/client-1.0/testClient && go build && ./testClient -m 4 && popd"

	screen -list
}

stopme() {
	echo "Stopping feederv4"
	screen -X -S feederv4 quit

	echo "Stopping vissv2server"
	screen -X -S vissv2server quit

	sleep 1s
	screen -wipe
}

stopbroker() {
	./paho-mqtt/local-broker.sh stop
}

if [ $# -lt 1 ] || [ $# -gt 2 ] || { [ $# -eq 2 ] && { [ "$1" != "startme" ] || [ "$2" != "--native" ]; }; }
then
	usage $0
	exit 1
fi

case "$1" in 
	startme)
		stopme
		startme "$2" ;;
	stopme)
		stopme
		stopbroker
		;;
	*)
		usage
		exit 1
		;;
esac
