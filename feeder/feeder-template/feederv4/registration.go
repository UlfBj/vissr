/**
* (C) 2026 Ford Motor Company
*
* All files and artifacts in the repository at https://github.com/covesa/vissr
* are licensed under the provisions of the license provided by the LICENSE
* file in this repository.
*
* ----------------------------------------------------------------------------
*
* The registration of the feeder with the server (southbound API section 5): register at startup, stop with
* a clear message if that fails, and deregister when the feeder stops, so that it can be started again
* without restarting the server.
*
* A feeder that is killed with SIGKILL, or crashes, cannot deregister. The server then keeps its name until
* the server is restarted.
**/
package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/covesa/vissr/utils"
)

// feederRegSockFile is the registration socket of the server. It is a variable for the tests.
var feederRegSockFile = "/var/tmp/vissv2/feederReg.sock"

// registrationTimeout limits the wait for the answer of the server. The server handles one request at a
// time, and waits some seconds for each feeder that registers, so it must not be short.
const registrationTimeout = 30 * time.Second

// registration is what this process has registered. It is empty until the server has accepted the
// registration, so that a feeder that was refused never deregisters the name, which is then the one of
// another feeder. The mutex is held during the registration, so that a stop waits for the outcome.
var registration struct {
	sync.Mutex
	name     string
	sockFile string
}

// feederRequest sends one request on the registration socket, and returns the response of the server.
func feederRequest(regSockFile string, action string, name string) (map[string]interface{}, error) {
	conn, err := net.Dial("unix", regSockFile)
	if err != nil {
		return nil, fmt.Errorf("cannot connect to the server on %s, is the server running? %w", regSockFile, err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(registrationTimeout))
	request, err := json.Marshal(map[string]string{"action": action, "name": name})
	if err != nil {
		return nil, err
	}
	if _, err := conn.Write(request); err != nil {
		return nil, fmt.Errorf("cannot send the request to the server: %w", err)
	}
	buf := make([]byte, 512)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, fmt.Errorf("no response from the server: %w", err)
	}
	utils.Info.Printf("feederRequest:Response from server: %s", string(buf[:n]))
	var response map[string]interface{}
	if err := json.Unmarshal(buf[:n], &response); err != nil {
		return nil, fmt.Errorf("the response of the server is not JSON: %w", err)
	}
	return response, nil
}

// feederRegister registers the feeder with the server, and returns the socket file that the feeder
// shall listen on.
func feederRegister(regSockFile string, configData ConfigData) (string, error) {
	if configData.Name == "" {
		return "", fmt.Errorf("the feeder has no name, check the feeder configuration file")
	}
	response, err := feederRequest(regSockFile, "reg", configData.Name)
	if err != nil {
		return "", err
	}
	action, ok := mapString(response, "action")
	if !ok {
		return "", fmt.Errorf("the response of the server has no action")
	}
	if action == "error" {
		return "", fmt.Errorf("the server refused to register the name %q. A feeder with that name is probably registered already: "+
			"stop it, or if it is not running any more restart the server, or use another name in the feeder configuration file", configData.Name)
	}
	sockFile, ok := mapString(response, "sockfile")
	if !ok || sockFile == "" {
		return "", fmt.Errorf("the response of the server has no sockfile")
	}
	return sockFile, nil
}

// registerFeeder registers, and remembers the registration for deregisterFeeder.
func registerFeeder(configData ConfigData) (string, error) {
	registration.Lock()
	defer registration.Unlock()
	sockFile, err := feederRegister(feederRegSockFile, configData)
	if err == nil {
		registration.name, registration.sockFile = configData.Name, sockFile
	}
	return sockFile, err
}

// deregisterFeeder removes the registration of this process, if it has one. It does so only once.
func deregisterFeeder() {
	registration.Lock()
	defer registration.Unlock()
	if registration.name == "" {
		return
	}
	if _, err := feederRequest(feederRegSockFile, "dereg", registration.name); err != nil {
		utils.Error.Warnf("Could not deregister the feeder %s: %s", registration.name, err)
	} else {
		utils.Info.Printf("Feeder %s is deregistered", registration.name)
	}
	os.Remove(registration.sockFile)
	registration.name, registration.sockFile = "", ""
}

// feederExit deregisters and ends the process. It is what is used instead of os.Exit after the
// feeder has registered, also by the vehicle interface managers.
func feederExit(code int) {
	deregisterFeeder()
	os.Exit(code)
}

// deregisterOnSignal deregisters when the feeder is stopped: by Ctrl-C, by kill, or by the end of its terminal
// or screen session (SIGHUP, which is how runtest.sh stops it). A second signal stops the feeder at once.
func deregisterOnSignal() {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) { // not for a feeder that is started with nohup
		signals = append(signals, syscall.SIGHUP)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, signals...)
	go func() {
		s := <-stop
		signal.Reset(signals...)
		utils.Info.Printf("Stopping on signal %s", s)
		feederExit(0)
	}()
}
