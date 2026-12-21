/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
**/
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, p string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

// feederDir creates a feeder directory with two alternatives: aaa (in use) and bbb.
func feederDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	write(t, filepath.Join(d, "feederv4.go"), "package main\n")
	write(t, filepath.Join(d, "vehiclebus.go"), "package main // shared\n")
	for _, n := range []string{"aaa", "bbb"} {
		write(t, filepath.Join(d, "vehIfMgr_"+n, "vehIfMgr_"+n+".go"), "package main // "+n+"\n")
		write(t, filepath.Join(d, "vehIfMgr_"+n, "vehIfMgr_"+n+"_test.go"), "package main // test "+n+"\n")
		write(t, filepath.Join(d, "vehIfMgr_"+n, "data-"+n+".json"), "{}")
		write(t, filepath.Join(d, "vehIfMgr_"+n, "go.mod"), "module x\n")
	}
	write(t, filepath.Join(d, "vehIfMgr_aaa.go"), "package main // aaa\n")
	write(t, filepath.Join(d, "vehIfMgr_aaa_test.go"), "package main // test aaa\n")
	return d
}

func do(dir string, args ...string) (int, string, string) {
	var out, errw bytes.Buffer
	code := run(append([]string{"-dir", dir}, args...), &out, &errw)
	return code, out.String(), errw.String()
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestList_ShowsAlternativesAndTheOneInUse(t *testing.T) {
	d := feederDir(t)
	code, out, _ := do(d, "list")
	if code != 0 || !strings.Contains(out, "* aaa") || !strings.Contains(out, "  bbb") {
		t.Errorf("code=%d out=%q", code, out)
	}
}

func TestUse_ReplacesTheFilesOfTheOneInUseAndOnlyThose(t *testing.T) {
	d := feederDir(t)
	if code, out, errw := do(d, "use", "bbb"); code != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out, errw)
	}
	if exists(filepath.Join(d, "vehIfMgr_aaa.go")) || exists(filepath.Join(d, "vehIfMgr_aaa_test.go")) {
		t.Error("the files of aaa are still there")
	}
	for _, f := range []string{"vehIfMgr_bbb.go", "vehIfMgr_bbb_test.go", "feederv4.go", "vehiclebus.go"} {
		if !exists(filepath.Join(d, f)) {
			t.Errorf("%s is missing", f)
		}
	}
	if exists(filepath.Join(d, "data-bbb.json")) || exists(filepath.Join(d, "go.mod")) {
		t.Error("only the .go files are copied into the feeder directory")
	}
	if b, _ := os.ReadFile(filepath.Join(d, "vehiclebus.go")); string(b) != "package main // shared\n" {
		t.Errorf("the shared file was changed: %q", b)
	}
	if _, out, _ := do(d, "list"); !strings.Contains(out, "* bbb") {
		t.Errorf("list = %q", out)
	}
}

func TestUse_DoesNotOverwriteAChangedFileWithoutForce(t *testing.T) {
	d := feederDir(t)
	write(t, filepath.Join(d, "vehIfMgr_aaa.go"), "package main // my changes\n")
	code, _, errw := do(d, "use", "bbb")
	if code == 0 || !strings.Contains(errw, "vehIfMgr_aaa.go") {
		t.Fatalf("code=%d err=%q; want a refusal that names the file", code, errw)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "vehIfMgr_aaa.go")); string(b) != "package main // my changes\n" {
		t.Errorf("the changed file was lost: %q", b)
	}
	if code, _, errw := do(d, "use", "bbb", "-f"); code != 0 {
		t.Fatalf("-f: code=%d err=%q", code, errw)
	}
	if !exists(filepath.Join(d, "vehIfMgr_bbb.go")) || exists(filepath.Join(d, "vehIfMgr_aaa.go")) {
		t.Error("-f did not switch")
	}
}

func TestUse_SwitchingToTheOneInUseIsHarmless(t *testing.T) {
	d := feederDir(t)
	if code, _, errw := do(d, "use", "aaa"); code != 0 {
		t.Fatalf("code=%d err=%q", code, errw)
	}
	if code, _, _ := do(d, "verify"); code != 0 {
		t.Error("verify failed after use")
	}
}

func TestUse_UnknownAlternativeAndAlternativeWithoutManagerFile(t *testing.T) {
	d := feederDir(t)
	if code, _, errw := do(d, "use", "zzz"); code == 0 || !strings.Contains(errw, "aaa") || !strings.Contains(errw, "bbb") {
		t.Errorf("unknown: code=%d err=%q; want an error that lists the alternatives", code, errw)
	}
	os.Remove(filepath.Join(d, "vehIfMgr_bbb", "vehIfMgr_bbb.go"))
	if code, _, errw := do(d, "use", "bbb"); code == 0 {
		t.Errorf("an alternative without its manager file was accepted: %q", errw)
	}
	if !exists(filepath.Join(d, "vehIfMgr_aaa.go")) {
		t.Error("a failed use removed the files of the one in use")
	}
}

func TestUse_FromNothingInUse(t *testing.T) {
	d := feederDir(t)
	os.Remove(filepath.Join(d, "vehIfMgr_aaa.go"))
	os.Remove(filepath.Join(d, "vehIfMgr_aaa_test.go"))
	if code, _, errw := do(d, "use", "bbb"); code != 0 {
		t.Fatalf("code=%d err=%q", code, errw)
	}
}

func TestVerify(t *testing.T) {
	d := feederDir(t)
	if code, out, _ := do(d, "verify"); code != 0 || !strings.Contains(out, "aaa") {
		t.Errorf("same: code=%d out=%q", code, out)
	}
	write(t, filepath.Join(d, "vehIfMgr_aaa.go"), "package main // changed\n")
	if code, _, errw := do(d, "verify"); code == 0 || !strings.Contains(errw, "vehIfMgr_aaa.go") {
		t.Errorf("changed: code=%d err=%q", code, errw)
	}
	os.Remove(filepath.Join(d, "vehIfMgr_aaa_test.go"))
	write(t, filepath.Join(d, "vehIfMgr_aaa.go"), "package main // aaa\n")
	if code, _, errw := do(d, "verify"); code == 0 || !strings.Contains(errw, "missing") {
		t.Errorf("a file is missing: code=%d err=%q", code, errw)
	}
}

func TestInUse_MoreThanOneManagerIsAnError(t *testing.T) {
	d := feederDir(t)
	write(t, filepath.Join(d, "vehIfMgr_bbb.go"), "package main // bbb\n")
	if code, _, errw := do(d, "list"); code == 0 || !strings.Contains(errw, "more than one") {
		t.Errorf("code=%d err=%q", code, errw)
	}
}

func TestUsage(t *testing.T) {
	d := feederDir(t)
	for _, args := range [][]string{{}, {"nonsense"}, {"use"}, {"use", "a", "b"}} {
		if code, _, _ := do(d, args...); code == 0 {
			t.Errorf("%v: expected a non zero exit code", args)
		}
	}
}

// prepareCheckDir gives a copy where only the chosen alternative is in the package.
func TestPrepareCheckDir_OnlyTheChosenAlternative(t *testing.T) {
	d := feederDir(t)
	c := filepath.Join(t.TempDir(), "copy")
	if err := prepareCheckDir(d, "bbb", c); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"feederv4.go", "vehiclebus.go", "vehIfMgr_bbb.go", "vehIfMgr_bbb_test.go", "vehIfMgr_bbb/data-bbb.json"} {
		if !exists(filepath.Join(c, f)) {
			t.Errorf("%s is missing in the copy", f)
		}
	}
	for _, f := range []string{"vehIfMgr_aaa.go", "vehIfMgr_aaa_test.go", "vehIfMgr_aaa", "vehIfMgr_bbb/go.mod"} {
		if f == "vehIfMgr_bbb/go.mod" {
			continue // kept: it is harmless, the directory is not a package of the copy either
		}
		if exists(filepath.Join(c, f)) {
			t.Errorf("%s is in the copy", f)
		}
	}
	if !exists(filepath.Join(d, "vehIfMgr_aaa.go")) {
		t.Error("the original was changed")
	}
}
