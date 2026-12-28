/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
*
* ----------------------------------------------------------------------------
*
* Tests of the reader of the conversion file (cvtreader.go), for the formats 1 and 2 of the Domain
* Conversion Tool. The files in testdata/ were made by DCT (tools/DomainConversionTool, option
* --cvtformat), not by hand:
*
*   dct-small-format1.cvt, dct-small-format2.cvt   the same three signal pairs, in both formats, with
*                                                  capture periods that are given in the YAML file
*   dct-vss61-can61-format[12].cvt                 the complete VSS 6.1 / CAN 6.1 mapping, 2778 records
**/
package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// numericallyEqual tells if two values are the same, also if one is written as 0 and the other as 0.0. It is here, and
// not with the tests of an alternative, because these tests are run with every alternative.
func numericallyEqual(a, b string) bool {
	if a == b {
		return true
	}
	x, e1 := strconv.ParseFloat(a, 64)
	y, e2 := strconv.ParseFloat(b, 64)
	return e1 == nil && e2 == nil && x == y
}

func mustRead(t *testing.T, name string) []FeederMap {
	t.Helper()
	m := readFeederMap(filepath.Join("testdata", name))
	if m == nil {
		t.Fatalf("%s could not be read", name)
	}
	return m
}

// The signals of dct-small-*.cvt, with what DCT was given in the YAML files:
//
//	VehSpd     normal-capture 100 ms,  fast-capture 20 ms    <-> Vehicle.Speed, float, linear conversion
//	DoorLock   normal-capture 2 s,     fast-capture 0        <-> Vehicle.IsLocked, boolean
//	DriveMode  normal-capture 20 s,    fast-capture 500 ms   <-> Vehicle.Mode, enumeration
func TestParseCvt_Format2_CapturePeriodsOfTheVehicleSignalsAndTheirPartners(t *testing.T) {
	m := mustRead(t, "dct-small-format2.cvt")
	if len(m) != 6 {
		t.Fatalf("%d entries, want 6", len(m))
	}
	for _, want := range []struct {
		vehicle, vss string
		normalMs     int
		fastMs       int
	}{
		{"VehSpd", "Vehicle.Speed", 100, 20},
		{"DoorLock", "Vehicle.IsLocked", 2000, 0},
		{"DriveMode", "Vehicle.Mode", 20000, 500},
	} {
		idx := indexOf(m, want.vehicle)
		if idx < 0 {
			t.Fatalf("%s is not in the map", want.vehicle)
		}
		if got := m[idx].CapturePeriod; got != want.normalMs {
			t.Errorf("%s normal capture period = %d ms; want %d", want.vehicle, got, want.normalMs)
		}
		if got := FastCapturePeriod(m, idx); got != want.fastMs {
			t.Errorf("%s fast capture period = %d ms; want %d", want.vehicle, got, want.fastMs)
		}
		if p := m[m[idx].MapIndex].Name; p != want.vss {
			t.Errorf("%s is paired with %q; want %q", want.vehicle, p, want.vss)
		}
		if back := m[m[m[idx].MapIndex].MapIndex].Name; back != want.vehicle {
			t.Errorf("the pair of %s does not point back: %q", want.vehicle, back)
		}
	}
}

func indexOf(m []FeederMap, name string) int {
	for i := range m {
		if m[i].Name == name {
			return i
		}
	}
	return -1
}

// Format 1 and format 2 give the same map. Format 1 has no capture period.
func TestParseCvt_Format1AndFormat2GiveTheSameMapExceptTheCapturePeriod(t *testing.T) {
	for _, pair := range [][2]string{
		{"dct-small-format1.cvt", "dct-small-format2.cvt"},
		{"dct-vss61-can61-format1.cvt", "dct-vss61-can61-format2.cvt"},
	} {
		a, b := mustRead(t, pair[0]), mustRead(t, pair[1])
		if len(a) != len(b) || len(a) == 0 {
			t.Fatalf("%s has %d entries, %s has %d", pair[0], len(a), pair[1], len(b))
		}
		sawCapture := false
		for i := range a {
			x, y := a[i], b[i]
			if a[i].CapturePeriod != 0 {
				t.Errorf("%s: %s has a capture period %d in format 1", pair[0], a[i].Name, a[i].CapturePeriod)
			}
			sawCapture = sawCapture || y.CapturePeriod != 0
			x.CapturePeriod, y.CapturePeriod = 0, 0
			if x != y {
				t.Fatalf("entry %d differs: format 1 %+v, format 2 %+v", i, a[i], b[i])
			}
		}
		if !sawCapture {
			t.Errorf("%s has no capture period at all", pair[1])
		}
	}
}

// DCT's defaults: 50 ms normal for a vehicle signal, and 10 ms fast, held by its VSS partner.
func TestParseCvt_Format2_DefaultCapturePeriodsOfTheCompleteMapping(t *testing.T) {
	m := mustRead(t, "dct-vss61-can61-format2.cvt")
	if len(m) != 2778 {
		t.Fatalf("%d entries, want 2778", len(m))
	}
	idx := indexOf(m, "ADAS_ABS_IsEnabled")
	if idx < 0 {
		t.Fatal("ADAS_ABS_IsEnabled is not in the map")
	}
	if m[idx].CapturePeriod != 50 || FastCapturePeriod(m, idx) != 10 {
		t.Errorf("normal = %d, fast = %d; want the DCT defaults 50 and 10", m[idx].CapturePeriod, FastCapturePeriod(m, idx))
	}
	if p := m[m[idx].MapIndex].Name; p != "Vehicle.ADAS.ABS.IsEnabled" {
		t.Errorf("paired with %q", p)
	}
}

// The reading must give a map that is sorted by name, as the conversion does a binary search, and the
// MapIndex of every entry must be the index of the other signal of its pair in that map.
func TestParseCvt_MapIsSortedAndPairsPointAtEachOther(t *testing.T) {
	for _, f := range []string{"dct-small-format1.cvt", "dct-small-format2.cvt", "dct-vss61-can61-format1.cvt", "dct-vss61-can61-format2.cvt"} {
		m := mustRead(t, f)
		for i := range m {
			if i > 0 && m[i-1].Name > m[i].Name {
				t.Fatalf("%s: not sorted at %d: %q > %q", f, i, m[i-1].Name, m[i].Name)
			}
			p := int(m[i].MapIndex)
			if p >= len(m) || int(m[p].MapIndex) != i || m[p].Name == m[i].Name {
				t.Fatalf("%s: entry %d (%s) is paired with %d, which does not point back", f, i, m[i].Name, p)
			}
		}
	}
}

// A file that was not sorted when it was made, e.g. made by hand, must still give a usable map.
func TestParseCvt_UnsortedFileIsSortedAndMapIndexFollows(t *testing.T) {
	b := cvtFormat1Bytes([]rec{{"Zeta", 1, 0, 8, 0}, {"Alpha", 0, 0, 8, 0}})
	m, format, err := parseCvt(b)
	if err != nil || format != 1 {
		t.Fatalf("err=%v format=%d", err, format)
	}
	if m[0].Name != "Alpha" || m[1].Name != "Zeta" {
		t.Fatalf("order: %v", m)
	}
	if m[0].MapIndex != 1 || m[1].MapIndex != 0 {
		t.Errorf("MapIndex after sorting: %d, %d; want 1, 0", m[0].MapIndex, m[1].MapIndex)
	}
}

// The conversion with the files of DCT: a value goes through in both formats in the same way.
func TestParseCvt_ConversionWithTheSmallFilesIsTheSameInBothFormats(t *testing.T) {
	scalingDataList = readscalingDataList(filepath.Join("testdata", "dct-small-scaling.json"))
	if len(scalingDataList) != 3 {
		t.Fatalf("scaling list: %v", scalingDataList)
	}
	for _, f := range []string{"dct-small-format1.cvt", "dct-small-format2.cvt"} {
		m := mustRead(t, f)
		if got := convertDomainData(true, DomainData{Name: "Vehicle.Speed", Value: "100"}, m); got.Name != "VehSpd" || !numericallyEqual(got.Value, "62.13712") {
			t.Errorf("%s: VSS to vehicle speed: %+v", f, got)
		}
		if got := convertDomainData(true, DomainData{Name: "Vehicle.IsLocked", Value: "true"}, m); got.Name != "DoorLock" || got.Value != "1" {
			t.Errorf("%s: VSS to vehicle lock: %+v", f, got)
		}
		if got := convertDomainData(false, DomainData{Name: "DriveMode", Value: "SPORT"}, m); got.Name != "Vehicle.Mode" || got.Value != "SPORT" {
			t.Errorf("%s: vehicle to VSS mode: %+v", f, got)
		}
	}
}

// The shipped example file is format 1, and is still read.
func TestParseCvt_ShippedExampleFileIsFormat1AndStillWorks(t *testing.T) {
	data, err := os.ReadFile("VssVehicle.cvt")
	if err != nil {
		t.Fatal(err)
	}
	m, format, err := parseCvt(data)
	if err != nil || format != 1 || len(m) != 10 {
		t.Fatalf("format=%d entries=%d err=%v", format, len(m), err)
	}
}

// --- the cases that must be refused, built by hand ---

type rec struct {
	name    string
	mapIdx  uint16
	typ     uint8
	dt      uint8
	capture uint16
}

func cvtFormat1Bytes(recs []rec) []byte {
	var b []byte
	for _, r := range recs {
		b = binary.LittleEndian.AppendUint16(b, r.mapIdx)
		b = append(b, byte(len(r.name)))
		b = append(b, r.name...)
		b = append(b, r.typ, r.dt)
		b = binary.LittleEndian.AppendUint16(b, 0)
	}
	return b
}

func cvtFormat2Bytes(version byte, count uint16, recs []rec) []byte {
	b := []byte{0xFF, 0xFF, 0x00, 'C', 'V', 'T', version}
	b = binary.LittleEndian.AppendUint16(b, count)
	for _, r := range recs {
		b = binary.LittleEndian.AppendUint16(b, r.mapIdx)
		b = append(b, byte(len(r.name)))
		b = append(b, r.name...)
		b = append(b, r.typ, r.dt)
		b = binary.LittleEndian.AppendUint16(b, 0)
		b = binary.LittleEndian.AppendUint16(b, r.capture)
	}
	return b
}

func TestParseCvt_RejectsWhatIsNotAValidFile(t *testing.T) {
	pair := []rec{{"A", 1, 0, 8, 100}, {"B", 0, 0, 8, 10}}
	cases := map[string][]byte{
		"empty file":                     {},
		"a later version":                cvtFormat2Bytes(3, 2, pair),
		"version 0":                      cvtFormat2Bytes(0, 2, pair),
		"header only, no records":        cvtFormat2Bytes(2, 0, nil),
		"truncated header":               {0xFF, 0xFF, 0x00, 'C', 'V'},
		"header has other magic":         append([]byte{0xFF, 0xFF, 0x00, 'X', 'Y', 'Z', 2, 2, 0}, cvtFormat2Bytes(2, 2, pair)[9:]...),
		"count is too high":              cvtFormat2Bytes(2, 3, pair),
		"count is too low":               cvtFormat2Bytes(2, 1, pair),
		"truncated record":               cvtFormat2Bytes(2, 2, pair)[:len(cvtFormat2Bytes(2, 2, pair))-3],
		"truncated name":                 cvtFormat1Bytes(pair)[:5],
		"two bytes only":                 {1, 0},
		"mapIndex outside the file":      cvtFormat2Bytes(2, 2, []rec{{"A", 5, 0, 8, 1}, {"B", 0, 0, 8, 1}}),
		"empty name":                     cvtFormat1Bytes([]rec{{"", 0, 0, 8, 0}}),
		"reserved capture period 15000":  cvtFormat2Bytes(2, 2, []rec{{"A", 1, 0, 8, 15000}, {"B", 0, 0, 8, 0}}),
		"format 1 with a mapIndex above": cvtFormat1Bytes([]rec{{"A", 9, 0, 8, 0}}),
	}
	for name, data := range cases {
		if m, _, err := parseCvt(data); err == nil {
			t.Errorf("%s: accepted, gave %d entries", name, len(m))
		}
	}
}

func TestParseCvt_CapturePeriodValues(t *testing.T) {
	for raw, want := range map[uint16]int{0: 0, 1: 1, 14999: 14999, 15001: 1000, 15020: 20000, 65535: 50535 * 1000} {
		b := cvtFormat2Bytes(2, 2, []rec{{"A", 1, 0, 8, raw}, {"B", 0, 0, 8, 0}})
		m, _, err := parseCvt(b)
		if err != nil {
			t.Fatalf("raw %d: %v", raw, err)
		}
		if got := m[indexOf(m, "A")].CapturePeriod; got != want {
			t.Errorf("raw %d = %d ms; want %d", raw, got, want)
		}
	}
}

// readFeederMap gives nil, and not an empty map that the feeder would run with, for a file that is not valid.
func TestReadFeederMap_InvalidFileGivesNil(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if m := readFeederMap(filepath.Join(dir, "missing.cvt")); m != nil {
		t.Errorf("missing file: %v", m)
	}
	if m := readFeederMap(write("v3.cvt", cvtFormat2Bytes(3, 0, nil))); m != nil {
		t.Errorf("version 3: %v", m)
	}
	if m := readFeederMap(write("garbage.cvt", []byte(strings.Repeat("x", 40)))); m != nil {
		t.Errorf("garbage: %v", m)
	}
}

func TestFastCapturePeriod_OutOfRangeIsNone(t *testing.T) {
	m := mustRead(t, "dct-small-format2.cvt")
	for _, i := range []int{-1, len(m), len(m) + 5} {
		if got := FastCapturePeriod(m, i); got != CaptureNone {
			t.Errorf("FastCapturePeriod(%d) = %d", i, got)
		}
	}
	m[0].MapIndex = 9999 // a corrupt map
	if got := FastCapturePeriod(m, 0); got != CaptureNone {
		t.Errorf("corrupt MapIndex: %d", got)
	}
}

// Whatever bytes it is given, the parser must give an error or a map, and not panic or loop.
func TestParseCvt_RandomBytesNeverPanic(t *testing.T) {
	good := cvtFormat2Bytes(2, 2, []rec{{"Alpha", 1, 0, 8, 100}, {"Beta", 0, 0, 8, 10}})
	for cut := 0; cut <= len(good); cut++ {
		parseCvt(good[:cut])
	}
	for i := 0; i < len(good); i++ {
		for _, v := range []byte{0x00, 0x01, 0x7F, 0xFF} {
			mut := append([]byte(nil), good...)
			mut[i] = v
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("panic with byte %d set to %#x: %v", i, v, r)
					}
				}()
				parseCvt(mut)
			}()
		}
	}
}
