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
	"encoding/json"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// udpServing registers a UDP server that only counts what it serves and stops, for the length of the test.
func udpServing(t *testing.T) (served, stopped *atomic.Int32) {
	t.Helper()
	setup(t)
	served, stopped = &atomic.Int32{}, &atomic.Int32{}
	ConfigureUDPServer(func(cfg UDPServeConfig) (func(), error) {
		served.Add(1)
		return func() { stopped.Add(1) }, nil
	})
	t.Cleanup(func() { ConfigureUDPServer(nil) })
	return served, stopped
}

// mustParse reads a listener from JSON, like the API does.
func mustParse(t *testing.T, body string) *Listener {
	t.Helper()
	l := newListener(0, "", "", false)
	if err := json.Unmarshal([]byte(body), l); err != nil {
		t.Fatalf("listener %s: %v", body, err)
	}
	return l
}

// udpBound tells if the UDP port is taken.
func udpBound(port int) bool {
	c, err := net.ListenUDP("udp", &net.UDPAddr{Port: port})
	if err != nil {
		return true
	}
	c.Close()
	return false
}

func TestUDPProtocolsAreAssigned(t *testing.T) {
	for _, tt := range []struct {
		protocol, l8     string
		tls, autoCert    bool
		wantProtocolName string
	}{
		{"udp", "udp", false, false, "udp"},
		{"UDP", "udp", false, false, "udp"},
		{"udps", "udps", true, true, "udps"},
		{"UDPS", "udps", true, true, "udps"},
	} {
		l := newListener(9000, tt.protocol, "", false)
		l.assignProtocol()
		if !l.IsUDP || l.IsTCP || l.IsHTTP || l.L8Proto != tt.l8 || l.TLS != tt.tls || l.AutoCert != tt.autoCert || l.Protocol != tt.wantProtocolName {
			t.Errorf("%s: listener = %+v, want a UDP one of l8 protocol %s (tls %t, auto cert %t)", tt.protocol, l, tt.l8, tt.tls, tt.autoCert)
		}
	}
}

func TestStartupPortsWithUDPProtocols(t *testing.T) {
	// the first port is the one of the server, which is the one that it already has when it is not given
	pp := parseListenerPorts([]string{"0", "9001/udp", "9002/UDPS", "9003/udps/mtls"})
	if len(pp) != 4 {
		t.Fatalf("ports = %d, want 4", len(pp))
	}
	for i, want := range []struct {
		port  int
		proto string
		mtls  bool
	}{{9001, "udp", false}, {9002, "udps", false}, {9003, "udps", true}} {
		if got := pp[i+1]; got.Port != want.port || got.Proto != want.proto || got.MTLS != want.mtls {
			t.Errorf("port %d = %+v, want protocol %s (mtls %t)", want.port, got, want.proto, want.mtls)
		}
	}
	l := createPortListener(9002, 0, pp[2].Proto, false, false, map[int]bool{})
	if l == nil || !l.IsUDP || l.L8Proto != "udps" || !l.TLS {
		t.Errorf("listener of a startup port = %+v, want a udps listener with TLS", l)
	}
}

func TestDiffTellsUDPFromUDPS(t *testing.T) {
	udp := newListener(9000, "udp", "", false)
	udp.assignProtocol()
	udps := newListener(9000, "udps", "", false)
	udps.assignProtocol()
	same := newListener(9000, "udp", "", false)
	same.assignProtocol()
	if !Diff(udp, udps) {
		t.Error("a listener that went from udp to udps is not a change")
	}
	if Diff(udp, same) {
		t.Error("two udp listeners are a change")
	}
}

func TestUDPListenerOpensWithoutAServerAndIsLeftToWhatReadsIt(t *testing.T) {
	setup(t)
	port := freeUDPPort(t)
	forget(t, port)
	if err, msg := AddOrUpdateListener(&Listener{Port: port, Protocol: "udp", Open: true}); err != nil {
		t.Fatalf("add: %v %s", err, msg)
	}
	l := GetListenerForPort(port)
	if l == nil || !l.Open || l.UDPConn == nil || l.UDPServed() {
		t.Errorf("listener = %+v, want an open one with a socket that no server serves", l)
	}
}

func TestUDPListenerIsServedWhileItIsOpen(t *testing.T) {
	served, stopped := udpServing(t)
	port := freeUDPPort(t)
	forget(t, port)
	if err, msg := AddOrUpdateListener(&Listener{Port: port, Protocol: "udp", Open: true}); err != nil {
		t.Fatalf("add: %v %s", err, msg)
	}
	l := GetListenerForPort(port)
	if served.Load() != 1 || !l.UDPServed() {
		t.Errorf("served = %d, served by the server = %t, want once", served.Load(), l.UDPServed())
	}
	l.Close()
	if stopped.Load() != 1 || l.UDPServed() || l.Open || l.UDPConn != nil {
		t.Errorf("after close: stopped = %d, served = %t, open = %t, socket = %v, want the server stopped and the socket closed", stopped.Load(), l.UDPServed(), l.Open, l.UDPConn)
	}
	l.Close()
	if stopped.Load() != 1 {
		t.Errorf("closing a closed listener stopped the server %d times, want once", stopped.Load())
	}
}

func TestUDPListenerIsClosedAndOpenedAndRemovedThroughTheAPI(t *testing.T) {
	served, stopped := udpServing(t)
	port := freeUDPPort(t)
	forget(t, port)
	expectStatus(t, call(t, "POST", "/server/listeners/add", addJSON(port, "udp", true, "")), 200, fmt.Sprintf("Listener %d added and opened.", port))
	if !udpBound(port) {
		t.Fatal("the port is not bound by the listener that was added open")
	}

	expectStatus(t, call(t, "POST", fmt.Sprintf("/server/listeners/%d/close", port), ""), 200, fmt.Sprintf("Listener on port %d closed", port))
	if udpBound(port) || stopped.Load() != 1 {
		t.Errorf("after close: bound = %t, server stops = %d, want the port free and the server stopped", udpBound(port), stopped.Load())
	}
	expectStatus(t, call(t, "POST", fmt.Sprintf("/server/listeners/%d/close", port), ""), 400, fmt.Sprintf("Port %d not open", port))

	expectStatus(t, call(t, "POST", fmt.Sprintf("/server/listeners/%d/open", port), ""), 200, fmt.Sprintf("Listener opened on port %d", port))
	if !udpBound(port) || served.Load() != 2 {
		t.Errorf("after open: bound = %t, served = %d, want the port taken and served again", udpBound(port), served.Load())
	}

	expectStatus(t, call(t, "POST", fmt.Sprintf("/server/listeners/%d/open", port), ""), 200, fmt.Sprintf("Listener reopened on port %d", port))
	if !udpBound(port) || served.Load() != 3 || stopped.Load() != 2 {
		t.Errorf("after reopen: bound = %t, served = %d, stops = %d, want 3 and 2", udpBound(port), served.Load(), stopped.Load())
	}

	expectStatus(t, call(t, "POST", fmt.Sprintf("/server/listeners/%d/remove", port), ""), 200, fmt.Sprintf("Listener on port %d removed", port))
	if udpBound(port) || stopped.Load() != 3 {
		t.Errorf("after remove: bound = %t, server stops = %d, want the port free and the server stopped", udpBound(port), stopped.Load())
	}
	if GetListenerForPort(port) != nil {
		t.Error("the removed listener is still there")
	}
}

func TestUDPSListenerGetsTLSConfigAndCertForTheServer(t *testing.T) {
	setup(t)
	var got UDPServeConfig
	ConfigureUDPServer(func(cfg UDPServeConfig) (func(), error) {
		got = cfg
		return func() {}, nil
	})
	t.Cleanup(func() { ConfigureUDPServer(nil) })
	port := freeUDPPort(t)
	forget(t, port)
	extra := `,"mTLS":true,"alpn":{"protos":["echo","goto"]}`
	if err, msg := AddOrUpdateListener(mustParse(t, addJSON(port, "udps", true, extra))); err != nil {
		t.Fatalf("add: %v %s", err, msg)
	}
	if !got.Secure || got.Port != port || got.Conn == nil || got.ListenerID == "" {
		t.Fatalf("served = %+v, want a secure config of the listener with its socket", got)
	}
	if got.TLSConfig == nil || len(got.TLSConfig.Certificates) != 1 {
		t.Fatalf("TLS config = %+v, want the generated cert of the listener", got.TLSConfig)
	}
	if got.TLSConfig.GetConfigForClient != nil {
		t.Error("TLS config has the handshake hook of the TCP listeners, which QUIC and DTLS don't take")
	}
	if len(got.ALPN) != 2 || got.ALPN[0] != "echo" || len(got.TLSConfig.NextProtos) != 2 {
		t.Errorf("ALPN = %v, next protos = %v, want the two of the listener", got.ALPN, got.TLSConfig.NextProtos)
	}
	if got.TLSConfig.ClientAuth == 0 {
		t.Error("TLS config does not ask for client certs for an mTLS listener")
	}
}

func TestUDPSListenerDoesNotOpenWithoutAServer(t *testing.T) {
	setup(t)
	port := freeUDPPort(t)
	forget(t, port)
	_, msg := AddOrUpdateListener(&Listener{Port: port, Protocol: "udps", Open: true})
	if want := fmt.Sprintf("Listener %d added but failed to open.", port); msg != want {
		t.Errorf("msg = %q, want %q", msg, want)
	}
	if udpBound(port) {
		t.Error("the port of a udps listener that could not be served is bound")
	}
}

func TestUDPSListenerThatCannotBeServedIsNotReopenedAgainAndAgain(t *testing.T) {
	setup(t)
	saved := reopenRetryDelay
	reopenRetryDelay = time.Minute
	t.Cleanup(func() { reopenRetryDelay = saved })
	port := freeUDPPort(t)
	forget(t, port)
	if err, msg := AddOrUpdateListener(&Listener{Port: port, Protocol: "udp", Open: true}); err != nil {
		t.Fatalf("add: %v %s", err, msg)
	}
	start := time.Now()
	_, msg := AddOrUpdateListener(&Listener{Port: port, Protocol: "udps", Open: true})
	if time.Since(start) > 5*time.Second {
		t.Errorf("the update waited %s for a listener that retrying does not help", time.Since(start))
	}
	if want := fmt.Sprintf("Listener %d already present, failed to restart.", port); msg != want {
		t.Errorf("msg = %q, want %q", msg, want)
	}
	if udpBound(port) {
		t.Error("the port of a udps listener that could not be served is bound")
	}
}

func TestUDPServerThatFailsLeavesThePortFree(t *testing.T) {
	setup(t)
	ConfigureUDPServer(func(UDPServeConfig) (func(), error) { return nil, fmt.Errorf("broken") })
	t.Cleanup(func() { ConfigureUDPServer(nil) })
	port := freeUDPPort(t)
	forget(t, port)
	_, msg := AddOrUpdateListener(&Listener{Port: port, Protocol: "udp", Open: true})
	if want := fmt.Sprintf("Listener %d added but failed to open.", port); msg != want {
		t.Errorf("msg = %q, want %q", msg, want)
	}
	if udpBound(port) {
		t.Error("the port is bound after the server failed to serve it")
	}
}

func TestInitialUDPListenersOpenWhenTheUDPServerIsConfigured(t *testing.T) {
	setup(t)
	port := freeUDPPort(t)
	forget(t, port)
	if l := AddInitialListener(&PortProtoConfig{Port: port, Proto: "udp"}); l == nil || !l.IsUDP {
		t.Fatalf("initial listener = %+v, want a UDP one", l)
	}
	t.Cleanup(func() { RemoveInitialListener(port) })
	if udpBound(port) {
		t.Fatal("an initial UDP listener is open before the UDP server is configured")
	}
	served, _ := udpServing(t)
	if !udpBound(port) || served.Load() != 1 {
		t.Errorf("after the UDP server was configured: bound = %t, served = %d, want the port taken and served", udpBound(port), served.Load())
	}
}

func TestConfiguringNoUDPServerOpensNothing(t *testing.T) {
	setup(t)
	port := freeUDPPort(t)
	forget(t, port)
	AddInitialListener(&PortProtoConfig{Port: port, Proto: "udp"})
	t.Cleanup(func() { RemoveInitialListener(port) })
	ConfigureUDPServer(nil)
	if udpBound(port) {
		t.Error("an initial UDP listener was opened with no server to serve it")
	}
}
