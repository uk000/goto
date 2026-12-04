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

package udpproxy

import (
	"net"
	"testing"
	"time"
)

// proxyOfPort registers a proxy for a port that no listener has, and forgets it when the test is over.
func proxyOfPort(t *testing.T) (int, *UDPProxy) {
	t.Helper()
	setup()
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	port := c.LocalAddr().(*net.UDPAddr).Port
	c.Close()
	p := getUDPProxyForPort(port)
	t.Cleanup(func() {
		proxyLock.Lock()
		delete(udpProxyByPort, port)
		proxyLock.Unlock()
		// the packets that are in flight are over once all the slots for them can be taken
		for i := 0; i < cap(p.inFlight); i++ {
			p.inFlight <- struct{}{}
		}
	})
	return port, p
}

func TestHandlePacketLeavesThePacketToTheServerWhenThePortHasNoProxy(t *testing.T) {
	setup()
	client := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}
	if HandlePacket(1, client, []byte("x"), func([]byte) error { return nil }) {
		t.Error("a port without a proxy had its packet handled")
	}
}

func TestHandlePacketLeavesThePacketToTheServerWhenNoUpstreamIsRunning(t *testing.T) {
	port, p := proxyOfPort(t)
	srv := startUDPServer(t, "up:")
	client := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}
	reply := func([]byte) error { return nil }
	if HandlePacket(port, client, []byte("x"), reply) {
		t.Error("a proxy without upstreams had a packet handled")
	}
	if err := p.startUpstream("n", srv.Addr(), nil, 0, 0); err != nil {
		t.Fatal(err)
	}
	StopUDPUpstream(port, srv.Addr())
	if HandlePacket(port, client, []byte("x"), reply) {
		t.Error("a proxy whose upstream was stopped had a packet handled")
	}
	if n := srv.received.Load(); n != 0 {
		t.Errorf("the upstream got %d packets, want none", n)
	}
}

func TestHandlePacketProxiesThePacketAndGivesTheAnswerToTheReply(t *testing.T) {
	port, p := proxyOfPort(t)
	srv := startUDPServer(t, "up:")
	if err := p.startUpstream("n", srv.Addr(), nil, 0, 0); err != nil {
		t.Fatal(err)
	}
	if p.conn != nil {
		t.Fatal("a proxy that is handed its packets reads a socket of its own")
	}
	client := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}
	answers := make(chan []byte, 1)
	buff := []byte("question")
	if !HandlePacket(port, client, buff, func(b []byte) error {
		answers <- append([]byte(nil), b...)
		return nil
	}) {
		t.Fatal("the packet of a port with a running upstream was not handled")
	}
	// the buffer of the server is read into again as soon as the packet is handed over
	copy(buff, "XXXXXXXX")
	select {
	case a := <-answers:
		if string(a) != "up:question" {
			t.Errorf("answer = %q, want the one of the upstream to the packet as it was sent", a)
		}
	case <-time.After(waitTimeout):
		t.Fatal("no answer was given to the reply")
	}
	if got := srv.got(); len(got) != 1 || string(got[0]) != "question" {
		t.Errorf("the upstream got %q, want the packet as it was sent", got)
	}
}
