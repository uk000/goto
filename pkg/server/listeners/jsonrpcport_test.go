/**
 * Copyright 2026 uk
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package listeners

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"

	"goto/pkg/global"
	"goto/pkg/util"
)

// jsonRPCStartup sets the ports of the instance the way the startup arguments do, and gives back what the instance has
// as the default listeners after AddInitialListeners: the ports are restored when the test is over.
func jsonRPCStartup(t *testing.T, jsonRPC, grpc int, ports ...string) {
	t.Helper()
	setup(t)
	saveDefaults(t)
	savedGRPC := global.Self.GRPCPort
	t.Cleanup(func() { global.Self.GRPCPort = savedGRPC })
	initialListeners = nil
	global.Self.JSONRPCPort, global.Self.GRPCPort = jsonRPC, grpc
	AddInitialListeners(ports)
}

// serveSocket serves the socket with a server that answers with the text, until the test is over.
func serveSocket(t *testing.T, ln net.Listener, text string) {
	t.Helper()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, text) })}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
}

func get(t *testing.T, port int) string {
	t.Helper()
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
	if err != nil {
		t.Fatalf("GET on port %d: %v", port, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return string(body)
}

// When the port of the default JSON-RPC listener is in use, the listener takes the next port that is free, which is the
// JSON-RPC port of the instance from then on, and the socket that it bound is the one for the server to serve. The ports
// that the instance is set to use (the gRPC port, and the ones of the ports list) are not taken, even though they are free.
func TestBindDefaultJSONRPCListenerTakesTheNextFreePort(t *testing.T) {
	base := consecutiveFreePorts(t, 6)
	occupy(t, base)
	// base+1 is the gRPC port, base+2 is of a listener of the ports list, and base+3 is the HTTP port
	jsonRPCStartup(t, base, base+1, fmt.Sprint(base+3), fmt.Sprintf("%d/tcp", base+2))
	label := GetListenerForPort(base).Label

	if !BindDefaultJSONRPCListener() {
		t.Fatalf("the default JSON-RPC listener is not bound, though port %d is free", base+4)
	}
	if global.Self.JSONRPCPort != base+4 {
		t.Errorf("JSON-RPC port of the instance = %d, want %d: the ones below are in use or set to be used", global.Self.JSONRPCPort, base+4)
	}
	l := GetListenerForPort(base + 4)
	if l == nil || !l.IsJSONRPC || l.Port != base+4 || GetListenerForPort(base) != nil {
		t.Fatalf("listener of port %d = %+v, listener of port %d = %v, want the JSON-RPC listener under its new port only", base+4, l, base, GetListenerForPort(base))
	}
	if l.Label == label || l.Label != util.BuildListenerLabel(base+4) {
		t.Errorf("label = %q, want one made from the new port", l.Label)
	}
	if !l.isOpen() {
		t.Errorf("the listener of port %d is not open", base+4)
	}
	if GetListenerForPort(base+2) != nil || GetListenerForPort(base+1) != nil {
		t.Errorf("a listener was added for a port that was only skipped")
	}

	ln := TakeJSONRPCSocket()
	if ln == nil {
		t.Fatal("no socket to serve, though the listener is bound")
	}
	if got := ln.Addr().(*net.TCPAddr).Port; got != base+4 {
		t.Fatalf("socket is of port %d, want %d", got, base+4)
	}
	serveSocket(t, ln, "jsonrpc")
	if got := get(t, base+4); got != "jsonrpc" {
		t.Errorf("answer on port %d = %q, want the one of the server that has the socket", base+4, got)
	}
	if l.Listener != nil || !l.isOpen() {
		t.Errorf("listener after the socket is taken: socket %v, open %t, want it to be the server's and the listener still open", l.Listener, l.isOpen())
	}
	if again := TakeJSONRPCSocket(); again != nil {
		t.Errorf("the socket was handed over twice")
		again.Close()
	}
}

// A JSON-RPC port that is free stays as it is.
func TestBindDefaultJSONRPCListenerKeepsAFreePort(t *testing.T) {
	base := consecutiveFreePorts(t, 3)
	jsonRPCStartup(t, base, base+1, fmt.Sprint(base+2))
	if !BindDefaultJSONRPCListener() || global.Self.JSONRPCPort != base {
		t.Fatalf("JSON-RPC port of the instance = %d, want it to stay %d", global.Self.JSONRPCPort, base)
	}
	ln := TakeJSONRPCSocket()
	if ln == nil || ln.Addr().(*net.TCPAddr).Port != base {
		t.Fatalf("socket = %v, want one of port %d", ln, base)
	}
	serveSocket(t, ln, "unchanged")
	if got := get(t, base); got != "unchanged" {
		t.Errorf("answer on port %d = %q", base, got)
	}
}

// A JSON-RPC port that is the one of the HTTP server, or of the gRPC server, is not bound even though it is free: they are
// bound after it, and would be left without their port. The listener takes the next one instead.
func TestBindDefaultJSONRPCListenerLeavesThePortOfTheOtherServers(t *testing.T) {
	for name, ports := range map[string]func(base int) (grpc int, list []string){
		"HTTP": func(base int) (int, []string) { return base + 2, []string{fmt.Sprint(base)} },
		"gRPC": func(base int) (int, []string) { return base, []string{fmt.Sprint(base + 2)} },
	} {
		t.Run(name, func(t *testing.T) {
			base := consecutiveFreePorts(t, 3)
			grpc, list := ports(base)
			jsonRPCStartup(t, base, grpc, list...)
			if !BindDefaultJSONRPCListener() {
				t.Fatal("the default JSON-RPC listener is not bound")
			}
			if global.Self.JSONRPCPort != base+1 {
				t.Errorf("JSON-RPC port of the instance = %d, want %d: %d is the port of the %s server", global.Self.JSONRPCPort, base+1, base, name)
			}
			ln := TakeJSONRPCSocket()
			if ln == nil {
				t.Fatal("no socket to serve")
			}
			defer ln.Close()
			if got := ln.Addr().(*net.TCPAddr).Port; got != base+1 {
				t.Errorf("socket is of port %d, want %d", got, base+1)
			}
			if isListening(base) {
				t.Errorf("port %d is open, though it is for the %s server that binds it later", base, name)
			}
		})
	}
}

// Without a JSON-RPC listener on the port there is nothing to bind, and nothing changes.
func TestBindDefaultJSONRPCListenerWithoutAListener(t *testing.T) {
	base := consecutiveFreePorts(t, 1)
	jsonRPCStartup(t, base, base+1, fmt.Sprint(base+2))
	global.Self.JSONRPCPort = base + 10
	if BindDefaultJSONRPCListener() || global.Self.JSONRPCPort != base+10 {
		t.Errorf("bound = true, or JSON-RPC port = %d, want nothing bound and the port as it was (%d)", global.Self.JSONRPCPort, base+10)
	}
	if ln := TakeJSONRPCSocket(); ln != nil {
		ln.Close()
		t.Errorf("a socket was handed over, though nothing was bound")
	}
}
