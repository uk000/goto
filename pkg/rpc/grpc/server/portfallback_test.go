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

package grpcserver

import (
	"net"
	"testing"

	"goto/pkg/global"
	"goto/pkg/server/listeners"
)

// takenPort is a port that something else has on every interface (which is what the listeners bind) until the test is over.
func takenPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln.Addr().(*net.TCPAddr).Port
}

// When the port of the default gRPC listener is in use, the server serves on the next one that is free, which is the gRPC
// port of the instance from then on, instead of the process dying.
func TestStartServesTheDefaultListenerOnTheNextFreePort(t *testing.T) {
	lc := startLifecycle(t)
	port := takenPort(t)
	saved, savedPort := listeners.DefaultGRPCListener, global.Self.GRPCPort
	def := &listeners.Listener{ListenerID: "default-grpc", Port: port, Protocol: "grpc"}
	def.Init()
	listeners.DefaultGRPCListener = def
	global.Self.GRPCPort = port
	t.Cleanup(func() {
		lc.g.Stop()
		def.Close()
		listeners.RemoveListener(def)
		listeners.DefaultGRPCListener, global.Self.GRPCPort = saved, savedPort
	})
	listeners.InitDefaultGRPCListener()
	mustNotPanic(t, "starting the server", func() { GRPCManager.ServeListener(def) })
	if def.Port == port || global.Self.GRPCPort != def.Port {
		t.Fatalf("default listener port = %d, gRPC port of the instance = %d, want both to be a port that is not %d", def.Port, global.Self.GRPCPort, port)
	}
	if resp, err := call(t, def.Port, "moved"); err != nil || resp.Content != "re:moved" {
		t.Errorf("call on port %d = %v, %v, want the answer of the service", def.Port, resp, err)
	}
}

// A listener that is not the default one stays on its port, and when it can't open it, it is left out and the others are
// served, instead of the server serving on a listener that is nothing.
func TestStartLeavesOutAListenerThatFailsToOpen(t *testing.T) {
	lc := startLifecycle(t)
	busy := takenPort(t)
	bad := &listeners.Listener{ListenerID: "bad-grpc", Port: busy, Protocol: "grpc", IsGRPC: true}
	bad.Init()
	good := lc.newListener(t, "good-grpc")
	GRPCManager.AddListener(bad)
	mustNotPanic(t, "starting the server", func() { GRPCManager.ServeListener(good) })
	if bad.Port != busy || bad.Listener != nil {
		t.Errorf("listener of the port in use: port = %d (was %d), bound = %t, want it left as it was and not bound", bad.Port, busy, bad.Listener != nil)
	}
	if resp, err := call(t, good.Port, "still"); err != nil || resp.Content != "re:still" {
		t.Errorf("call on the listener that opened = %v, %v, want the answer of the service", resp, err)
	}
}
