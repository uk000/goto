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

package udp

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	udpproxy "goto/pkg/proxy/udp"
	"goto/pkg/server/listeners"
	"goto/pkg/server/middleware"
	"goto/pkg/util"
)

var listenersRoutesOnce sync.Once

// serverMode makes the UDP server the one that serves the sockets of the UDP listeners, for the length of the test.
func serverMode(t *testing.T) {
	t.Helper()
	setup()
	listenersRoutesOnce.Do(func() { listeners.Middleware.SetRoutes(nil) })
	InitUDPServer()
	t.Cleanup(func() { listeners.ConfigureUDPServer(nil) })
}

// openUDP adds a listener of the protocol on a free port, and opens it. A port can be taken by someone else between the time
// that it is found free and the time that the listener binds it, and then the listener is not opened: another port is
// tried, a few times, and the test finds out what is wrong with the listener if it is still not opened.
func openUDP(t *testing.T, protocol string) int {
	t.Helper()
	const attempts = 5
	port := 0
	for attempt := 1; attempt <= attempts; attempt++ {
		port = freeUDPPort(t)
		forget(t, port)
		err, msg := listeners.AddOrUpdateListener(&listeners.Listener{Port: port, Protocol: protocol, Open: true})
		if err != nil {
			t.Fatalf("cannot add the %s listener: %v %s", protocol, err, msg)
		}
		if listeners.GetListenerForPort(port) != nil {
			break
		}
		t.Logf("the %s listener could not be opened on port %d (attempt %d of %d): %s", protocol, port, attempt, attempts, msg)
	}
	return port
}

// echoed sends the packet to the port and gives what comes back, without the Goto headers that an echo has before the payload.
func echoed(t *testing.T, port int, packet []byte) ([]byte, error) {
	t.Helper()
	return echoedWithin(t, port, packet, 2*time.Second)
}

// echoedWithin is echoed, waiting for the echo no longer than the timeout.
func echoedWithin(t *testing.T, port int, packet []byte, timeout time.Duration) ([]byte, error) {
	t.Helper()
	got, _, err := echoedRawWithin(t, port, packet, timeout)
	return stripHead(got), err
}

// echoedRaw sends the packet to the port and gives what comes back as it is, with the Goto headers if there are any.
func echoedRaw(t *testing.T, port int, packet []byte) ([]byte, error) {
	t.Helper()
	got, _, err := echoedRawWithin(t, port, packet, 2*time.Second)
	return got, err
}

// echoedRawWithin is echoedRaw, waiting for the echo no longer than the timeout. It also gives the address that the packet
// was sent from.
func echoedRawWithin(t *testing.T, port int, packet []byte, timeout time.Duration) ([]byte, net.Addr, error) {
	t.Helper()
	c, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(timeout))
	if _, err := c.Write(packet); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, maxPacketSize)
	n, err := c.Read(buf)
	return buf[:n], c.LocalAddr(), err
}

// callWithBody makes a request with a body to the API of the listeners.
func callWithBody(method, target, body string) *httptest.ResponseRecorder {
	setup()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), util.CurrentPortKey, 8080))
	_, req, _ = util.WithRequestStore(req, nil)
	rr := httptest.NewRecorder()
	middleware.RootRouters["/server"].ServeHTTP(rr, req)
	return rr
}

// portIsFree tells whether the UDP port can be bound.
func portIsFree(port int) bool {
	c, err := net.ListenUDP("udp", &net.UDPAddr{Port: port})
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func TestUDPServerEchoesPacketsAsTheyAre(t *testing.T) {
	serverMode(t)
	port := openUDP(t, "udp")
	large := bytes.Repeat([]byte("0123456789"), 800)
	binary := make([]byte, 256)
	for i := range binary {
		binary[i] = byte(i)
	}
	for name, packet := range map[string][]byte{
		"text":   []byte("hello udp"),
		"binary": binary,
		"large":  large,
		"empty":  {},
	} {
		got, err := echoed(t, port, packet)
		if err != nil {
			t.Errorf("%s: no echo: %v", name, err)
		} else if !bytes.Equal(got, packet) {
			t.Errorf("%s: echoed %d bytes, want the %d bytes that were sent", name, len(got), len(packet))
		}
	}
}

func TestUDPServerEchoesToEachClientItsOwnPackets(t *testing.T) {
	serverMode(t)
	port := openUDP(t, "udp")
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			msg := []byte(fmt.Sprintf("client-%d", i))
			if got, err := echoed(t, port, msg); err != nil || !bytes.Equal(got, msg) {
				t.Errorf("client %d got %q (%v), want %q", i, got, err, msg)
			}
		}()
	}
	wg.Wait()
}

func TestUDPListenerIsOpenedAndClosedThroughTheListenersAPI(t *testing.T) {
	serverMode(t)
	port := freeUDPPort(t)
	forget(t, port)

	rr := callWithBody("POST", "/server/listeners/add", fmt.Sprintf(`{"port":%d,"protocol":"udp","open":true}`, port))
	if rr.Code != http.StatusOK {
		t.Fatalf("add = %d %q", rr.Code, rr.Body.String())
	}
	if got, err := echoed(t, port, []byte("one")); err != nil || string(got) != "one" {
		t.Fatalf("after add: got %q (%v), want an echo", got, err)
	}

	rr = callWithBody("POST", fmt.Sprintf("/server/listeners/%d/close", port), "")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "closed") {
		t.Fatalf("close = %d %q", rr.Code, rr.Body.String())
	}
	if _, err := echoed(t, port, []byte("two")); err == nil {
		t.Error("the closed port still echoes")
	}
	if !portIsFree(port) {
		t.Error("the closed port is still bound")
	}
	if l := listeners.GetListenerForPort(port); l == nil || l.Open {
		t.Errorf("listener after close = %+v, want one that is not open", l)
	}
	rr = callWithBody("POST", fmt.Sprintf("/server/listeners/%d/close", port), "")
	if rr.Code != http.StatusBadRequest {
		t.Errorf("close of a closed port = %d %q, want 400", rr.Code, rr.Body.String())
	}

	rr = callWithBody("POST", fmt.Sprintf("/server/listeners/%d/open", port), "")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "opened") {
		t.Fatalf("open = %d %q", rr.Code, rr.Body.String())
	}
	if got, err := echoed(t, port, []byte("three")); err != nil || string(got) != "three" {
		t.Fatalf("after open: got %q (%v), want an echo", got, err)
	}

	rr = callWithBody("POST", fmt.Sprintf("/server/listeners/%d/reopen", port), "")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "reopened") {
		t.Fatalf("reopen = %d %q", rr.Code, rr.Body.String())
	}
	if got, err := echoed(t, port, []byte("four")); err != nil || string(got) != "four" {
		t.Fatalf("after reopen: got %q (%v), want an echo", got, err)
	}

	rr = callWithBody("POST", fmt.Sprintf("/server/listeners/%d/remove", port), "")
	if rr.Code != http.StatusOK {
		t.Fatalf("remove = %d %q", rr.Code, rr.Body.String())
	}
	if !portIsFree(port) {
		t.Error("the removed port is still bound")
	}
	if l := listeners.GetListenerForPort(port); l != nil {
		t.Errorf("listener after remove = %+v, want none", l)
	}
}

func TestUDPListenerThatIsAddedWithoutOpenIsNotServedUntilItIsOpened(t *testing.T) {
	serverMode(t)
	port := storeListener(t, "udp")
	if !portIsFree(port) {
		t.Fatal("a listener that is not open is bound")
	}
	rr := callWithBody("POST", fmt.Sprintf("/server/listeners/%d/open", port), "")
	if rr.Code != http.StatusOK {
		t.Fatalf("open = %d %q", rr.Code, rr.Body.String())
	}
	if got, err := echoed(t, port, []byte("hi")); err != nil || string(got) != "hi" {
		t.Errorf("got %q (%v), want an echo", got, err)
	}
}

func TestUDPListenerThatIsUpdatedKeepsEchoing(t *testing.T) {
	serverMode(t)
	port := openUDP(t, "udp")
	old := listeners.GetListenerForPort(port)
	for i := 0; i < 3; i++ {
		if err, msg := listeners.AddOrUpdateListener(&listeners.Listener{Port: port, Protocol: "udp", Open: true}); err != nil {
			t.Fatalf("update: %v %s", err, msg)
		}
		msg := []byte(fmt.Sprintf("round-%d", i))
		if got, err := echoed(t, port, msg); err != nil || !bytes.Equal(got, msg) {
			t.Fatalf("round %d: got %q (%v), want an echo", i, got, err)
		}
	}
	if old.UDPServed() {
		t.Error("the listener that was replaced is still served")
	}
}

func TestInitialUDPListenerIsOpenedWhenTheUDPServerStarts(t *testing.T) {
	setup()
	port := freeUDPPort(t)
	forget(t, port)
	listeners.AddInitialListener(&listeners.PortProtoConfig{Port: port, Proto: "udp"})
	t.Cleanup(func() { listeners.RemoveInitialListener(port) })
	if !portIsFree(port) {
		t.Fatal("an initial listener is bound before the UDP server starts")
	}
	InitUDPServer()
	t.Cleanup(func() { listeners.ConfigureUDPServer(nil) })
	if got, err := echoed(t, port, []byte("initial")); err != nil || string(got) != "initial" {
		t.Errorf("got %q (%v), want an echo", got, err)
	}
	if l := listeners.GetListenerForPort(port); l == nil || !l.IsUDP || !l.Open || l.L8Proto != "udp" {
		t.Errorf("listener = %+v, want an open UDP one", l)
	}
}

func TestUDPProxyTakesTheTrafficOfThePortAndTheServerEchoesWhenItDoesNot(t *testing.T) {
	serverMode(t)
	port := openUDP(t, "udp")
	upstream := startEchoUpstream(t)

	if got, err := echoed(t, port, []byte("before")); err != nil || string(got) != "before" {
		t.Fatalf("before the proxy: got %q (%v), want an echo", got, err)
	}

	udpproxy.ProxyUDPUpstream(port, upstream.addr, 0, 0)
	for i := 0; i < 10; i++ {
		msg := fmt.Sprintf("proxied-%d", i)
		if got, err := echoedRaw(t, port, []byte(msg)); err != nil || string(got) != "echo:"+msg {
			t.Fatalf("with the proxy: got %q (%v), want %q from the upstream", got, err, "echo:"+msg)
		}
	}
	if n := upstream.packets.Load(); n != 10 {
		t.Errorf("upstream got %d packets, want 10: the proxy must get every packet, and the server none", n)
	}

	udpproxy.StopUDPUpstream(port, upstream.addr)
	if got, err := echoed(t, port, []byte("after")); err != nil || string(got) != "after" {
		t.Errorf("after the proxy stopped: got %q (%v), want an echo", got, err)
	}
	if n := upstream.packets.Load(); n != 10 {
		t.Errorf("upstream got %d packets after the proxy stopped, want 10", n)
	}

	udpproxy.ProxyUDPUpstream(port, upstream.addr, 0, 0)
	if got, err := echoedRaw(t, port, []byte("again")); err != nil || string(got) != "echo:again" {
		t.Errorf("with the proxy started again: got %q (%v), want an answer from the upstream", got, err)
	}
}

func TestUDPProxyOfAPortSurvivesTheListenerBeingReopened(t *testing.T) {
	serverMode(t)
	port := openUDP(t, "udp")
	upstream := startEchoUpstream(t)
	udpproxy.ProxyUDPUpstream(port, upstream.addr, 0, 0)
	if err, msg := listeners.AddOrUpdateListener(&listeners.Listener{Port: port, Protocol: "udp", Open: true}); err != nil {
		t.Fatalf("update: %v %s", err, msg)
	}
	if got, err := echoedRaw(t, port, []byte("x")); err != nil || string(got) != "echo:x" {
		t.Errorf("got %q (%v), want the answer of the upstream", got, err)
	}
}

func TestHandleDatagramEchoesWhenThePortHasNoProxy(t *testing.T) {
	setup()
	client := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}
	var got []byte
	HandleDatagram(freeUDPPort(t), client, []byte("as is"), func(b []byte) error {
		got = append([]byte(nil), b...)
		return nil
	})
	if _, payload, ok := splitHead(got); !ok || string(payload) != "as is" {
		t.Errorf("replied %q, want the packet as it is after the Goto headers", got)
	}
}

func TestHandleDatagramToleratesAReplyThatFails(t *testing.T) {
	setup()
	client := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}
	called := false
	HandleDatagram(freeUDPPort(t), client, []byte("x"), func([]byte) error {
		called = true
		return fmt.Errorf("closed")
	})
	if !called {
		t.Error("the packet was not replied to")
	}
}

func TestServeNeedsASocket(t *testing.T) {
	if stop, err := Serve(listeners.UDPServeConfig{Port: 1}); err == nil || stop != nil {
		t.Errorf("Serve without a socket = %v, %v, want an error", stop != nil, err)
	}
}

func TestUDPSListenerIsServedWithTheSecureServerAndItsCertsAndStoppedOnClose(t *testing.T) {
	serverMode(t)
	var served listeners.UDPServeConfig
	var stops atomic.Int32
	RegisterSecureServer(func(cfg listeners.UDPServeConfig) (func(), error) {
		served = cfg
		return func() { stops.Add(1) }, nil
	})
	t.Cleanup(func() { RegisterSecureServer(nil) })

	port := openUDP(t, "udps")
	if !served.Secure || served.Port != port || served.Conn == nil {
		t.Fatalf("served = %+v, want a secure config for port %d with a socket", served, port)
	}
	if served.TLSConfig == nil || len(served.TLSConfig.Certificates) == 0 {
		t.Errorf("TLS config = %+v, want the generated cert of the listener", served.TLSConfig)
	}
	if l := listeners.GetListenerForPort(port); l == nil || !l.Open || !l.UDPServed() {
		t.Fatalf("listener = %+v, want one that is open and served", l)
	}

	rr := callWithBody("POST", fmt.Sprintf("/server/listeners/%d/close", port), "")
	if rr.Code != http.StatusOK {
		t.Fatalf("close = %d %q", rr.Code, rr.Body.String())
	}
	if stops.Load() != 1 {
		t.Errorf("the secure server was stopped %d times, want once", stops.Load())
	}
	if !portIsFree(port) {
		t.Error("the closed port is still bound")
	}
}

func TestUDPSListenerReportsWhatItIs(t *testing.T) {
	serverMode(t)
	RegisterSecureServer(func(listeners.UDPServeConfig) (func(), error) { return func() {}, nil })
	t.Cleanup(func() { RegisterSecureServer(nil) })
	port := openUDP(t, "udps")
	l := listeners.GetListenerForPort(port)
	if l == nil || !l.IsUDP || !l.TLS || l.L8Proto != "udps" || l.Protocol != "udps" {
		t.Errorf("listener = %+v, want a UDP listener of protocol udps with TLS", l)
	}
	plain := listeners.GetListenerForPort(openUDP(t, "udp"))
	if plain == nil || !plain.IsUDP || plain.TLS || plain.L8Proto != "udp" {
		t.Errorf("listener = %+v, want a plain UDP listener without TLS", plain)
	}
}

func TestSecureServerThatFailsLeavesThePortFree(t *testing.T) {
	serverMode(t)
	RegisterSecureServer(func(listeners.UDPServeConfig) (func(), error) { return nil, fmt.Errorf("no cipher suites") })
	t.Cleanup(func() { RegisterSecureServer(nil) })
	port := freeUDPPort(t)
	forget(t, port)
	_, msg := listeners.AddOrUpdateListener(&listeners.Listener{Port: port, Protocol: "udps", Open: true})
	if !strings.Contains(msg, "failed to open") {
		t.Errorf("msg = %q, want one that says that it failed to open", msg)
	}
	if !portIsFree(port) {
		t.Error("the port is bound after the secure server failed")
	}
}
