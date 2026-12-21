/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
*
* ----------------------------------------------------------------------------
*
* Tests of vehIfMgr_sim: the simulation helpers (driven by a scripted random source), the
* simulated vehicle, and the interface manager that connects it to the channels of the feeder.
**/
package main

import (
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// scriptedRand returns the given numbers in turn, each reduced modulo n like rand.Intn
// would bound it, and records the bounds it was asked for.
type scriptedRand struct {
	values []int
	bounds []int
}

func (s *scriptedRand) Intn(n int) int {
	s.bounds = append(s.bounds, n)
	if len(s.values) == 0 {
		return 0
	}
	v := s.values[0]
	s.values = s.values[1:]
	return v % n
}

// fmap entries: names without a dot are vehicle side leaves, the only ones that are picked.
func testFMap() []FeederMap {
	return []FeederMap{
		{Name: "Vehicle.Speed", Datatype: 9}, // VSS side name (has a dot), never picked
		{Name: "CanSpeed", Datatype: 9},      // double
		{Name: "CanDoor", Datatype: 10},      // bool
		{Name: "CanGear", Datatype: 0},       // uint8
		{Name: "CanOther", Datatype: 5},      // anything else
	}
}

func TestGetRandomVssfMapIndex_EmptyMap(t *testing.T) {
	if got := getRandomVssfMapIndex(nil, &scriptedRand{}); got != -1 {
		t.Errorf("got %d; want -1", got)
	}
	if got := getRandomVssfMapIndex([]FeederMap{}, &scriptedRand{}); got != -1 {
		t.Errorf("got %d; want -1", got)
	}
}

func TestGetRandomVssfMapIndex_SkipsNamesWithDot(t *testing.T) {
	fm := testFMap()
	// Starting at the dotted entry (index 0) the search must move on to index 1.
	if got := getRandomVssfMapIndex(fm, &scriptedRand{values: []int{0}}); got != 1 {
		t.Errorf("start 0: got %d; want 1", got)
	}
	// Starting at a leaf entry that entry is used.
	if got := getRandomVssfMapIndex(fm, &scriptedRand{values: []int{3}}); got != 3 {
		t.Errorf("start 3: got %d; want 3", got)
	}
}

// The search wraps around the end of the map. Before the last entry was included in the
// range this skipped it, and with one entry it divided by zero.
func TestGetRandomVssfMapIndex_WrapsAroundAndCoversLastEntry(t *testing.T) {
	fm := []FeederMap{{Name: "A.b"}, {Name: "C.d"}, {Name: "Leaf"}}
	sr := &scriptedRand{values: []int{2}}
	if got := getRandomVssfMapIndex(fm, sr); got != 2 {
		t.Errorf("last entry: got %d; want 2", got)
	}
	if len(sr.bounds) != 1 || sr.bounds[0] != 3 {
		t.Errorf("random bound = %v; want [3] (the whole map, including the last entry)", sr.bounds)
	}
	fm2 := []FeederMap{{Name: "Leaf"}, {Name: "A.b"}, {Name: "C.d"}}
	if got := getRandomVssfMapIndex(fm2, &scriptedRand{values: []int{1}}); got != 0 {
		t.Errorf("wrap-around: got %d; want 0", got)
	}
}

func TestGetRandomVssfMapIndex_SingleEntry(t *testing.T) {
	if got := getRandomVssfMapIndex([]FeederMap{{Name: "Leaf"}}, &scriptedRand{}); got != 0 {
		t.Errorf("got %d; want 0", got)
	}
	if got := getRandomVssfMapIndex([]FeederMap{{Name: "A.b"}}, &scriptedRand{}); got != -1 {
		t.Errorf("single dotted entry: got %d; want -1", got)
	}
}

func TestGetRandomVssfMapIndex_NoQualifyingEntryTerminates(t *testing.T) {
	fm := []FeederMap{{Name: "A.b"}, {Name: "C.d"}, {Name: "E.f"}}
	done := make(chan int, 1)
	go func() { done <- getRandomVssfMapIndex(fm, &scriptedRand{values: []int{1}}) }()
	select {
	case got := <-done:
		if got != -1 {
			t.Errorf("got %d; want -1", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("getRandomVssfMapIndex did not terminate")
	}
}

func TestSelectRandomInput_ValueRangeFollowsDatatype(t *testing.T) {
	fm := testFMap()
	cases := []struct {
		name      string
		index     int // the first scripted number selects the signal, the second the value
		wantName  string
		wantBound int
	}{
		{"double", 1, "CanSpeed", 90},
		{"bool", 2, "CanDoor", 2},
		{"uint8", 3, "CanGear", 10},
		{"other", 4, "CanOther", 1000},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sr := &scriptedRand{values: []int{c.index, 7}}
			got := selectRandomInput(fm, sr)
			if got.Name != c.wantName {
				t.Errorf("name = %q; want %q", got.Name, c.wantName)
			}
			if len(sr.bounds) != 2 || sr.bounds[1] != c.wantBound {
				t.Errorf("random bounds = %v; want the value drawn below %d", sr.bounds, c.wantBound)
			}
			want := map[int]string{90: "7", 2: "1", 10: "7", 1000: "7"}[c.wantBound]
			if got.Value != want {
				t.Errorf("value = %q; want %q", got.Value, want)
			}
		})
	}
}

func TestSelectRandomInput_NoSuitableSignalGivesEmptyData(t *testing.T) {
	if got := selectRandomInput(nil, &scriptedRand{}); got != (DomainData{}) {
		t.Errorf("empty map: got %+v; want empty", got)
	}
	if got := selectRandomInput([]FeederMap{{Name: "A.b"}}, &scriptedRand{}); got != (DomainData{}) {
		t.Errorf("only dotted names: got %+v; want empty", got)
	}
}

// With a seeded *rand.Rand the whole sequence is reproducible.
func TestSelectRandomInput_SeededRandIsDeterministic(t *testing.T) {
	fm := testFMap()
	run := func() []DomainData {
		r := rand.New(rand.NewSource(42))
		var out []DomainData
		for i := 0; i < 20; i++ {
			out = append(out, selectRandomInput(fm, r))
		}
		return out
	}
	a, b := run(), run()
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("run differs at %d: %+v vs %+v", i, a[i], b[i])
		}
		if a[i].Name == "" || a[i].Name == "Vehicle.Speed" {
			t.Errorf("entry %d picked %q", i, a[i].Name)
		}
	}
}

// nil means the package level math/rand: it must work and stay inside the ranges.
func TestSelectRandomInput_NilUsesGlobalRand(t *testing.T) {
	fm := testFMap()
	for i := 0; i < 200; i++ {
		got := selectRandomInput(fm, nil)
		if got.Name == "" || got.Name == "Vehicle.Speed" || got.Value == "" {
			t.Fatalf("iteration %d: got %+v", i, got)
		}
	}
}

func TestSimulateInput_RandomModeUsesTheContextsRand(t *testing.T) {
	sr := &scriptedRand{values: []int{2, 1}}
	ctx := &simulateDataCtx{RandomSim: true, Fmap: testFMap(), Rand: sr}
	got := simulateInput(ctx)
	if got.Name != "CanDoor" || got.Value != "1" {
		t.Errorf("got %+v; want CanDoor=1", got)
	}
}

// Stepwise mode counts up from setVal-10 and switches to random after 10 steps.
func TestSimulateInput_StepwiseThenRandom(t *testing.T) {
	sr := &scriptedRand{values: []int{1, 5}}
	ctx := &simulateDataCtx{Fmap: testFMap(), Path: "CanSpeed", SetVal: "50", Rand: sr}
	for i := 0; i < 10; i++ {
		got := simulateInput(ctx)
		want := []string{"40", "41", "42", "43", "44", "45", "46", "47", "48", "49"}[i]
		if got.Name != "CanSpeed" || got.Value != want {
			t.Fatalf("step %d: got %+v; want CanSpeed=%s", i, got, want)
		}
		if ctx.RandomSim {
			t.Fatalf("switched to random mode too early, after step %d", i)
		}
	}
	if len(sr.bounds) != 0 {
		t.Fatalf("random source used during stepwise mode: %v", sr.bounds)
	}
	// The 11th call: the iteration counter is 10, so the mode flips, and this call is stepwise.
	got := simulateInput(ctx)
	if got.Name != "CanSpeed" || got.Value != "50" || !ctx.RandomSim {
		t.Fatalf("11th call: got %+v randomSim=%v; want CanSpeed=50 and randomSim=true", got, ctx.RandomSim)
	}
	got = simulateInput(ctx)
	if got.Name != "CanSpeed" || got.Value != "5" {
		t.Errorf("12th call (random): got %+v; want CanSpeed=5", got)
	}
}

func TestSimulateInput_NonNumericSetValueIsPassedThrough(t *testing.T) {
	ctx := &simulateDataCtx{Path: "CanMode", SetVal: "eco"}
	for i := 0; i < 3; i++ {
		if got := simulateInput(ctx); got.Name != "CanMode" || got.Value != "eco" {
			t.Fatalf("step %d: got %+v; want CanMode=eco", i, got)
		}
	}
}

// ---------------------------------------------------------------------------
// The simulated vehicle and the interface manager
// ---------------------------------------------------------------------------

// fast makes the simulation run in milliseconds. It restores the periods when the test ends.
func fastSim(t *testing.T) {
	t.Helper()
	a, b := simTripPeriod, simRandomPeriod
	simTripPeriod, simRandomPeriod = 5*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { simTripPeriod, simRandomPeriod = a, b })
}

func testTrip() []DataItem {
	return []DataItem{
		{Path: "VehSpd", Dp: []DpItem{{Value: "10"}, {Value: "20"}, {Value: "30"}}},
		{Path: "GpsLong", Dp: []DpItem{{Value: "1.5"}, {Value: "2.5"}, {Value: "3.5"}}},
	}
}

// The simulated vehicle is silent until it is subscribed to: the vehicle side decides, but only after the feeder has asked.
func TestSimBus_ReportsNothingBeforeSubscribe(t *testing.T) {
	fastSim(t)
	b := newSimBus(testFMap(), testTrip(), &scriptedRand{})
	defer b.Close()
	got := make(chan DomainData, 1)
	go func() {
		d, ok := b.Receive()
		if ok {
			got <- d
		}
	}()
	if d, ok := recvWithin(t, got, 100*time.Millisecond); ok {
		t.Fatalf("report before subscribe: %+v", d)
	}
	b.Subscribe()
	if _, ok := recvWithin(t, got, time.Second); !ok {
		t.Fatal("nothing reported after subscribe")
	}
}

func TestSimBus_TripDataReportsAllSignalsEachSampleAndLoops(t *testing.T) {
	fastSim(t)
	b := newSimBus(nil, testTrip(), nil)
	defer b.Close()
	b.Subscribe()
	var got []DomainData
	for len(got) < 8 {
		d, ok := b.Receive()
		if !ok {
			t.Fatal("bus closed")
		}
		got = append(got, d)
	}
	want := []DomainData{
		{Name: "VehSpd", Value: "10"}, {Name: "GpsLong", Value: "1.5"},
		{Name: "VehSpd", Value: "20"}, {Name: "GpsLong", Value: "2.5"},
		{Name: "VehSpd", Value: "30"}, {Name: "GpsLong", Value: "3.5"},
		{Name: "VehSpd", Value: "10"}, {Name: "GpsLong", Value: "1.5"}, // wrapped
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("report %d = %+v; want %+v", i, got[i], want[i])
		}
	}
}

// A write is performed in steps over time, and the vehicle reports the signal for each step.
func TestSimBus_TripDataWriteGivesAStepwiseActuation(t *testing.T) {
	fastSim(t)
	b := newSimBus(nil, []DataItem{{Path: "Other", Dp: []DpItem{{Value: "0"}}}}, nil)
	defer b.Close()
	b.Subscribe()
	b.Write(DomainData{Name: "CmdSpd", Value: "100"})
	var steps []string
	deadline := time.After(2 * time.Second)
	for len(steps) < simActuationSteps {
		select {
		case <-deadline:
			t.Fatalf("only %d steps: %v", len(steps), steps)
		default:
		}
		d, ok := b.Receive()
		if !ok {
			t.Fatal("closed")
		}
		if d.Name == "CmdSpd" {
			steps = append(steps, d.Value)
		}
	}
	if steps[0] != "10" || steps[len(steps)-1] != "100" {
		t.Errorf("actuation steps = %v; want from 10 up to 100", steps)
	}
}

func TestSimBus_RandomModeReportsMapSignalsAndStepsAWrittenValue(t *testing.T) {
	fastSim(t)
	b := newSimBus(testFMap(), nil, &scriptedRand{values: []int{2, 1, 2, 1, 2, 1, 2, 1}})
	defer b.Close()
	b.Subscribe()
	d, _ := b.Receive()
	if d.Name != "CanDoor" {
		t.Fatalf("random report = %+v; want a vehicle side signal of the map (CanDoor)", d)
	}
	b.Write(DomainData{Name: "CanSpeed", Value: "50"})
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("the written value was never reported")
		default:
		}
		d, _ = b.Receive()
		if d.Name == "CanSpeed" {
			if d.Value != "40" {
				t.Errorf("first step = %q; want 40 (the value counts up from set value - 10)", d.Value)
			}
			return
		}
	}
}

func TestSimBus_CloseEndsReadAndIsIdempotent(t *testing.T) {
	fastSim(t)
	b := newSimBus(nil, testTrip(), nil)
	b.Close()
	b.Close()
	if _, ok := b.Receive(); ok {
		t.Error("Read on a closed bus returned ok")
	}
}

func TestReadSimulatedData(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.json")
	os.WriteFile(good, []byte(`[{"path":"A","dp":[{"ts":"0","value":"1"}]}]`), 0644)
	if got := readSimulatedData(good); len(got) != 1 || got[0].Path != "A" || got[0].Dp[0].Value != "1" {
		t.Errorf("got %+v", got)
	}
	bad := filepath.Join(dir, "bad.json")
	os.WriteFile(bad, []byte(`not json`), 0644)
	if got := readSimulatedData(bad); got != nil {
		t.Errorf("bad file: got %+v; want nil", got)
	}
	if got := readSimulatedData(filepath.Join(dir, "missing.json")); got != nil {
		t.Errorf("missing file: got %+v; want nil", got)
	}
}

func TestGetSimulatedDataPoints_ShortRowsAreSkippedNotPanicked(t *testing.T) {
	trip := []DataItem{{Path: "A", Dp: []DpItem{{Value: "1"}, {Value: "2"}}}, {Path: "B", Dp: []DpItem{{Value: "9"}}}}
	if got := getSimulatedDataPoints(trip, 1); len(got) != 1 || got[0].Name != "A" || got[0].Value != "2" {
		t.Errorf("got %+v", got)
	}
	if got := getSimulatedDataPoints(trip, -1); len(got) != 0 {
		t.Errorf("negative index: got %+v", got)
	}
}

// TestMakeDataPoint constructs a DomainData from a path/value pair.
func TestMakeDataPoint(t *testing.T) {
	got := makeDataPoint("Vehicle.Speed", "55")
	if got.Name != "Vehicle.Speed" {
		t.Fatalf("Name = %q; want Vehicle.Speed", got.Name)
	}
	if got.Value != "55" {
		t.Fatalf("Value = %q; want 55", got.Value)
	}
}

// TestCalcInputValue cycles through values supplied by the simulator.
func TestCalcInputValue(t *testing.T) {
	// The function takes iteration + value-string; the exact algorithm
	// is opaque, but it must be deterministic for a given (i, v).
	a := calcInputValue(0, "10")
	b := calcInputValue(0, "10")
	if a != b {
		t.Fatalf("calcInputValue not deterministic: %q != %q", a, b)
	}
}

// TestIncDpIndex wraps the DP-index counter.
func TestIncDpIndex(t *testing.T) {
	// Should monotonically increase or wrap; exact semantics
	// implementation-defined. We just assert it's deterministic and
	// returns a sensible (non-negative) value.
	trip := []DataItem{{Path: "A", Dp: []DpItem{{Value: "1"}, {Value: "2"}, {Value: "3"}}}}
	if got := incDpIndex(trip, 0); got != 1 {
		t.Fatalf("incDpIndex(0) = %d; want 1", got)
	}
	if got := incDpIndex(trip, 2); got != 0 { // wraps at the end of the data
		t.Fatalf("incDpIndex(2) = %d; want 0", got)
	}
	if got := incDpIndex(nil, 5); got != 0 { // no data
		t.Fatalf("incDpIndex(nil, 5) = %d; want 0", got)
	}
}

// Random data needs the vehicle side signals of the map, which the feeder does not read with -n.
func TestLoadSimulation(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "trip.json")
	os.WriteFile(good, []byte(`[{"path":"A","dp":[{"ts":"0","value":"1"}]}]`), 0644)
	empty := filepath.Join(dir, "empty.json")
	os.WriteFile(empty, []byte(`[]`), 0644)

	if trip, err := loadSimulation(nil, good); err != nil || len(trip) != 1 {
		t.Errorf("trip data without a map (-n): %v, %v", trip, err)
	}
	if trip, err := loadSimulation(testFMap(), ""); err != nil || trip != nil {
		t.Errorf("random data with a map: %v, %v", trip, err)
	}
	if _, err := loadSimulation(nil, ""); err == nil {
		t.Error("nothing to simulate (no file, no map) must be an error")
	}
	if _, err := loadSimulation([]FeederMap{{Name: "Vehicle.Speed"}}, ""); err == nil {
		t.Error("a map with only VSS side names has nothing to generate random data for")
	}
	if _, err := loadSimulation(testFMap(), filepath.Join(dir, "missing.json")); err == nil {
		t.Error("a missing trip data file must be an error")
	}
	if _, err := loadSimulation(testFMap(), empty); err == nil {
		t.Error("an empty trip data file must be an error")
	}
}
