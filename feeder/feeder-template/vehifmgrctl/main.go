/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
*
* ----------------------------------------------------------------------------
*
* vehifmgrctl selects the vehicle interface manager of the feeder template feederv4.
*
* The feeder is the same for all vehicle interfaces. The vehicle interface manager is the one
* part that is replaced, and each alternative is stored in a directory vehIfMgr_xxx of
* the feeder directory, where xxx tells which interface it supports. The alternative that is in use
* is the one whose .go files are copied into the feeder directory itself. This tool does the copying,
* which can also be done by hand, see feeder/feeder-template/feederv4/README.md.
*
*   go run ./feeder/feeder-template/vehifmgrctl list
*   go run ./feeder/feeder-template/vehifmgrctl use evic [-f]
*   go run ./feeder/feeder-template/vehifmgrctl verify
*   go run ./feeder/feeder-template/vehifmgrctl check [-race] [name ...]
*
* list    shows the alternatives, and which one is in use.
* use     makes the alternative the one in use. A file of the one that is in use that has been changed is
*         not overwritten, unless -f is given.
* verify  checks that the files of the one in use are the same as in its directory.
* check   vets and tests the feeder with each alternative (default all), in a temporary copy, without
*         changing the feeder directory. This is what the CI does.
**/
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const altPrefix = "vehIfMgr_"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, out, errw io.Writer) int {
	dir := ""
	rest := []string{}
	for i := 0; i < len(args); i++ {
		if args[i] == "-dir" && i+1 < len(args) {
			dir = args[i+1]
			i++
		} else {
			rest = append(rest, args[i])
		}
	}
	if len(rest) == 0 {
		fmt.Fprintln(errw, "usage: vehifmgrctl [-dir feederdir] list | use <name> [-f] | verify | check [-race] [name ...]")
		return 2
	}
	if dir == "" {
		var err error
		if dir, err = findFeederDir(); err != nil {
			fmt.Fprintln(errw, err)
			return 1
		}
	}
	var err error
	switch rest[0] {
	case "list":
		err = cmdList(dir, out)
	case "use":
		force := false
		names := []string{}
		for _, a := range rest[1:] {
			if a == "-f" {
				force = true
			} else {
				names = append(names, a)
			}
		}
		if len(names) != 1 {
			fmt.Fprintln(errw, "usage: vehifmgrctl use <name> [-f]")
			return 2
		}
		err = cmdUse(dir, names[0], force, out)
	case "verify":
		err = cmdVerify(dir, out)
	case "check":
		race := false
		names := []string{}
		for _, a := range rest[1:] {
			if a == "-race" {
				race = true
			} else {
				names = append(names, a)
			}
		}
		err = cmdCheck(dir, names, race, out, errw)
	default:
		fmt.Fprintf(errw, "unknown command %q\n", rest[0])
		return 2
	}
	if err != nil {
		fmt.Fprintln(errw, err)
		return 1
	}
	return 0
}

// findFeederDir finds feeder/feeder-template/feederv4 from the current directory or one above it.
func findFeederDir() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for d := wd; ; d = filepath.Dir(d) {
		for _, rel := range []string{filepath.Join("feeder", "feeder-template", "feederv4"), "feederv4", "."} {
			c := filepath.Join(d, rel)
			if _, err := os.Stat(filepath.Join(c, "feederv4.go")); err == nil {
				return c, nil
			}
		}
		if filepath.Dir(d) == d {
			return "", fmt.Errorf("cannot find the feederv4 directory from %s, use -dir", wd)
		}
	}
}

// alternatives returns the names of the alternatives: the directories vehIfMgr_<name>.
func alternatives(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), altPrefix) && len(e.Name()) > len(altPrefix) {
			names = append(names, strings.TrimPrefix(e.Name(), altPrefix))
		}
	}
	sort.Strings(names)
	return names, nil
}

// goFiles returns the names of the .go files that are directly in dir.
func goFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// inUseFiles returns the files in the feeder directory that belong to the alternative in use: the
// .go files whose names begin with vehIfMgr_ . The files that are shared by all alternatives
// (vehiclebus.go) do not.
func inUseFiles(dir string) ([]string, error) {
	all, err := goFiles(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, n := range all {
		if strings.HasPrefix(n, altPrefix) {
			names = append(names, n)
		}
	}
	return names, nil
}

// inUse returns the name of the alternative in use, or "" if there is none. The alternative is in use
// if its manager file vehIfMgr_<name>.go is in the feeder directory.
func inUse(dir string) (string, error) {
	names, err := alternatives(dir)
	if err != nil {
		return "", err
	}
	var found []string
	for _, n := range names {
		if _, err := os.Stat(filepath.Join(dir, altPrefix+n+".go")); err == nil {
			found = append(found, n)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("more than one vehicle interface manager is in %s: %v", dir, found)
}

func sameContent(a, b string) (bool, error) {
	x, err := os.ReadFile(a)
	if err != nil {
		return false, err
	}
	y, err := os.ReadFile(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(x, y), nil
}

func cmdList(dir string, out io.Writer) error {
	names, err := alternatives(dir)
	if err != nil {
		return err
	}
	active, err := inUse(dir)
	if err != nil {
		return err
	}
	for _, n := range names {
		mark := "  "
		if n == active {
			mark = "* "
		}
		fmt.Fprintf(out, "%s%s\n", mark, n)
	}
	if active == "" {
		fmt.Fprintln(out, "no vehicle interface manager is in use")
	}
	return nil
}

// differences returns the files of the one in use that are not the same as in its directory.
func differences(dir string, active string) ([]string, error) {
	files, err := inUseFiles(dir)
	if err != nil {
		return nil, err
	}
	src := filepath.Join(dir, altPrefix+active)
	srcFiles, err := goFiles(src)
	if err != nil {
		return nil, err
	}
	var diff []string
	for _, f := range files {
		same, err := sameContent(filepath.Join(dir, f), filepath.Join(src, f))
		if err != nil || !same {
			diff = append(diff, f)
		}
	}
	for _, f := range srcFiles {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			diff = append(diff, f+" (missing in "+dir+")")
		}
	}
	return diff, nil
}

func cmdVerify(dir string, out io.Writer) error {
	active, err := inUse(dir)
	if err != nil {
		return err
	}
	if active == "" {
		return fmt.Errorf("no vehicle interface manager is in use in %s", dir)
	}
	diff, err := differences(dir, active)
	if err != nil {
		return err
	}
	if len(diff) > 0 {
		return fmt.Errorf("the files of %s in %s differ from those in %s%s: %v", active, dir, altPrefix, active, diff)
	}
	fmt.Fprintf(out, "%s is in use, and its files are the same as in %s%s\n", active, altPrefix, active)
	return nil
}

func cmdUse(dir string, name string, force bool, out io.Writer) error {
	names, err := alternatives(dir)
	if err != nil {
		return err
	}
	found := false
	for _, n := range names {
		found = found || n == name
	}
	if !found {
		return fmt.Errorf("there is no alternative %q, the alternatives are %v", name, names)
	}
	newSrc := filepath.Join(dir, altPrefix+name)
	newFiles, err := goFiles(newSrc)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(newSrc, altPrefix+name+".go")); err != nil {
		return fmt.Errorf("%s has no %s%s.go", newSrc, altPrefix, name)
	}
	oldFiles, err := inUseFiles(dir)
	if err != nil {
		return err
	}
	if active, err := inUse(dir); err != nil {
		return err
	} else if active != "" && !force {
		diff, err := differences(dir, active)
		if err != nil {
			return err
		}
		if len(diff) > 0 {
			return fmt.Errorf("%v differ from the copies in %s%s, so they would be lost. Copy them there, or use -f", diff, altPrefix, active)
		}
	} else if active == "" && len(oldFiles) > 0 && !force {
		return fmt.Errorf("%v are in %s but they are no vehicle interface manager of an alternative. Use -f to remove them", oldFiles, dir)
	}
	for _, f := range oldFiles {
		if err := os.Remove(filepath.Join(dir, f)); err != nil {
			return err
		}
	}
	for _, f := range newFiles {
		if err := copyFile(filepath.Join(newSrc, f), filepath.Join(dir, f)); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "%s is now in use: %v\n", name, newFiles)
	return nil
}

func copyFile(from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, data, 0644)
}

// copyTree copies the files of the directory src to dst, except the ones for which skip returns true.
func copyTree(src, dst string, skip func(rel string, isDir bool) bool) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "." {
			return os.MkdirAll(dst, 0755)
		}
		if skip != nil && skip(rel, info.IsDir()) {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0755)
		}
		return copyFile(p, filepath.Join(dst, rel))
	})
}

// prepareCheckDir creates in checkDir a copy of the feeder directory in which the alternative is in use.
// The other alternatives are not copied, and neither are their files.
func prepareCheckDir(dir string, name string, checkDir string) error {
	err := copyTree(dir, checkDir, func(rel string, isDir bool) bool {
		top := strings.Split(filepath.ToSlash(rel), "/")[0]
		if isDir {
			return strings.HasPrefix(top, altPrefix) // the directories are added below
		}
		if !strings.Contains(filepath.ToSlash(rel), "/") && strings.HasPrefix(rel, altPrefix) && strings.HasSuffix(rel, ".go") {
			return true // the files of the one in use are replaced
		}
		return strings.HasPrefix(top, altPrefix)
	})
	if err != nil {
		return err
	}
	// the directory of the alternative has data files and other supplements that the tests use
	src := filepath.Join(dir, altPrefix+name)
	if err := copyTree(src, filepath.Join(checkDir, altPrefix+name), func(rel string, isDir bool) bool {
		return isDir && filepath.Base(rel) == "__pycache__"
	}); err != nil {
		return err
	}
	files, err := goFiles(src)
	if err != nil {
		return err
	}
	for _, f := range files {
		if err := copyFile(filepath.Join(src, f), filepath.Join(checkDir, f)); err != nil {
			return err
		}
	}
	return nil
}

// moduleRoot finds the directory of go.mod.
func moduleRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for d := abs; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return d, nil
		}
		if filepath.Dir(d) == d {
			return "", fmt.Errorf("no go.mod above %s", dir)
		}
	}
}

func cmdCheck(dir string, names []string, race bool, out, errw io.Writer) error {
	all, err := alternatives(dir)
	if err != nil {
		return err
	}
	if len(names) == 0 || (len(names) == 1 && names[0] == "all") {
		names = all
	}
	root, err := moduleRoot(dir)
	if err != nil {
		return err
	}
	absDir, _ := filepath.Abs(dir)
	var failed []string
	for _, name := range names {
		// the directory begins with _ so that the go tool does not take it for a package of ./...
		checkDir := filepath.Join(filepath.Dir(absDir), "_vehifmgr_check_"+name)
		os.RemoveAll(checkDir)
		if err := prepareCheckDir(dir, name, checkDir); err != nil {
			os.RemoveAll(checkDir)
			return err
		}
		rel, _ := filepath.Rel(root, checkDir)
		pkg := "./" + filepath.ToSlash(rel)
		steps := [][]string{{"vet", pkg}, {"test", "-count=1", "-timeout", "10m", pkg}}
		if race {
			steps[1] = []string{"test", "-race", "-count=1", "-timeout", "10m", pkg}
		}
		ok := true
		for _, step := range steps {
			fmt.Fprintf(out, "== %s: go %s\n", name, strings.Join(step, " "))
			cmd := exec.Command("go", step...)
			cmd.Dir = root
			cmd.Stdout = out
			cmd.Stderr = errw
			if err := cmd.Run(); err != nil {
				fmt.Fprintf(errw, "%s: go %s failed: %v\n", name, step[0], err)
				ok = false
				break
			}
		}
		os.RemoveAll(checkDir)
		if !ok {
			failed = append(failed, name)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("failed: %v", failed)
	}
	fmt.Fprintf(out, "all alternatives passed: %v\n", names)
	return nil
}
