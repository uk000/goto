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

package udpclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"goto/pkg/constants"
	"goto/pkg/global"
	"goto/pkg/server/listeners"
	"goto/pkg/server/middleware"
	serverudp "goto/pkg/server/udp"
	"goto/pkg/util"
)

var setupOnce sync.Once

// setup stubs what the request store asks the server of, and there is no server here, and mounts the routes of the client.
func setup() {
	setupOnce.Do(func() {
		global.Funcs.IsReadinessProbe = func(*http.Request) bool { return false }
		global.Funcs.IsLivenessProbe = func(*http.Request) bool { return false }
		global.Funcs.IsListenerPresent = func(int) bool { return false }
		global.Funcs.IsListenerOpen = func(int) bool { return false }
		global.Funcs.GetListenerID = func(int) string { return "" }
		global.Funcs.GetListenerLabel = func(*http.Request) string { return "" }
		global.Funcs.GetListenerLabelForPort = func(int) string { return "" }
		util.WillTunnel = func(*http.Request, *util.RequestStore) bool { return false }
		Middleware.SetRoutes(middleware.RootPath("/client"))
	})
}

// newCallRequest is the request that asks the client to make calls, the way the server has it.
func newCallRequest(t *testing.T, path, body string, headers ...string) (*http.Request, *util.RequestStore) {
	t.Helper()
	setup()
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r = r.WithContext(context.WithValue(r.Context(), util.CurrentPortKey, 8080))
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	_, r, rs := util.WithRequestStore(r, nil)
	return r, rs
}

// serve makes the request to the router that the middleware package keeps for the /client path.
func serve(t *testing.T, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	middleware.RootRouters["/client"].ServeHTTP(rr, r)
	return rr
}

// invoke asks the API to make the calls of the spec, and gives the response of the API, which is JSON unless the headers
// say otherwise (it is YAML by default).
func invoke(t *testing.T, spec string, headers ...string) (*httptest.ResponseRecorder, *util.RequestStore) {
	t.Helper()
	r, rs := newCallRequest(t, "/client/udp/invoke", spec, append([]string{"Accept", "application/json"}, headers...)...)
	return serve(t, r), rs
}

// invokedWithStatus is invoke for a spec that is expected to be called, and the response to have the status: it gives what
// the calls got.
func invokedWithStatus(t *testing.T, status int, spec string, headers ...string) *CallResults {
	t.Helper()
	rr, _ := invoke(t, spec, headers...)
	if rr.Code != status {
		t.Fatalf("status = %d, want %d, body: %s", rr.Code, status, rr.Body.String())
	}
	out := &CallResults{}
	if err := json.Unmarshal(rr.Body.Bytes(), out); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	if got, want := rr.Header().Get(constants.HeaderGotoUpstreamStatus), util.ToJSONText(out.Statuses()); got != want {
		t.Errorf("%s = %q, want %q", constants.HeaderGotoUpstreamStatus, got, want)
	}
	return out
}

// invoked is invoke for a spec that is expected to be called, and to get a response: it gives what the calls got.
func invoked(t *testing.T, spec string, headers ...string) *CallResults {
	t.Helper()
	return invokedWithStatus(t, http.StatusOK, spec, headers...)
}

// scripted is a UDP server that answers each packet with what its function gives, or with nothing if that is nil.
type scripted struct {
	addr    *net.UDPAddr
	lock    sync.Mutex
	packets [][]byte
}

func (s *scripted) seen() [][]byte {
	s.lock.Lock()
	defer s.lock.Unlock()
	return append([][]byte(nil), s.packets...)
}

func startScripted(t *testing.T, answer func(packet []byte) []byte) *scripted {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	s := &scripted{addr: conn.LocalAddr().(*net.UDPAddr)}
	t.Cleanup(func() { conn.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			packet := append([]byte(nil), buf[:n]...)
			s.lock.Lock()
			s.packets = append(s.packets, packet)
			s.lock.Unlock()
			if resp := answer(packet); resp != nil {
				conn.WriteToUDP(resp, from)
			}
		}
	}()
	return s
}

// startGotoUDP is the UDP server of goto on a port of its own, which echoes the packets with its identity headers.
func startGotoUDP(t *testing.T) int {
	t.Helper()
	setup()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	stop, err := serverudp.Serve(listeners.UDPServeConfig{Port: port, Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return port
}

// headLines are the lines of the head that a packet starts with, and the payload that follows it.
func headLines(t *testing.T, packet []byte) ([]string, string) {
	t.Helper()
	head, payload, found := bytes.Cut(packet, []byte("\r\n\r\n"))
	if !found {
		t.Fatalf("packet %q has no end of head", packet)
	}
	return strings.Split(string(head), "\r\n"), string(payload)
}

func useHostLabel(t *testing.T, label string) {
	t.Helper()
	prev := global.Self.HostLabel
	global.Self.HostLabel = label
	t.Cleanup(func() { global.Self.HostLabel = prev })
}

func TestInvokeSendsTheClientHeadAndThePayloadAndReportsTheResponse(t *testing.T) {
	useHostLabel(t, "client-host")
	s := startScripted(t, func([]byte) []byte { return []byte("pong") })
	out := invoked(t, fmt.Sprintf(`{"url":%q,"payload":"ping"}`, s.addr))

	packets := s.seen()
	if len(packets) != 1 {
		t.Fatalf("the server got %d packets, want 1", len(packets))
	}
	lines, payload := headLines(t, packets[0])
	if want := []string{"User-Agent: client-host", "Goto-Client-TLS: false"}; strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Errorf("head = %q, want %q", lines, want)
	}
	if payload != "ping" {
		t.Errorf("payload = %q, want ping", payload)
	}
	if out.URL != s.addr.String() || out.Address != s.addr.String() || len(out.Results) != 1 {
		t.Fatalf("results = %+v", out)
	}
	r := out.Results[0]
	if r.Call != 1 || r.Payload != "pong" || r.Base64 || r.Size != 4 || r.Echoed || r.Headers != nil || r.Error != "" {
		t.Errorf("result = %+v, want a response of 4 bytes, payload pong, with no headers", r)
	}
	if r.RemoteAddr != s.addr.String() || r.LocalAddr == "" || r.Took == "" || r.SentSize != len(packets[0]) {
		t.Errorf("result = %+v, want the addresses, the time taken, and the size of the packet (%d)", r, len(packets[0]))
	}
	if got := r.SentHeaders["User-Agent"]; len(got) != 1 || got[0] != "client-host" {
		t.Errorf("sent headers = %v", r.SentHeaders)
	}
}

func TestInvokeReadsTheIdentityHeadersOfAGotoEcho(t *testing.T) {
	useHostLabel(t, "client-host")
	port := startGotoUDP(t)
	r, rs := newCallRequest(t, "/client/udp/invoke", fmt.Sprintf(`{"url":"udp://127.0.0.1:%d","payload":"hello goto"}`, port), "Accept", "application/json")
	rr := serve(t, r)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", rr.Code, rr.Body.String())
	}
	out := &CallResults{}
	if err := json.Unmarshal(rr.Body.Bytes(), out); err != nil {
		t.Fatal(err)
	}
	if len(out.Results) != 1 {
		t.Fatalf("results = %+v", out)
	}
	res := out.Results[0]
	if res.Error != "" {
		t.Fatalf("error = %s", res.Error)
	}
	for name, want := range map[string]string{
		constants.HeaderGotoPort:           fmt.Sprint(port),
		constants.HeaderGotoProtocol:       "UDP",
		constants.HeaderGotoTLS:            "false",
		constants.HeaderGotoMTLS:           "false",
		constants.HeaderGotoRemoteAddress:  res.LocalAddr,
		constants.HeaderGotoResponseStatus: "200",
	} {
		if got := res.Headers[name]; len(got) != 1 || got[0] != want {
			t.Errorf("%s = %v, want %q", name, got, want)
		}
	}
	for _, name := range []string{constants.HeaderViaGoto, constants.HeaderGotoHost, constants.HeaderGotoInAt, constants.HeaderGotoOutAt, constants.HeaderGotoTook} {
		if len(res.Headers[name]) != 1 || res.Headers[name][0] == "" && name != constants.HeaderGotoHost {
			t.Errorf("%s = %v, want a value", name, res.Headers[name])
		}
	}
	// what the echo has after its headers is the packet that was sent, which has the headers of the client
	if !res.Echoed || !strings.HasPrefix(res.Payload, "User-Agent: client-host\r\n") || !strings.HasSuffix(res.Payload, "\r\n\r\nhello goto") {
		t.Errorf("payload = %q, echoed = %v, want the packet that was sent", res.Payload, res.Echoed)
	}
	if res.Size <= res.SentSize {
		t.Errorf("size = %d, want more than the %d of the packet that was sent, as the headers are before it", res.Size, res.SentSize)
	}
	if via := res.Headers[constants.HeaderViaGoto][0]; len(rs.ViaGotos) != 1 || rs.ViaGotos[0] != via {
		t.Errorf("via gotos of the reply = %v, want [%s]", rs.ViaGotos, via)
	}
}

func TestInvokeHeadersAreAddedForwardedAndRemoved(t *testing.T) {
	useHostLabel(t, "client-host")
	s := startScripted(t, func([]byte) []byte { return []byte("ok") })
	spec := fmt.Sprintf(`{"url":%q,"requestID":true,"headers":{"add":{"X-B":"b","X-A":"a"},"forward":["X-Forward-Me","X-Absent"],"remove":["Goto-Client-TLS"]}}`, s.addr)
	out := invoked(t, spec, "X-Forward-Me", "forwarded")
	lines, payload := headLines(t, s.seen()[0])
	if payload != "" {
		t.Errorf("payload = %q, want none", payload)
	}
	requestID := out.Results[0].RequestID
	want := []string{"User-Agent: client-host", "x-request-id: " + requestID, "X-Forward-Me: forwarded", "X-A: a", "X-B: b"}
	if len(requestID) != 36 || strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Errorf("head = %q, want %q", lines, want)
	}
}

func TestInvokeSendsTheHeadOfAPacketWithoutPayload(t *testing.T) {
	s := startScripted(t, func(p []byte) []byte { return p })
	out := invoked(t, fmt.Sprintf(`{"url":%q}`, s.addr))
	if r := out.Results[0]; !r.Echoed || r.Error != "" {
		t.Errorf("result = %+v, want the packet echoed", r)
	}
}

func TestInvokeMakesEachCallFromASocketOfItsOwn(t *testing.T) {
	s := startScripted(t, func([]byte) []byte { return []byte("ok") })
	out := invoked(t, fmt.Sprintf(`{"url":%q,"count":3,"requestID":true}`, s.addr))
	if len(out.Results) != 3 || len(s.seen()) != 3 {
		t.Fatalf("results = %d, packets seen = %d, want 3", len(out.Results), len(s.seen()))
	}
	locals, ids := map[string]bool{}, map[string]bool{}
	for i, r := range out.Results {
		if r.Call != i+1 || r.Payload != "ok" {
			t.Errorf("result %d = %+v", i, r)
		}
		locals[r.LocalAddr], ids[r.RequestID] = true, true
	}
	if len(locals) != 3 || len(ids) != 3 {
		t.Errorf("local addresses = %v, request ids = %v, want 3 of each", locals, ids)
	}
}

func TestInvokeReportsACallThatGetsNoResponse(t *testing.T) {
	s := startScripted(t, func([]byte) []byte { return nil })
	start := time.Now()
	out := invokedWithStatus(t, http.StatusBadGateway, fmt.Sprintf(`{"url":%q,"count":2,"timeout":"150ms"}`, s.addr))
	if time.Since(start) < 300*time.Millisecond {
		t.Errorf("the calls took %s, want them to wait for the timeout each", time.Since(start))
	}
	if len(out.Results) != 2 {
		t.Fatalf("results = %+v", out)
	}
	for _, r := range out.Results {
		if !strings.Contains(r.Error, "no response in 150ms") || r.Status != http.StatusBadGateway || r.Size != 0 || r.Payload != "" || r.SentSize == 0 {
			t.Errorf("result = %+v, want the timeout as the error", r)
		}
	}
}

func TestInvokeReportsAPortThatRefusesThePacket(t *testing.T) {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	addr := conn.LocalAddr().String()
	conn.Close()
	start := time.Now()
	out := invokedWithStatus(t, http.StatusServiceUnavailable, fmt.Sprintf(`{"url":%q,"timeout":"3s"}`, addr))
	if r := out.Results[0]; r.Status != http.StatusServiceUnavailable || !strings.Contains(r.Error, "refused") || r.Size != 0 {
		t.Errorf("result = %+v, want a refusal for a port that nothing listens on", r)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("the call took %s, want the refusal to end it", time.Since(start))
	}
}

func TestInvokeStatusIsTheWorstOfTheCalls(t *testing.T) {
	for name, tc := range map[string]struct {
		statuses []int
		want     int
	}{
		"all answered":          {[]int{200, 200}, 200},
		"one with no response":  {[]int{200, 502, 200}, 502},
		"one unhealthy":         {[]int{200, 503}, 503},
		"unhealthy and silent":  {[]int{502, 503, 502}, 503},
		"silent and unhealthy ": {[]int{503, 502}, 503},
	} {
		r := &CallResults{}
		for _, status := range tc.statuses {
			r.Results = append(r.Results, &CallResult{Status: status})
		}
		if got := r.Status(); got != tc.want {
			t.Errorf("%s: status = %d, want %d", name, got, tc.want)
		}
	}
}

func TestInvokeGivesAResponseThatIsNotTextAsBase64(t *testing.T) {
	binary := []byte{0xff, 0xfe, 0x00, 0x01, 0x80}
	s := startScripted(t, func([]byte) []byte { return binary })
	r := invoked(t, fmt.Sprintf(`{"url":%q}`, s.addr)).Results[0]
	got, err := base64.StdEncoding.DecodeString(r.Payload)
	if !r.Base64 || err != nil || !bytes.Equal(got, binary) || r.Size != len(binary) {
		t.Errorf("result = %+v, want the payload as base64 of %v", r, binary)
	}
}

func TestInvokeReadsAResponseThatLooksLikeAHeadButIsNotOne(t *testing.T) {
	for name, response := range map[string]string{
		"headers of another server": "Content-Type: text/plain\r\n\r\nbody",
		"no end of head":            "Via-Goto: x\r\nGoto-Port: 1\r\nbody",
		"a line that is no header":  "Via-Goto: x\r\nthis is not a header\r\n\r\nbody",
		"a bad header name":         "Via-Goto: x\r\nBad Name: v\r\n\r\nbody",
	} {
		s := startScripted(t, func([]byte) []byte { return []byte(response) })
		r := invoked(t, fmt.Sprintf(`{"url":%q}`, s.addr)).Results[0]
		if r.Headers != nil || r.Payload != response {
			t.Errorf("%s: result = %+v, want the whole response as the payload", name, r)
		}
	}
}

func TestInvokeReadsTheHeadOfAResponseThatHasOneBeforeAPayloadThatHasAnother(t *testing.T) {
	response := "Via-Goto: a(UDP)\r\nGoto-Port: 7\r\nGoto-Port: 8\r\n\r\nUser-Agent: x\r\n\r\ndata"
	s := startScripted(t, func([]byte) []byte { return []byte(response) })
	r := invoked(t, fmt.Sprintf(`{"url":%q}`, s.addr)).Results[0]
	if got := r.Headers["Goto-Port"]; len(got) != 2 || got[0] != "7" || got[1] != "8" || r.Headers["Via-Goto"][0] != "a(UDP)" {
		t.Errorf("headers = %v", r.Headers)
	}
	if r.Payload != "User-Agent: x\r\n\r\ndata" {
		t.Errorf("payload = %q, want what follows the first blank line", r.Payload)
	}
}

func TestInvokeTakesTheDestinationFromTheURLOrThePort(t *testing.T) {
	s := startScripted(t, func([]byte) []byte { return []byte("ok") })
	port := s.addr.Port
	for name, spec := range map[string]string{
		"host and port":     fmt.Sprintf(`{"url":"127.0.0.1:%d"}`, port),
		"udp scheme":        fmt.Sprintf(`{"url":"udp://127.0.0.1:%d"}`, port),
		"port field":        fmt.Sprintf(`{"url":"127.0.0.1","port":%d}`, port),
		"port of the url":   fmt.Sprintf(`{"url":"127.0.0.1:%d","port":%d}`, port, port),
		"host name":         fmt.Sprintf(`{"url":"localhost:%d"}`, port),
		"trailing slash":    fmt.Sprintf(`{"url":"udp://127.0.0.1:%d/"}`, port),
		"yaml spec":         fmt.Sprintf("url: 127.0.0.1:%d\npayload: y\n", port),
		"scheme in capital": fmt.Sprintf(`{"url":"UDP://127.0.0.1:%d"}`, port),
	} {
		rr, _ := invoke(t, spec)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"payload": "ok"`) {
			t.Errorf("%s: status = %d, body: %s", name, rr.Code, rr.Body.String())
		}
	}
}

func TestInvokeRefusesWhatItCannotSend(t *testing.T) {
	for name, spec := range map[string]string{
		"not a spec":            `[1,2`,
		"no url":                `{"payload":"x"}`,
		"no port":               `{"url":"127.0.0.1"}`,
		"protocol of a udp":     `{"url":"127.0.0.1:5353","protocol":"quic"}`,
		"protocol that is not":  `{"url":"udps://127.0.0.1:5354","protocol":"sctp"}`,
		"stream with dtls":      `{"url":"udps://127.0.0.1:5354","stream":true}`,
		"tls with a udp scheme": `{"url":"udp://127.0.0.1:5353","tls":true}`,
		"noSNI to verify":       `{"url":"udps://localhost:5354","noSNI":true,"verifyTLS":true}`,
		"cert not uploaded":     `{"url":"udps://127.0.0.1:5354","clientCert":"no-such-cert"}`,
		"another scheme":        `{"url":"http://127.0.0.1:80"}`,
		"two ports":             `{"url":"127.0.0.1:5353","port":5354}`,
		"port out of range":     `{"url":"127.0.0.1:70000"}`,
		"port that is no port":  `{"url":"127.0.0.1:abc"}`,
		"a path":                `{"url":"127.0.0.1:5353/path"}`,
		"user":                  `{"url":"user@127.0.0.1:5353"}`,
		"no host":               `{"url":":5353"}`,
		"host that is not":      `{"url":"no-such-host.invalid:5353"}`,
		"negative count":        `{"url":"127.0.0.1:5353","count":-1}`,
		"timeout that is no":    `{"url":"127.0.0.1:5353","timeout":"soon"}`,
		"timeout of nothing":    `{"url":"127.0.0.1:5353","timeout":"0s"}`,
		"negative timeout":      `{"url":"127.0.0.1:5353","timeout":"-1s"}`,
		"header with a break":   `{"url":"127.0.0.1:5353","headers":{"add":{"X-A":"a\r\nX-Injected: yes"}}}`,
		"header name with a :":  `{"url":"127.0.0.1:5353","headers":{"add":{"X-A: b":"a"}}}`,
		"header with no name":   `{"url":"127.0.0.1:5353","headers":{"add":{"":"a"}}}`,
		"packet too large":      fmt.Sprintf(`{"url":"127.0.0.1:5353","payload":%q}`, strings.Repeat("x", 70000)),
		"packet over the limit": fmt.Sprintf(`{"url":"127.0.0.1:5353","payload":%q}`, strings.Repeat("x", maxPayloadSize)),
	} {
		rr, _ := invoke(t, spec)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "[UDP Client]") {
			t.Errorf("%s: status = %d, body: %s, want 400 with the reason", name, rr.Code, rr.Body.String())
		}
	}
}

func TestInvokeStopsWhenAHeaderIsInvalidBeforeSendingAnything(t *testing.T) {
	s := startScripted(t, func([]byte) []byte { return []byte("ok") })
	rr, _ := invoke(t, fmt.Sprintf(`{"url":%q,"count":2,"headers":{"add":{"X-A":"a\nb"}}}`, s.addr))
	if rr.Code != http.StatusBadRequest {
		t.Errorf("status = %d, body: %s", rr.Code, rr.Body.String())
	}
	time.Sleep(50 * time.Millisecond)
	if got := s.seen(); len(got) != 0 {
		t.Errorf("the server got %d packets, want none", len(got))
	}
}

func TestInvokeRepliesWithYAMLWhenItIsAccepted(t *testing.T) {
	s := startScripted(t, func([]byte) []byte { return []byte("ok") })
	spec := fmt.Sprintf(`{"url":%q}`, s.addr)
	// the reply is YAML unless the request asks for JSON, as the reply of the HTTP client is
	r, _ := newCallRequest(t, "/client/udp/invoke", spec)
	rr := serve(t, r)
	if ct := rr.Header().Get("Content-Type"); ct != constants.ContentTypeYAML || !strings.Contains(rr.Body.String(), "payload: ok") || !strings.Contains(rr.Body.String(), "localAddr:") {
		t.Errorf("no Accept: content type = %q, body: %s, want YAML", ct, rr.Body.String())
	}
	for accept, want := range map[string]string{
		"application/yaml":                 constants.ContentTypeYAML,
		"application/json":                 constants.ContentTypeJSON,
		"text/html, application/json;q=.5": constants.ContentTypeJSON,
		"*/*":                              constants.ContentTypeYAML,
	} {
		rr, _ = invoke(t, spec, "Accept", accept)
		if ct := rr.Header().Get("Content-Type"); ct != want {
			t.Errorf("Accept %q: content type = %q, want %q", accept, ct, want)
		}
	}
	rr, _ = invoke(t, spec, "Accept", "application/json")
	if !json.Valid(rr.Body.Bytes()) {
		t.Errorf("body = %s, want JSON", rr.Body.String())
	}
}

func TestInvokeIsServedByTheInvokeAndTheCallPathsForTheMethodsOfTheHTTPClient(t *testing.T) {
	s := startScripted(t, func([]byte) []byte { return []byte("ok") })
	spec := fmt.Sprintf(`{"url":%q}`, s.addr)
	for _, path := range []string{"/client/udp/invoke", "/client/udp/call"} {
		for _, method := range []string{"GET", "POST", "PUT"} {
			r, _ := newCallRequest(t, path, spec)
			r.Method = method
			if rr := serve(t, r); rr.Code != http.StatusOK {
				t.Errorf("%s %s: status = %d, body: %s", method, path, rr.Code, rr.Body.String())
			}
		}
	}
	r, _ := newCallRequest(t, "/client/udp/invoke", spec)
	r.Method = "DELETE"
	if rr := serve(t, r); rr.Code == http.StatusOK {
		t.Errorf("DELETE: status = %d, want it not served", rr.Code)
	}
}
