/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
*
* ----------------------------------------------------------------------------
*
* vehIfMgr_sim: a vehicle interface manager that simulates a vehicle.
*
* It is one implementation of the vehicle interface manager of the feeder template, see
* section 8.4.1 of the southbound API specification (viss-southbound-api). The feeder is
* implemented in feederv4.go and does not know which implementation it uses.
* To use another implementation, replace this file by the one of the alternative, see
* README.md in this directory.
*
* The simulated vehicle
*   - has the signals of a trip data file, or, if no file is given, the vehicle side signals
*     of the map file, which then get random values,
*   - starts to report its signals when it gets a subscribe request,
*   - reports all signals once per second (trip data) or one random signal per 3 seconds,
*   - simulates that a write takes some time to be performed: the value of the signal is then
*     reported in steps.
*
* The names and values of the trip data file are what the file contains. They are VSS names
* and values if the feeder is started with the option -n (no conversion) and the file is a
* VSS format file, and vehicle names and values if the file is a vehicle format file and the
* feeder converts the data, which is the default. The feeder decides, not this file.
**/
package main

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/akamensky/argparse"
	"github.com/covesa/vissr/utils"
)

// DataItem and DpItem are the format of the trip data files:
// [{"path": "X", "dp": [{"ts": "T", "value": "V"}, ...]}, ...]
type DataItem struct {
	Path string   `json:"path"`
	Dp   []DpItem `json:"dp"`
}

type DpItem struct {
	Ts    string `json:"ts"`
	Value string `json:"value"`
}

// simulation timing, variables so that tests can speed them up
var (
	simTripPeriod   = 1 * time.Second // time between two samples of trip data
	simRandomPeriod = 3 * time.Second // time between two random signals
)

const simActuationSteps = 10 // also in simulateInput, which steps 10 times
const simMaxParallelActuations = 5

var simTripDataFile string

// RegisterVehIfMgrFlags is called by the feeder before the command line is parsed, so that this
// implementation can define the options that it needs. See feederv4.go.
func RegisterVehIfMgrFlags(parser *argparse.Parser) func() {
	tripDataFile := parser.String("t", "tripdatafile", &argparse.Options{
		Required: false,
		Help:     "Filename for simulated trip data. If it is not given the simulator generates random data for the signals of the map file",
		Default:  ""})
	return func() { simTripDataFile = *tripDataFile }
}

// initVehicleInterfaceMgr is the vehicle interface manager, see section 8.4.1 of the specification.
func initVehicleInterfaceMgr(fMap []FeederMap, inputChan chan DomainData, outputChan chan DomainData) {
	trip, err := loadSimulation(fMap, simTripDataFile)
	if err != nil {
		utils.Error.Printf("initVehicleInterfaceMgr: %s", err)
		feederExit(1)
	}
	runVehicleInterfaceMgr(newSimBus(fMap, trip, nil), inputChan, outputChan)
}

// loadSimulation reads the trip data file, if there is one, and checks that there is something to simulate:
// either trip data, or a map file with vehicle side signals that random data can be generated for.
// The map is not read when the feeder is started with -n (no conversion), so then trip data is required.
func loadSimulation(fMap []FeederMap, tripDataFile string) ([]DataItem, error) {
	if len(tripDataFile) > 0 {
		trip := readSimulatedData(tripDataFile)
		if len(trip) == 0 {
			return nil, fmt.Errorf("trip data file %s not found or empty", tripDataFile)
		}
		return trip, nil
	}
	if getRandomVssfMapIndex(fMap, nil) < 0 {
		return nil, fmt.Errorf("nothing to simulate: give a trip data file with -t. Random data is generated for the vehicle side signals of the map file, and there are none (the map file is not read with -n)")
	}
	return nil, nil
}

// ---------------------------------------------------------------------------------------------
// The simulated vehicle
// ---------------------------------------------------------------------------------------------

type simBus struct {
	fMap      []FeederMap
	trip      []DataItem
	rand      intner
	reports   chan DomainData
	writes    chan DomainData
	subscribe chan struct{}
	done      chan struct{}
	closeOnce sync.Once
	period    time.Duration // time between two reports, fixed when the bus is created
}

// newSimBus creates the simulated vehicle and starts it. If trip is empty random data is
// generated for the vehicle side signals of fMap. r is the source of random numbers, nil = math/rand.
func newSimBus(fMap []FeederMap, trip []DataItem, r intner) *simBus {
	b := &simBus{
		fMap:      fMap,
		trip:      trip,
		rand:      orGlobalRand(r),
		reports:   make(chan DomainData, 64),
		writes:    make(chan DomainData, 16),
		subscribe: make(chan struct{}, 1),
		done:      make(chan struct{}),
		period:    simPeriod(len(trip) > 0),
	}
	go b.run()
	return b
}

func (b *simBus) Receive() (DomainData, bool) {
	select {
	case d := <-b.reports:
		return d, true
	case <-b.done:
		return DomainData{}, false
	}
}

func (b *simBus) Write(data DomainData) {
	select {
	case b.writes <- data:
	default:
		utils.Info.Printf("simBus: too many writes, dropping %s", data.Name)
	}
}

// Read does nothing: the simulated vehicle reports its signals on its own, as soon as it is subscribed to.
func (b *simBus) Read(name string) {}

func (b *simBus) Subscribe() {
	select {
	case b.subscribe <- struct{}{}:
	default: // already subscribing
	}
}

func (b *simBus) Close() {
	b.closeOnce.Do(func() { close(b.done) })
}

func (b *simBus) report(d DomainData) {
	select {
	case b.reports <- d:
	case <-b.done:
	default:
		utils.Info.Printf("simBus: dropping report %s", d.Name)
	}
}

// run is the simulated vehicle. It does nothing until it is subscribed to, then it reports.
func (b *simBus) run() {
	act := make([]ActuatorSimCtx, simMaxParallelActuations)
	subscribed := false
	simCtx := simulateDataCtx{RandomSim: true, Fmap: b.fMap, Rand: b.rand}
	dpIndex := 0
	tick := time.NewTimer(b.period)
	defer tick.Stop()
	for {
		select {
		case <-b.done:
			return
		case <-b.subscribe:
			subscribed = true
		case w := <-b.writes:
			if len(b.trip) > 0 {
				idx := getSimulatorContainer(act, w.Name)
				if idx == -1 {
					utils.Info.Printf("simBus: max parallel simulations reached")
					continue
				}
				act[idx].RemainingSteps = simActuationSteps
				act[idx].CurrVal = "0" // well....
				act[idx].EndVal = w.Value
				act[idx].Path = w.Name
			} else { // report the written value in steps, then continue with random data
				simCtx.RandomSim = false
				simCtx.Path = w.Name
				simCtx.SetVal = w.Value
				simCtx.Iteration = 0
			}
		case <-tick.C:
			if subscribed {
				if len(b.trip) > 0 {
					for _, d := range getSimulatedDataPoints(b.trip, dpIndex) {
						b.report(d)
					}
					dpIndex = incDpIndex(b.trip, dpIndex)
					for i := range act {
						if act[i].RemainingSteps > 0 {
							b.report(makeDataPoint(act[i].Path, calculateSimValue(&act[i])))
							if act[i].RemainingSteps == 0 {
								act[i].Path = ""
							}
						}
					}
				} else if d := simulateInput(&simCtx); len(d.Name) > 0 {
					b.report(d)
				}
			}
			tick.Reset(b.period)
		}
	}
}

func simPeriod(tripData bool) time.Duration {
	if tripData {
		return simTripPeriod
	}
	return simRandomPeriod
}

// ---------------------------------------------------------------------------------------------
// Simulation helpers
// ---------------------------------------------------------------------------------------------

// intner is the part of *rand.Rand that the random simulation uses. It lets a test script the
// "random" numbers. The default (nil) is the package level math/rand, which unlike a *rand.Rand
// is safe for concurrent use.
type intner interface {
	Intn(n int) int
}

type globalRand struct{}

func (globalRand) Intn(n int) int { return rand.Intn(n) }

func orGlobalRand(r intner) intner {
	if r == nil {
		return globalRand{}
	}
	return r
}

type simulateDataCtx struct {
	RandomSim bool        // true=random, false=stepwise change of signal written to
	Fmap      []FeederMap // used for random simulation
	Path      string      // signal written to
	SetVal    string      // value written
	Iteration int
	Rand      intner // source of random numbers, nil = math/rand
}

type ActuatorSimCtx struct {
	RemainingSteps int
	CurrVal        string
	EndVal         string
	Path           string
}

func getSimulatorContainer(aSimCtx []ActuatorSimCtx, path string) int {
	for i := 0; i < len(aSimCtx); i++ {
		if aSimCtx[i].Path == path {
			return i // restart actuation
		}
	}
	for i := 0; i < len(aSimCtx); i++ {
		if aSimCtx[i].RemainingSteps == 0 {
			return i
		}
	}
	return -1
}

func calculateSimValue(aSimCtx *ActuatorSimCtx) string {
	noOfSteps := aSimCtx.RemainingSteps
	aSimCtx.RemainingSteps--
	endValue, err := strconv.Atoi(aSimCtx.EndVal)
	if err != nil {
		endValue, err := strconv.ParseFloat(aSimCtx.EndVal, 64)
		if err != nil {
			aSimCtx.RemainingSteps = 0
			return aSimCtx.EndVal
		}
		currValue, err := strconv.ParseFloat(aSimCtx.CurrVal, 64)
		if err != nil {
			aSimCtx.RemainingSteps = 0
			return aSimCtx.EndVal
		}
		step := (endValue - currValue) / float64(noOfSteps)
		aSimCtx.CurrVal = strconv.FormatFloat(currValue+step, 'f', -1, 32)
		return aSimCtx.CurrVal
	}
	currValue, err := strconv.Atoi(aSimCtx.CurrVal)
	if err != nil {
		aSimCtx.RemainingSteps = 0
		return aSimCtx.EndVal
	}
	step := (endValue - currValue) / noOfSteps
	aSimCtx.CurrVal = strconv.Itoa(currValue + step)
	return aSimCtx.CurrVal
}

func makeDataPoint(path string, value string) DomainData {
	var dataPoint DomainData
	dataPoint.Name = path
	dataPoint.Value = value
	return dataPoint
}

func simulateInput(simCtx *simulateDataCtx) DomainData {
	var input DomainData
	if simCtx.RandomSim == true {
		return selectRandomInput(simCtx.Fmap, simCtx.Rand)
	}
	if simCtx.Iteration == 10 {
		simCtx.RandomSim = true
	}
	input.Name = simCtx.Path
	input.Value = calcInputValue(simCtx.Iteration, simCtx.SetVal)
	simCtx.Iteration++
	return input
}

func calcInputValue(iteration int, setValue string) string {
	if !utils.IsNumber(setValue) {
		return setValue
	}
	setVal, _ := strconv.Atoi(setValue)
	newVal := setVal - 10 + iteration
	return strconv.Itoa(newVal)
}

// selectRandomInput returns a random value for a random vehicle side signal of the map.
func selectRandomInput(fMap []FeederMap, r intner) DomainData {
	r = orGlobalRand(r)
	var domainData DomainData
	signalIndex := getRandomVssfMapIndex(fMap, r)
	if signalIndex < 0 || signalIndex >= len(fMap) {
		// No suitable signal - return empty DomainData; the consumer will skip it.
		return domainData
	}
	domainData.Name = fMap[signalIndex].Name
	if fMap[signalIndex].Datatype == 0 { // uint8, maybe allowed...
		domainData.Value = strconv.Itoa(r.Intn(10))
	} else if fMap[signalIndex].Datatype == 9 { // double, maybe lat/long
		domainData.Value = strconv.Itoa(r.Intn(90))
	} else if fMap[signalIndex].Datatype == 10 { // bool
		domainData.Value = strconv.Itoa(r.Intn(2))
	} else {
		domainData.Value = strconv.Itoa(r.Intn(1000))
	}
	return domainData
}

// getRandomVssfMapIndex picks an entry without a dot in the Name (i.e. a
// vehicle-side leaf). Returns -1 if fMap is empty or contains no qualifying
// entries. Pre-fix used `% (len(fMap)-1)` which skipped the last slot and
// divided by zero when len(fMap)==1.
func getRandomVssfMapIndex(fMap []FeederMap, r intner) int {
	if len(fMap) == 0 {
		return -1
	}
	signalIndex := orGlobalRand(r).Intn(len(fMap))
	// Walk at most len(fMap) entries so we don't loop forever if no entry
	// satisfies the predicate.
	for attempts := 0; attempts < len(fMap); attempts++ {
		if !strings.Contains(fMap[signalIndex].Name, ".") {
			return signalIndex
		}
		signalIndex = (signalIndex + 1) % len(fMap)
	}
	return -1
}

// readSimulatedData reads a trip data file. It returns nil if the file cannot be read.
func readSimulatedData(fname string) []DataItem {
	if !fileExists(fname) {
		utils.Error.Printf("readSimulatedData: The file %s does not exist.", fname)
		return nil
	}
	data, err := os.ReadFile(fname)
	if err != nil {
		utils.Error.Printf("readSimulatedData:Error reading %s: %s", fname, err)
		return nil
	}
	var trip []DataItem
	err = json.Unmarshal(data, &trip)
	if err != nil {
		utils.Error.Printf("readSimulatedData:Error unmarshal json=%s", err)
		return nil
	}
	return trip
}

// getSimulatedDataPoints returns one datapoint per trip data path. Skips paths
// whose per-path Dp slice is shorter than dpIndex+1 (rather than panicking,
// which the pre-fix code did the moment any per-path row was shorter than
// trip[0].Dp).
func getSimulatedDataPoints(trip []DataItem, dpIndex int) []DomainData {
	dataPoints := make([]DomainData, 0, len(trip))
	for i := 0; i < len(trip); i++ {
		if dpIndex < 0 || dpIndex >= len(trip[i].Dp) {
			continue
		}
		dataPoints = append(dataPoints, DomainData{
			Name:  trip[i].Path,
			Value: trip[i].Dp[dpIndex].Value,
		})
	}
	return dataPoints
}

func incDpIndex(trip []DataItem, index int) int {
	if len(trip) == 0 || len(trip[0].Dp) == 0 {
		return 0
	}
	index++
	if index >= len(trip[0].Dp) {
		return 0
	}
	return index
}
