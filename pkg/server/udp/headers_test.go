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
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/dtls/v3"
	"github.com/quic-go/quic-go"

	"goto/pkg/constants"
	"goto/pkg/global"
	udpproxy "goto/pkg/proxy/udp"
	"goto/pkg/server/listeners"
)

// timeLayout is the layout of the times in the headers, which are the String of a time in UTC.
const timeLayout = "2006-01-02 15:04:05.999999999 -0700 MST"

// plainHeaders are the headers that the echo of a plain UDP port has, which are the identity ones that an HTTP response of
// the server has and that a UDP response can have.
var plainHeaders = []string{
	constants.HeaderViaGoto, constants.HeaderGotoRemoteAddress, constants.HeaderGotoPort, constants.HeaderGotoMTLS,
	constants.HeaderGotoTLS, constants.HeaderGotoHost, constants.HeaderGotoProtocol, constants.HeaderGotoResponseStatus,
	constants.HeaderGotoInAt, constants.HeaderGotoOutAt, constants.HeaderGotoTook,
}

// secureHeaders are the headers that the echo of a udps port has: the ones of a plain port, and the ones that TLS adds.
var secureHeaders = append([]string{constants.HeaderGotoSNI, constants.HeaderGotoClientCert, constants.HeaderGotoServerCert}, plainHeaders...)

// splitHead splits what an echo has into its Goto headers and the payload that follows them. It tells false if there is no
// head, which is what the answers of the proxy are, and gives the whole of it as the payload then.
func splitHead(b []byte) (map[string]string, []byte, bool) {
	if !bytes.HasPrefix(b, []byte(constants.HeaderViaGoto+": ")) {
		return nil, b, false
	}
	end := bytes.Index(b, []byte("\r\n\r\n"))
	if end < 0 {
		return nil, b, false
	}
	headers := map[string]string{}
	for _, line := range strings.Split(string(b[:end]), "\r\n") {
		name, value, ok := strings.Cut(line, ": ")
		if !ok {
			return nil, b, false
		}
		headers[name] = value
	}
	return headers, b[end+4:], true
}

// stripHead gives the payload of an echo, without the head that it has before it.
func stripHead(b []byte) []byte {
	_, payload, _ := splitHead(b)
	return payload
}

// wantRemote checks that the address that the server saw the client at is the address that the client sent from, which
// can be told by its port: the client may not be bound to the address that the server saw it at.
func wantRemote(t *testing.T, got string, from net.Addr) {
	t.Helper()
	host, port, err := net.SplitHostPort(got)
	_, fromPort, _ := net.SplitHostPort(from.String())
	if err != nil || port != fromPort || !net.ParseIP(host).IsLoopback() {
		t.Errorf("%s = %q, want the loopback address of the port %s", constants.HeaderGotoRemoteAddress, got, fromPort)
	}
}

// headerNames gives the names of the headers, in order.
func headerNames(headers map[string]string) []string {
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// wantHeaders checks that the headers are the ones that are wanted, and no others.
func wantHeaders(t *testing.T, headers map[string]string, want []string) {
	t.Helper()
	want = append([]string(nil), want...)
	sort.Strings(want)
	if got := headerNames(headers); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("headers = %v, want %v", got, want)
	}
}

// wantTimes checks that the times of the headers are the ones of an exchange that just happened.
func wantTimes(t *testing.T, headers map[string]string) {
	t.Helper()
	in, err := time.Parse(timeLayout, headers[constants.HeaderGotoInAt])
	if err != nil {
		t.Errorf("%s = %q: %v", constants.HeaderGotoInAt, headers[constants.HeaderGotoInAt], err)
		return
	}
	out, err := time.Parse(timeLayout, headers[constants.HeaderGotoOutAt])
	if err != nil {
		t.Errorf("%s = %q: %v", constants.HeaderGotoOutAt, headers[constants.HeaderGotoOutAt], err)
		return
	}
	took, err := time.ParseDuration(headers[constants.HeaderGotoTook])
	if err != nil {
		t.Errorf("%s = %q: %v", constants.HeaderGotoTook, headers[constants.HeaderGotoTook], err)
		return
	}
	// the wall clock that the times are told by is coarser than the clock that the time taken is measured by
	if drift := took - out.Sub(in); out.Before(in) || took < 0 || drift > time.Millisecond || drift < -time.Millisecond {
		t.Errorf("in = %s, out = %s, took = %s: want the time between in and out", in, out, took)
	}
	if age := time.Since(out); age < 0 || age > 10*time.Second {
		t.Errorf("out = %s, want a time that is just gone", out)
	}
}

func TestUDPEchoHasTheGotoHeadersBeforeThePayload(t *testing.T) {
	serverMode(t)
	port := freeUDPPort(t)
	forget(t, port)
	if err, msg := listeners.AddOrUpdateListener(&listeners.Listener{Port: port, Protocol: "udp", Label: "my-udp", Open: true}); err != nil {
		t.Fatalf("cannot add the listener: %v %s", err, msg)
	}
	payload := []byte("hello\r\n\r\nthis looks like the end of a head")
	got, from, err := echoedRawWithin(t, port, payload, 2*time.Second)
	if err != nil {
		t.Fatalf("no echo: %v", err)
	}
	headers, echo, ok := splitHead(got)
	if !ok {
		t.Fatalf("echo = %q, want the Goto headers before the payload", got)
	}
	if !bytes.Equal(echo, payload) {
		t.Errorf("payload = %q, want the %q that was sent, as it was sent", echo, payload)
	}
	wantHeaders(t, headers, plainHeaders)
	wantTimes(t, headers)
	for name, want := range map[string]string{
		constants.HeaderViaGoto:            "my-udp(UDP)",
		constants.HeaderGotoRemoteAddress:  from.String(),
		constants.HeaderGotoPort:           strconv.Itoa(port),
		constants.HeaderGotoMTLS:           "false",
		constants.HeaderGotoTLS:            "false",
		constants.HeaderGotoHost:           global.Self.HostLabel,
		constants.HeaderGotoProtocol:       "UDP",
		constants.HeaderGotoResponseStatus: "200",
	} {
		if headers[name] != want {
			t.Errorf("%s = %q, want %q", name, headers[name], want)
		}
	}
	if !bytes.HasPrefix(got, []byte(constants.HeaderViaGoto+": ")) {
		t.Errorf("echo = %q, want it to begin with %s, as the head of an HTTP response does", got, constants.HeaderViaGoto)
	}
}

// The listener is locked while it waits for the server to stop, so the server must not need the listener to make the headers.
func TestUDPListenerClosesWhileItIsBeingEchoedTo(t *testing.T) {
	serverMode(t)
	port := openUDP(t, "udp")
	stop := make(chan struct{})
	var clients sync.WaitGroup
	for i := 0; i < 8; i++ {
		clients.Add(1)
		go func() {
			defer clients.Done()
			c, err := net.DialUDP("udp", nil, loopback(port))
			if err != nil {
				return
			}
			defer c.Close()
			for {
				select {
				case <-stop:
					return
				default:
					c.Write([]byte("busy"))
				}
			}
		}()
	}
	time.Sleep(100 * time.Millisecond)
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		callWithBody("POST", fmt.Sprintf("/server/listeners/%d/close", port), "")
	}()
	select {
	case <-closed:
	case <-time.After(secureWait):
		t.Fatal("closing the listener did not finish while clients were being echoed to")
	}
	close(stop)
	clients.Wait()
	if !portIsFree(port) {
		t.Error("the closed port is still bound")
	}
}

func TestUDPEchoHeadIsLinesThatEndInCRLFAndABlankLine(t *testing.T) {
	head := string(plainIdentity(8080, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1234}).head(time.Now()))
	if !strings.HasSuffix(head, "\r\n\r\n") {
		t.Errorf("head = %q, want it to end with a blank line", head)
	}
	if strings.Contains(strings.ReplaceAll(head, "\r\n", ""), "\n") {
		t.Errorf("head = %q, want every line to end in CRLF", head)
	}
	lines := strings.Split(strings.TrimSuffix(head, "\r\n\r\n"), "\r\n")
	if len(lines) != len(plainHeaders) {
		t.Fatalf("head has %d lines, want %d: %q", len(lines), len(plainHeaders), head)
	}
	for i, line := range lines {
		if name, _, ok := strings.Cut(line, ": "); !ok || name != plainHeaders[i] {
			t.Errorf("line %d = %q, want a %s header", i, line, plainHeaders[i])
		}
	}
}

func TestUDPEchoHeadTakesNothingFromTheClientThatBreaksIt(t *testing.T) {
	id := secureIdentity(listeners.UDPServeConfig{Port: 8080}, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1234},
		protocolDTLS, "a.test\r\nGoto-Injected: yes", "", nil)
	headers, _, ok := splitHead(append(id.head(time.Now()), "payload"...))
	if !ok {
		t.Fatal("the head is broken by a server name that has a line break")
	}
	if _, found := headers["Goto-Injected"]; found {
		t.Error("a server name that has a line break added a header")
	}
	if !strings.Contains(headers[constants.HeaderGotoSNI], "Goto-Injected") {
		t.Errorf("%s = %q, want the server name on one line", constants.HeaderGotoSNI, headers[constants.HeaderGotoSNI])
	}
}

func TestUDPEchoViaGotoIsTheLabelOfThePortWhenThereIsNoListener(t *testing.T) {
	setup()
	port := freeUDPPort(t)
	label := listeners.GetListenerLabelForPort(port)
	h := plainIdentity(port, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}).headers(time.Now(), time.Now())
	if h[0].name != constants.HeaderViaGoto || h[0].value != label+"(UDP)" {
		t.Errorf("first header = %+v, want %s: %s(UDP)", h[0], constants.HeaderViaGoto, label)
	}
}

func TestEchoWithoutTheHeadWhenItDoesNotFit(t *testing.T) {
	setup()
	const limit = 1000
	var sent [][]byte
	reply := func(b []byte) error {
		if len(b) > limit {
			return errors.New("message too long")
		}
		sent = append(sent, append([]byte(nil), b...))
		return nil
	}
	client := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}
	port := freeUDPPort(t)

	small := bytes.Repeat([]byte("s"), 10)
	HandleDatagram(port, client, small, reply)
	if len(sent) != 1 {
		t.Fatalf("sent %d packets for a small one, want 1", len(sent))
	}
	if _, payload, ok := splitHead(sent[0]); !ok || !bytes.Equal(payload, small) {
		t.Errorf("a small packet was echoed as %q, want it after the headers", sent[0])
	}

	sent = nil
	large := bytes.Repeat([]byte("L"), limit-10)
	HandleDatagram(port, client, large, reply)
	if len(sent) != 1 || !bytes.Equal(sent[0], large) {
		t.Errorf("a packet that has no room for the headers was echoed as %d packets %v, want it once, as it is", len(sent), sent)
	}

	sent = nil
	tooLarge := bytes.Repeat([]byte("X"), limit+10)
	HandleDatagram(port, client, tooLarge, reply)
	if len(sent) != 0 {
		t.Errorf("a packet that can't be sent at all was echoed as %v", sent)
	}
}

func TestUDPSDTLSEchoHasTheGotoHeadersOfTheSession(t *testing.T) {
	port := openSecure(t, "")
	conn, err := dialDTLS(t, port, dtls.WithServerName("dtls.example.test"))
	if err != nil {
		t.Fatalf("DTLS handshake: %v", err)
	}
	for _, msg := range [][]byte{[]byte("first"), []byte("second")} {
		got, err := dtlsEchoRaw(conn, msg)
		if err != nil {
			t.Fatalf("no echo: %v", err)
		}
		headers, payload, ok := splitHead(got)
		if !ok || !bytes.Equal(payload, msg) {
			t.Fatalf("echo = %q, want the Goto headers before %q", got, msg)
		}
		wantHeaders(t, headers, secureHeaders)
		wantTimes(t, headers)
		wantRemote(t, headers[constants.HeaderGotoRemoteAddress], conn.LocalAddr())
		label := listeners.GetListenerLabelForPort(port)
		for name, want := range map[string]string{
			constants.HeaderViaGoto:      label + "(DTLS)",
			constants.HeaderGotoPort:     strconv.Itoa(port),
			constants.HeaderGotoMTLS:     "false",
			constants.HeaderGotoTLS:      "true",
			constants.HeaderGotoSNI:      "dtls.example.test",
			constants.HeaderGotoProtocol: "DTLS",
		} {
			if headers[name] != want {
				t.Errorf("%s = %q, want %q", name, headers[name], want)
			}
		}
		if !strings.Contains(headers[constants.HeaderGotoClientCert], "RemoteAddr: "+headers[constants.HeaderGotoRemoteAddress]) ||
			!strings.Contains(headers[constants.HeaderGotoClientCert], "SNI: dtls.example.test") {
			t.Errorf("%s = %q, want what the handshake found out about the client", constants.HeaderGotoClientCert, headers[constants.HeaderGotoClientCert])
		}
		if headers[constants.HeaderGotoServerCert] == "" {
			t.Errorf("%s is empty, want the summary of the cert of the listener", constants.HeaderGotoServerCert)
		}
	}
}

func TestUDPSDTLSEchoTellsAboutTheCertOfTheClient(t *testing.T) {
	port := openSecure(t, `,"mTLS":true`)
	cert := clientCert(t)
	conn, err := dialDTLS(t, port, dtls.WithCertificates(cert))
	if err != nil {
		t.Fatalf("DTLS handshake: %v", err)
	}
	got, err := dtlsEchoRaw(conn, []byte("hi"))
	if err != nil {
		t.Fatalf("no echo: %v", err)
	}
	headers, _, ok := splitHead(got)
	if !ok {
		t.Fatalf("echo = %q, want the Goto headers", got)
	}
	if headers[constants.HeaderGotoMTLS] != "true" || headers[constants.HeaderGotoTLS] != "true" {
		t.Errorf("mTLS = %q, TLS = %q, want both to be true", headers[constants.HeaderGotoMTLS], headers[constants.HeaderGotoTLS])
	}
	if !strings.Contains(headers[constants.HeaderGotoClientCert], "udp.client") {
		t.Errorf("%s = %q, want the subject of the cert of the client", constants.HeaderGotoClientCert, headers[constants.HeaderGotoClientCert])
	}
}

func TestUDPSQUICDatagramEchoHasTheGotoHeaders(t *testing.T) {
	port := openSecure(t, "")
	conn, err := dialQUICNamed(t, port, "quic.example.test", nil, "echo")
	if err != nil {
		t.Fatalf("QUIC handshake: %v", err)
	}
	got, err := quicDatagramEchoRaw(conn, []byte("a datagram"))
	if err != nil {
		t.Fatalf("no echo: %v", err)
	}
	headers, payload, ok := splitHead(got)
	if !ok || string(payload) != "a datagram" {
		t.Fatalf("echo = %q, want the Goto headers before the datagram", got)
	}
	wantHeaders(t, headers, secureHeaders)
	wantTimes(t, headers)
	wantRemote(t, headers[constants.HeaderGotoRemoteAddress], conn.LocalAddr())
	label := listeners.GetListenerLabelForPort(port)
	for name, want := range map[string]string{
		constants.HeaderViaGoto:      label + "(QUIC)",
		constants.HeaderGotoPort:     strconv.Itoa(port),
		constants.HeaderGotoTLS:      "true",
		constants.HeaderGotoSNI:      "quic.example.test",
		constants.HeaderGotoProtocol: "QUIC",
	} {
		if headers[name] != want {
			t.Errorf("%s = %q, want %q", name, headers[name], want)
		}
	}
	if !strings.Contains(headers[constants.HeaderGotoClientCert], "NegotiatedALPN: echo") {
		t.Errorf("%s = %q, want the ALPN that was negotiated", constants.HeaderGotoClientCert, headers[constants.HeaderGotoClientCert])
	}
}

func TestUDPSQUICDatagramThatLeavesNoRoomForTheHeadersIsEchoedWithoutThem(t *testing.T) {
	port := openSecure(t, "")
	conn, err := dialQUIC(t, port, nil, "echo")
	if err != nil {
		t.Fatalf("QUIC handshake: %v", err)
	}
	msg := bytes.Repeat([]byte("d"), 1100)
	got, err := quicDatagramEchoRaw(conn, msg)
	var tooLarge *quic.DatagramTooLargeError
	if errors.As(err, &tooLarge) {
		t.Skipf("the connection can't send a datagram of %d bytes: %v", len(msg), err)
	}
	if err != nil || !bytes.Equal(got, msg) {
		t.Errorf("got %d bytes (%v), want the %d bytes that were sent, as they were", len(got), err, len(msg))
	}
}

func TestUDPSQUICStreamEchoBeginsWithTheGotoHeadersOnce(t *testing.T) {
	port := openSecure(t, `,"mTLS":true`)
	cert := clientCert(t)
	conn, err := dialQUICNamed(t, port, "stream.example.test", &cert, "echo")
	if err != nil {
		t.Fatalf("QUIC handshake: %v", err)
	}
	msg := bytes.Repeat([]byte("0123456789\r\n\r\n"), 3000)
	for i := 0; i < 2; i++ {
		got, err := quicStreamEchoRaw(conn, msg)
		if err != nil {
			t.Fatalf("stream %d: %v", i, err)
		}
		headers, payload, ok := splitHead(got)
		if !ok {
			t.Fatalf("stream %d: echo begins with %q, want the Goto headers", i, got[:min(len(got), 80)])
		}
		if !bytes.Equal(payload, msg) {
			t.Errorf("stream %d: payload is %d bytes, want the %d bytes that were sent, as they were", i, len(payload), len(msg))
		}
		if n := bytes.Count(got, []byte(constants.HeaderViaGoto+": ")); n != 1 {
			t.Errorf("stream %d: has the headers %d times, want once", i, n)
		}
		wantHeaders(t, headers, secureHeaders)
		for name, want := range map[string]string{
			constants.HeaderGotoProtocol: "QUIC",
			constants.HeaderGotoTLS:      "true",
			constants.HeaderGotoMTLS:     "true",
			constants.HeaderGotoSNI:      "stream.example.test",
		} {
			if headers[name] != want {
				t.Errorf("stream %d: %s = %q, want %q", i, name, headers[name], want)
			}
		}
		if !strings.Contains(headers[constants.HeaderGotoClientCert], "udp.client") {
			t.Errorf("stream %d: %s = %q, want the subject of the cert of the client", i, constants.HeaderGotoClientCert, headers[constants.HeaderGotoClientCert])
		}
	}
}

func TestUDPSProxyAnswersHaveNoGotoHeaders(t *testing.T) {
	port := openSecure(t, "")
	upstream := startEchoUpstream(t)
	dconn, err := dialDTLS(t, port)
	if err != nil {
		t.Fatal(err)
	}
	udpproxy.ProxyUDPUpstream(port, upstream.addr, 0, 0)
	got, err := dtlsEchoRaw(dconn, []byte("p"))
	if err != nil || string(got) != "echo:p" {
		t.Errorf("got %q (%v), want the answer of the upstream, as it is", got, err)
	}
	if _, _, ok := splitHead(got); ok {
		t.Errorf("answer of the proxy = %q, want no Goto headers", got)
	}
}

func TestHeadersHaveWhatTheListenerWasOpenedWith(t *testing.T) {
	setup()
	id := secureIdentity(listeners.UDPServeConfig{Port: 8080, MTLS: true, ServerCert: "server summary"},
		&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9}, protocolQUIC, "sni.test", "echo", nil)
	headers := map[string]string{}
	for _, h := range id.headers(time.Now(), time.Now()) {
		headers[h.name] = h.value
	}
	for name, want := range map[string]string{
		constants.HeaderGotoMTLS:       "true",
		constants.HeaderGotoTLS:        "true",
		constants.HeaderGotoServerCert: "server summary",
		constants.HeaderGotoSNI:        "sni.test",
		constants.HeaderGotoPort:       "8080",
	} {
		if headers[name] != want {
			t.Errorf("%s = %q, want %q", name, headers[name], want)
		}
	}
	if !strings.Contains(headers[constants.HeaderGotoClientCert], "RemoteAddr: 127.0.0.1:9") {
		t.Errorf("%s = %q, want the address of the client", constants.HeaderGotoClientCert, headers[constants.HeaderGotoClientCert])
	}
}
