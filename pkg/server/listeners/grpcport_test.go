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
	"net"
	"testing"

	"goto/pkg/global"
	"goto/pkg/util"
)

// consecutiveFreePorts finds a port that is free, with the n-1 ports above it, on every interface (which is what the
// listeners bind).
func consecutiveFreePorts(t *testing.T, n int) int {
	t.Helper()
	for attempt := 0; attempt < 50; attempt++ {
		base := freePort(t)
		var held []net.Listener
		ok := base+n <= 65535
		for port := base; ok && port < base+n; port++ {
			ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", port))
			if err != nil {
				ok = false
				break
			}
			held = append(held, ln)
		}
		for _, ln := range held {
			ln.Close()
		}
		if ok {
			return base
		}
	}
	t.Skipf("no %d consecutive free ports", n)
	return 0
}

// occupy takes the port on every interface until the test is over.
func occupy(t *testing.T, port int) {
	t.Helper()
	ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		t.Fatalf("can't take port %d: %v", port, err)
	}
	t.Cleanup(func() { ln.Close() })
}

// freshGRPCListener gives a gRPC listener of the port that is stored the way the default one is, which is closed and
// forgotten when the test is over.
func freshGRPCListener(t *testing.T, port int) *Listener {
	t.Helper()
	setup(t)
	l := newListener(port, PROTOL_GRPC, "", false)
	if err, _ := AddOrUpdateListener(l); err != nil {
		t.Fatalf("AddOrUpdateListener: %v", err)
	}
	t.Cleanup(func() {
		l.Close()
		RemoveListener(l)
	})
	return l
}

// A listener whose port is in use takes the next port that is free, and is registered under it.
func TestInitListenerOnFreePortTakesTheNextFreePort(t *testing.T) {
	base := consecutiveFreePorts(t, 3)
	occupy(t, base)
	occupy(t, base+1)
	l := freshGRPCListener(t, base)
	label := l.Label
	if !l.InitListenerOnFreePort() {
		t.Fatalf("the listener is not bound, though port %d is free", base+2)
	}
	if l.Port != base+2 {
		t.Errorf("port = %d, want %d: the ones below are in use", l.Port, base+2)
	}
	if got := l.Listener.Addr().(*net.TCPAddr).Port; got != base+2 {
		t.Errorf("the listener is bound to port %d, want %d", got, base+2)
	}
	if GetListenerForPort(base+2) != l || GetListenerForPort(base) != nil {
		t.Errorf("listeners of the ports = %v and %v, want the listener under its new port only", GetListenerForPort(base+2), GetListenerForPort(base))
	}
	grpcListenerOf := func(port int) *Listener {
		listenersLock.RLock()
		defer listenersLock.RUnlock()
		return grpcListeners[port]
	}
	if grpcListenerOf(base+2) != l || grpcListenerOf(base) != nil {
		t.Errorf("the gRPC listeners don't have the listener under port %d", base+2)
	}
	if l.Label == label || l.Label != util.BuildListenerLabel(base+2) {
		t.Errorf("label = %q, want one made from the new port", l.Label)
	}
	if !isListening(base + 2) {
		t.Errorf("nothing accepts connections on port %d", base+2)
	}
}

// A listener whose port is free stays on it.
func TestInitListenerOnFreePortKeepsAFreePort(t *testing.T) {
	base := consecutiveFreePorts(t, 1)
	l := freshGRPCListener(t, base)
	if !l.InitListenerOnFreePort() || l.Port != base || GetListenerForPort(base) != l {
		t.Errorf("port = %d, listener of the port = %v, want the listener on %d", l.Port, GetListenerForPort(base), base)
	}
}

// The ports that the instance has listeners for are not taken, even though they are not open and could be bound.
func TestInitListenerOnFreePortSkipsPortsOfOtherListeners(t *testing.T) {
	base := consecutiveFreePorts(t, 4)
	occupy(t, base)
	other := newListener(base+1, PROTOL_TCP, "", false)
	other.store()
	t.Cleanup(func() { RemoveListener(other) })
	listenersLock.Lock()
	initialDefs[base+2] = &PortProtoConfig{Port: base + 2, Proto: PROTOL_TCP}
	listenersLock.Unlock()
	t.Cleanup(func() { listenersLock.Lock(); delete(initialDefs, base+2); listenersLock.Unlock() })
	l := freshGRPCListener(t, base)
	if !l.InitListenerOnFreePort() || l.Port != base+3 {
		t.Errorf("port = %d, want %d: %d has a listener, and %d is defined by the startup ports", l.Port, base+3, base+1, base+2)
	}
	if GetListenerForPort(base+1) != other {
		t.Errorf("the listener of port %d was replaced", base+1)
	}
}

// The port is looked for once. A listener that has its port, and finds it in use when it binds again (the server
// restarts), doesn't move.
func TestInitListenerOnFreePortDoesNotMoveAfterItIsBound(t *testing.T) {
	base := consecutiveFreePorts(t, 2)
	l := freshGRPCListener(t, base)
	if !l.InitListenerOnFreePort() || l.Port != base {
		t.Fatalf("port = %d, want the listener bound on %d", l.Port, base)
	}
	l.Close()
	occupy(t, base)
	if l.InitListenerOnFreePort() {
		t.Errorf("the listener is bound on port %d, which is in use", l.Port)
	}
	if l.Port != base || GetListenerForPort(base) != l || GetListenerForPort(base+1) != nil {
		t.Errorf("port = %d, want it to stay %d", l.Port, base)
	}
}

// With no free port the listener stays as it was.
func TestInitListenerOnFreePortWithNoPortLeftStays(t *testing.T) {
	ln, err := net.Listen("tcp", "0.0.0.0:65535")
	if err != nil {
		t.Skipf("can't take port 65535: %v", err)
	}
	defer ln.Close()
	l := freshGRPCListener(t, 65535)
	if l.InitListenerOnFreePort() {
		t.Errorf("the listener is bound on port %d", l.Port)
	}
	if l.Port != 65535 || GetListenerForPort(65535) != l {
		t.Errorf("port = %d, listener of 65535 = %v, want the listener left on 65535", l.Port, GetListenerForPort(65535))
	}
}

// The gRPC port of the instance is the one that the default listener has taken.
func TestBindDefaultGRPCListenerSetsTheGRPCPortOfTheInstance(t *testing.T) {
	setup(t)
	base := consecutiveFreePorts(t, 2)
	occupy(t, base)
	saved, savedPort := DefaultGRPCListener, global.Self.GRPCPort
	fresh := newListener(base, PROTOL_GRPC, "", false)
	DefaultGRPCListener = fresh
	global.Self.GRPCPort = base
	t.Cleanup(func() {
		fresh.Close()
		RemoveListener(fresh)
		DefaultGRPCListener, global.Self.GRPCPort = saved, savedPort
	})
	InitDefaultGRPCListener()
	if !BindDefaultGRPCListener() {
		t.Fatal("the default listener is not bound")
	}
	if fresh.Port != base+1 || global.Self.GRPCPort != base+1 {
		t.Errorf("default listener port = %d, gRPC port of the instance = %d, want both %d", fresh.Port, global.Self.GRPCPort, base+1)
	}
	if GetListenerForPort(base+1) != fresh {
		t.Errorf("listener of port %d = %v, want the default gRPC listener", base+1, GetListenerForPort(base+1))
	}
}
