/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
*
* ----------------------------------------------------------------------------
*
* Tests of the deregistration of the feeder (registration.go), against a fake server that keeps the
* registered names as the server does. The tests of the signals run the test binary as a feeder process
* and signal it, which is not possible on Windows.
**/
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// regServer is a registration server that refuses a name that is registered.
type regServer struct {
	mu       sync.Mutex
	sockFile string
	names    map[string]bool
	requests []string
}

func startStatefulRegServer(t *testing.T) *regServer {
	t.Helper()
	dir, err := os.MkdirTemp("", "reg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	s := &regServer{sockFile: filepath.Join(dir, "r.sock"), names: map[string]bool{}}
	ln, err := net.Listen("unix", s.sockFile)
	if err != nil {
		t.Skipf("cannot listen on a unix socket: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.serve(conn, dir)
		}
	}()
	return s
}

func (s *regServer) serve(conn net.Conn, dir string) {
	defer conn.Close()
	buf := make([]byte, 512)
	n, err := conn.Read(buf)
	if err != nil {
		return
	}
	var req map[string]string
	json.Unmarshal(buf[:n], &req)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, req["action"]+" "+req["name"])
	switch {
	case req["action"] == "dereg":
		delete(s.names, req["name"])
		conn.Write(buf[:n])
	case s.names[req["name"]]:
		conn.Write([]byte(`{"action": "error"}`))
	default:
		s.names[req["name"]] = true
		sock, _ := json.Marshal(filepath.Join(dir, "feeder.sock"))
		fmt.Fprintf(conn, `{"action": "reg", "sockfile": %s}`, sock)
	}
}

func (s *regServer) log() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.requests, ", ")
}

func useRegServer(t *testing.T, sockFile string) {
	saved := feederRegSockFile
	feederRegSockFile = sockFile
	t.Cleanup(func() { feederRegSockFile = saved })
}

// A feeder that has deregistered can be started again without a restart of the server.
func TestDeregisterFeeder_TheNameCanBeRegisteredAgain(t *testing.T) {
	s := startStatefulRegServer(t)
	useRegServer(t, s.sockFile)
	config := ConfigData{Name: "VehicleFeeder"}
	for run := 1; run <= 2; run++ {
		if _, err := registerFeeder(config); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		deregisterFeeder()
	}
	deregisterFeeder() // nothing is registered: nothing is sent
	want := "reg VehicleFeeder, dereg VehicleFeeder, reg VehicleFeeder, dereg VehicleFeeder"
	if got := s.log(); got != want {
		t.Errorf("requests = %q; want %q", got, want)
	}
}

// A feeder that was refused must not deregister the name: it belongs to the feeder that is running.
func TestDeregisterFeeder_ARefusedFeederDoesNotRemoveTheOtherOne(t *testing.T) {
	s := startStatefulRegServer(t)
	useRegServer(t, s.sockFile)
	s.names["VehicleFeeder"] = true
	if _, err := registerFeeder(ConfigData{Name: "VehicleFeeder"}); err == nil {
		t.Fatal("the registration was not refused")
	}
	deregisterFeeder()
	if got := s.log(); got != "reg VehicleFeeder" {
		t.Errorf("requests = %q; a refused feeder must not send dereg", got)
	}
}

func TestDeregisterFeeder_ServerGoneDoesNotBlockTheStop(t *testing.T) {
	s := startStatefulRegServer(t)
	useRegServer(t, s.sockFile)
	if _, err := registerFeeder(ConfigData{Name: "F"}); err != nil {
		t.Fatal(err)
	}
	feederRegSockFile = filepath.Join(t.TempDir(), "gone.sock")
	done := make(chan struct{})
	go func() { deregisterFeeder(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("deregisterFeeder blocked")
	}
}

// TestHelperFeederProcess is not a test: it is the feeder process of the signal tests.
func TestHelperFeederProcess(t *testing.T) {
	sockFile := os.Getenv("FEEDER_HELPER_REGSOCK")
	if sockFile == "" {
		return
	}
	feederRegSockFile = sockFile
	deregisterOnSignal()
	if _, err := registerFeeder(ConfigData{Name: "VehicleFeeder"}); err != nil {
		fmt.Println("refused:", err)
		os.Exit(1)
	}
	fmt.Println("registered")
	time.Sleep(30 * time.Second)
	os.Exit(3) // no signal came
}

func TestDeregisterOnSignal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a process cannot be signalled on Windows")
	}
	// SIGINT is Ctrl-C, SIGTERM is kill, SIGHUP is the end of a terminal or of a screen session
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			s := startStatefulRegServer(t)
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperFeederProcess$")
			cmd.Env = append(os.Environ(), "FEEDER_HELPER_REGSOCK="+s.sockFile)
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()
			registered := false
			for sc := bufio.NewScanner(stdout); sc.Scan(); {
				if sc.Text() == "registered" {
					registered = true
					break
				}
			}
			if !registered {
				t.Fatal("the feeder process did not register")
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Wait(); err != nil {
				t.Errorf("the feeder process ended with %v; want exit code 0", err)
			}
			if got := s.log(); got != "reg VehicleFeeder, dereg VehicleFeeder" {
				t.Errorf("requests = %q; want the registration and the deregistration", got)
			}
		})
	}
}
