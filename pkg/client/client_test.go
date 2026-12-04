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

package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"goto/pkg/client/results"
	"goto/pkg/constants"
	"goto/pkg/global"
	"goto/pkg/server/middleware"
	"goto/pkg/types"
	"goto/pkg/util"
)

var stubOnce sync.Once

// stubGlobalFuncs is for what the request store asks the server of, and there is no server here.
func stubGlobalFuncs() {
	stubOnce.Do(func() {
		global.Funcs.IsReadinessProbe = func(*http.Request) bool { return false }
		global.Funcs.IsLivenessProbe = func(*http.Request) bool { return false }
		global.Funcs.IsListenerPresent = func(int) bool { return false }
		global.Funcs.IsListenerOpen = func(int) bool { return false }
		global.Funcs.GetListenerID = func(int) string { return "" }
		global.Funcs.GetListenerLabel = func(*http.Request) string { return "" }
		global.Funcs.GetListenerLabelForPort = func(int) string { return "" }
		util.WillTunnel = func(*http.Request, *util.RequestStore) bool { return false }
	})
}

// newCallRequest is the request that asks the client to make calls, the way the server has it.
func newCallRequest(t *testing.T, method, target, body string, headers ...string) (*http.Request, *util.RequestStore) {
	t.Helper()
	stubGlobalFuncs()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r = r.WithContext(context.WithValue(r.Context(), util.CurrentPortKey, 8080))
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	_, r, rs := util.WithRequestStore(r, nil)
	return r, rs
}

var routesOnce sync.Once

// serve makes the request to the router that the middleware package keeps for the /client path.
func serve(t *testing.T, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	routesOnce.Do(func() {
		stubGlobalFuncs()
		Middleware.SetRoutes(nil)
	})
	rr := httptest.NewRecorder()
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		middleware.RootRouters["/client"].ServeHTTP(rr, r)
	}()
	select {
	case p := <-done:
		if p != nil {
			t.Fatalf("%s %s panicked: %v", r.Method, r.URL, p)
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("%s %s did not return in time", r.Method, r.URL)
	}
	return rr
}

// seen is what a request that reached the server looked like.
type seen struct {
	Method string
	Path   string
	Body   string
	Header http.Header
}

// recorder keeps the requests that reached a server.
type recorder struct {
	lock sync.Mutex
	reqs []seen
}

func (rc *recorder) add(r *http.Request, body string) {
	rc.lock.Lock()
	defer rc.lock.Unlock()
	rc.reqs = append(rc.reqs, seen{Method: r.Method, Path: r.URL.Path, Body: body, Header: r.Header.Clone()})
}

func (rc *recorder) all() []seen {
	rc.lock.Lock()
	defer rc.lock.Unlock()
	return append([]seen(nil), rc.reqs...)
}

func newEchoServer(t *testing.T) (*httptest.Server, *recorder) {
	t.Helper()
	rc := &recorder{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rc.add(r, string(b))
		w.Header().Set(constants.HeaderViaGoto, "upstream-goto")
		fmt.Fprintf(w, "echo:%s", b)
	}))
	t.Cleanup(s.Close)
	return s, rc
}

// startUDPEcho is a UDP server that answers every packet with "echo:" and the packet.
func startUDPEcho(t *testing.T) *net.UDPAddr {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			conn.WriteToUDP(append([]byte("echo:"), buf[:n]...), from)
		}
	}()
	return conn.LocalAddr().(*net.UDPAddr)
}

func TestMiddlewareMountsTargetRoutes(t *testing.T) {
	r, _ := newCallRequest(t, "GET", "/client/targets", "")
	if rr := serve(t, r); rr.Code != 200 {
		t.Errorf("targets: status = %d, body: %s", rr.Code, rr.Body.String())
	}
	r, _ = newCallRequest(t, "GET", "/client/results", "")
	if rr := serve(t, r); rr.Code != 200 {
		t.Errorf("results: status = %d, body: %s", rr.Code, rr.Body.String())
	}
}

func TestMiddlewareMountsTheClientsOfTheProtocols(t *testing.T) {
	s, rc := newEchoServer(t)
	for _, path := range []string{"/client/http/invoke", "/client/http/call"} {
		r, _ := newCallRequest(t, "POST", path, fmt.Sprintf(`{"url":%q,"method":"POST","payload":["p"]}`, s.URL), "Accept", "application/json")
		if rr := serve(t, r); rr.Code != 200 || !strings.Contains(rr.Body.String(), "echo:p") {
			t.Errorf("%s: status = %d, body: %s", path, rr.Code, rr.Body.String())
		}
	}
	if got := rc.all(); len(got) != 2 {
		t.Errorf("the http server saw %d requests, want 2", len(got))
	}

	addr := startUDPEcho(t)
	for _, path := range []string{"/client/udp/invoke", "/client/udp/call"} {
		r, _ := newCallRequest(t, "POST", path, fmt.Sprintf(`{"url":%q,"payload":"hello udp"}`, addr.String()), "Accept", "application/json")
		rr := serve(t, r)
		if rr.Code != 200 {
			t.Fatalf("%s: status = %d, body: %s", path, rr.Code, rr.Body.String())
		}
		var out struct {
			Results []struct{ Payload string }
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || len(out.Results) != 1 || !strings.HasSuffix(out.Results[0].Payload, "hello udp") {
			t.Errorf("%s: body = %s (%v)", path, rr.Body.String(), err)
		}
	}
}

// useClientConfig makes the config that Run takes from the command line, and puts back what it found when the test
// is over. What Run leaves in the targets and in the results is taken away then, too.
func useClientConfig(t *testing.T, cfg types.CmdClientConfig) {
	t.Helper()
	prev := global.CmdClientConfig
	global.CmdClientConfig = cfg
	t.Cleanup(func() {
		global.CmdClientConfig = prev
		results.EnableInvocationResults(false)
		r, _ := newCallRequest(t, "POST", "/client/targets/clear", "")
		serve(t, r)
		results.ClearResults()
	})
}

func targetsOf(t *testing.T) map[string]map[string]interface{} {
	t.Helper()
	r, _ := newCallRequest(t, "GET", "/client/targets", "")
	rr := serve(t, r)
	if rr.Code != 200 {
		t.Fatalf("targets: status = %d, body: %s", rr.Code, rr.Body.String())
	}
	targets := map[string]map[string]interface{}{}
	if err := json.Unmarshal(rr.Body.Bytes(), &targets); err != nil {
		t.Fatalf("targets %q: %v", rr.Body.String(), err)
	}
	return targets
}

// summaryOf is what the results say of each target that was invoked, which is the invocation counts by the names.
func summaryOf(t *testing.T) map[string]struct {
	InvocationCount         int
	RetriedInvocationCounts int
	CountsByStatus          map[string]int
} {
	t.Helper()
	summary := map[string]struct {
		InvocationCount         int
		RetriedInvocationCounts int
		CountsByStatus          map[string]int
	}{}
	if err := json.Unmarshal([]byte(results.GetTargetsResultsJSON(false)), &summary); err != nil {
		t.Fatal(err)
	}
	return summary
}

func TestRunInvokesEveryURL(t *testing.T) {
	s, rc := newEchoServer(t)
	useClientConfig(t, types.CmdClientConfig{
		URLs:         []string{s.URL + "/run-a", s.URL + "/run-b"},
		Method:       "POST",
		Payload:      "run-body",
		RequestCount: 2,
		Parallel:     1,
		Headers:      map[string]string{"X-Run": "1"},
	})
	Run()
	perPath := map[string]int{}
	for _, g := range rc.all() {
		perPath[g.Path]++
		if g.Method != "POST" || g.Body != "run-body" || g.Header.Get("X-Run") != "1" || g.Header.Get("From-Goto-Host") == "" {
			t.Errorf("server saw %+v", g)
		}
	}
	if len(perPath) != 2 || perPath["/run-a"] != 2 || perPath["/run-b"] != 2 {
		t.Errorf("calls per path = %v", perPath)
	}
	summary := summaryOf(t)
	for _, name := range []string{s.URL + "/run-a", s.URL + "/run-b"} {
		if got := summary[name]; got.InvocationCount != 2 || got.CountsByStatus["200 OK"] != 2 {
			t.Errorf("results of %s = %+v", name, got)
		}
	}
	if targets := targetsOf(t); len(targets) != 2 || targets[s.URL+"/run-a"] == nil || targets[s.URL+"/run-b"] == nil {
		t.Errorf("targets = %v", targets)
	}
}

func TestRunMakesTheTargetsOfTheConfig(t *testing.T) {
	s, rc := newEchoServer(t)
	useClientConfig(t, types.CmdClientConfig{
		URLs:         []string{s.URL + "/mapped"},
		Protocol:     "HTTP/1.1",
		Method:       "PUT",
		Payload:      "mapped-body",
		Headers:      map[string]string{"X-A": "a"},
		RequestCount: 3,
		Parallel:     2,
		Delay:        "15ms",
		Retries:      1,
		RetryDelay:   "20ms",
		RetryOn:      []int{502, 503},
	})
	Run()
	target := targetsOf(t)[s.URL+"/mapped"]
	if target == nil {
		t.Fatalf("targets = %v", targetsOf(t))
	}
	for field, want := range map[string]interface{}{
		"name": s.URL + "/mapped", "url": s.URL + "/mapped", "protocol": "HTTP/1.1", "method": "PUT", "body": "mapped-body",
		"replicas": float64(2), "requestCount": float64(3), "delay": "15ms", "retries": float64(1), "retryDelay": "20ms",
		"lowerHeaders": true, "autoInvoke": false,
	} {
		if target[field] != want {
			t.Errorf("%s = %v, want %v", field, target[field], want)
		}
	}
	if codes, _ := target["retriableStatusCodes"].([]interface{}); len(codes) != 2 || codes[0] != float64(502) || codes[1] != float64(503) {
		t.Errorf("retriable status codes = %v", target["retriableStatusCodes"])
	}
	if headers, _ := target["headers"].(map[string]interface{}); headers["X-A"] != "a" {
		t.Errorf("headers = %v", target["headers"])
	}
	// the replicas each make the requests that are counted
	if got := len(rc.all()); got != 6 {
		t.Errorf("server saw %d requests, want 6", got)
	}
	if got := summaryOf(t)[s.URL+"/mapped"].InvocationCount; got != 6 {
		t.Errorf("invocation count = %d, want 6", got)
	}
}

func TestRunRetriesOnTheStatusesGiven(t *testing.T) {
	rc := &recorder{}
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rc.add(r, "")
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(200)
	}))
	t.Cleanup(s.Close)
	useClientConfig(t, types.CmdClientConfig{URLs: []string{s.URL + "/flaky"}, RequestCount: 1, Parallel: 1, Retries: 2, RetryDelay: "10ms", RetryOn: []int{503}})
	Run()
	reqs := rc.all()
	if len(reqs) != 2 || reqs[0].Header.Get("Goto-Retry-Count") != "" || reqs[1].Header.Get("Goto-Retry-Count") != "1" {
		t.Fatalf("server saw %+v", reqs)
	}
	got := summaryOf(t)[s.URL+"/flaky"]
	if got.InvocationCount != 1 || got.RetriedInvocationCounts != 1 || got.CountsByStatus["200 OK"] != 1 {
		t.Errorf("results = %+v", got)
	}
}

func TestRunWithoutURLs(t *testing.T) {
	useClientConfig(t, types.CmdClientConfig{RequestCount: 2})
	Run()
	if targets := targetsOf(t); len(targets) != 0 {
		t.Errorf("targets = %v", targets)
	}
	for name, got := range summaryOf(t) {
		if name != "" || got.InvocationCount != 0 {
			t.Errorf("results of %q = %+v", name, got)
		}
	}
}

func TestRunSkipsTargetsThatAreNotValid(t *testing.T) {
	s, rc := newEchoServer(t)
	useClientConfig(t, types.CmdClientConfig{URLs: []string{"", s.URL + "/valid"}, RequestCount: 1, Parallel: 1})
	Run()
	if got := rc.all(); len(got) != 1 || got[0].Path != "/valid" {
		t.Errorf("server saw %+v", got)
	}
	if targets := targetsOf(t); len(targets) != 1 || targets[s.URL+"/valid"] == nil {
		t.Errorf("targets = %v", targets)
	}
}

func TestRunCollectsInvocationResultsWhenVerbose(t *testing.T) {
	s, _ := newEchoServer(t)
	detailed := func() map[string]struct {
		Target  struct{ Name string }
		Results []json.RawMessage
	} {
		out := map[string]struct {
			Target  struct{ Name string }
			Results []json.RawMessage
		}{}
		if err := json.Unmarshal([]byte(results.GetInvocationResultsJSON(false)), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	useClientConfig(t, types.CmdClientConfig{URLs: []string{s.URL + "/quiet"}, RequestCount: 2, Parallel: 1})
	Run()
	// the invocation is reported, but the results of its requests are kept only when that is asked for
	for _, inv := range detailed() {
		if len(inv.Results) != 0 {
			t.Errorf("results of the requests were collected without being asked for: %v", inv.Results)
		}
	}
	useClientConfig(t, types.CmdClientConfig{URLs: []string{s.URL + "/verbose"}, RequestCount: 2, Parallel: 1, Verbose: true})
	Run()
	found := false
	for _, inv := range detailed() {
		if inv.Target.Name == s.URL+"/verbose" {
			found = true
			if len(inv.Results) != 2 {
				t.Errorf("results of the invocation = %d, want 2", len(inv.Results))
			}
		}
	}
	if !found {
		t.Errorf("invocation results = %s", results.GetInvocationResultsJSON(false))
	}
}
