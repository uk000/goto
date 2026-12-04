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

package httpproxy

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"goto/pkg/constants"
)

// deadURL is the URL of an upstream that nothing listens on, so a call to it fails to connect.
func deadURL(t *testing.T) string {
	t.Helper()
	s := httptest.NewServer(http.NotFoundHandler())
	url := s.URL
	s.Close()
	return url
}

// upstreamStatusHeader is the first value of the upstream status header of the response, which is what a caller that
// reads the header gets.
func upstreamStatusHeader(rr *httptest.ResponseRecorder) string {
	return rr.Header().Get(constants.HeaderGotoProxyUpstreamStatus)
}

// An upstream that was called and could not be reached is a 503, and the proxy still tells what the call went through.
func TestProxyAnswers503WhenTheUpstreamCallFails(t *testing.T) {
	e := newEnv(t)
	e.addTarget("t", "/", deadURL(t))
	s := e.get("/foo")
	expectProxied(t, s, http.StatusServiceUnavailable)
	if got := upstreamStatusHeader(s.rr); got != `{"t":{"ep1":503}}` {
		t.Errorf("%s = %q, want the failed call as 503", constants.HeaderGotoProxyUpstreamStatus, got)
	}
	if got := results(t, s.rr)["t"]["ep1"]; len(got) != 1 || got[0].StatusCode != 0 || got[0].Status == "" {
		t.Errorf("results = %+v, want the result of the call, with the error that failed it", got)
	}
}

// With no upstream that could be called, there is nothing to tell the status of, and the proxy answers 502.
func TestProxyAnswers502WhenNoUpstreamIsCalled(t *testing.T) {
	e := newEnv(t)
	up := newUpstream(t, 200, "ok")
	e.addTargetSpec(fmt.Sprintf(`{"name":"t","enabled":true,"endpoints":{"ep1":{"url":%q,"protocol":"tcp"}},`+
		`"triggers":{"t1":{"matchAny":[{"uriPrefix":"/"}],"endpoints":["ep1"]}}}`, up.URL))
	s := e.get("/foo")
	expectProxied(t, s, http.StatusBadGateway)
	if !strings.Contains(s.rr.Body.String(), "No Response") {
		t.Errorf("body = %q, want the proxy to report that there was no response", s.rr.Body.String())
	}
	if got := upstreamStatusHeader(s.rr); got != "" {
		t.Errorf("%s = %q, want none as no upstream was called", constants.HeaderGotoProxyUpstreamStatus, got)
	}
	if up.hits() != 0 {
		t.Errorf("upstream got %d requests, want none", up.hits())
	}
}

// A request that reaches the proxy handler with no target to send it to is not left to be answered with an empty 200.
func TestProxyAnswers502WhenThereIsNoTargetToCall(t *testing.T) {
	e := newEnv(t)
	rr := httptest.NewRecorder()
	ProxyRequest(rr, e.newRequest("GET", "/foo", nil))
	if rr.Code != http.StatusBadGateway {
		t.Errorf("proxy status = %d, want %d: %s", rr.Code, http.StatusBadGateway, rr.Body.String())
	}
}

// The header has the status of every upstream, whether it answered or not.
func TestProxyUpstreamStatusHeaderHasEveryUpstream(t *testing.T) {
	e := newEnv(t)
	up1 := newUpstream(t, 201, "one")
	up3 := newUpstream(t, 404, "three")
	e.addTarget("t", "/", up1.URL, deadURL(t), up3.URL)
	s := e.get("/foo")
	if !s.proxied {
		t.Fatal("request was not proxied")
	}
	if got := upstreamStatusHeader(s.rr); got != `{"t":{"ep1":201,"ep2":503,"ep3":404}}` {
		t.Errorf("%s = %q, want the status of each upstream", constants.HeaderGotoProxyUpstreamStatus, got)
	}
	// The upstreams answer concurrently, and the failure is what the proxy answers with whichever answers last.
	if s.rr.Code != http.StatusServiceUnavailable {
		t.Errorf("proxy status = %d, want the 503 of the upstream that failed", s.rr.Code)
	}
}

// The statuses of the upstreams of different targets are all in the header.
func TestProxyUpstreamStatusHeaderHasEveryTarget(t *testing.T) {
	e := newEnv(t)
	up := newUpstream(t, 200, "ok")
	e.addTarget("a", "/", up.URL)
	e.addTarget("b", "/", deadURL(t))
	s := e.get("/foo")
	if got := upstreamStatusHeader(s.rr); got != `{"a":{"ep1":200},"b":{"ep1":503}}` {
		t.Errorf("%s = %q, want the status of the upstream of each target", constants.HeaderGotoProxyUpstreamStatus, got)
	}
}

// An upstream that is called several times has the status of each call in the header, and the proxy answers with the
// worst of them.
func TestProxyUpstreamStatusHeaderHasEveryCallOfAnUpstream(t *testing.T) {
	e := newEnv(t)
	statuses := []int{200, 500, 404}
	var calls atomic.Int32
	up := newUpstreamFunc(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(statuses[int(calls.Add(1))-1])
	})
	e.addTargetSpec(fmt.Sprintf(`{"name":"t","enabled":true,"endpoints":{"ep":{"url":%q,"requestCount":3}},`+
		`"triggers":{"t1":{"matchAny":[{"uriPrefix":"/"}],"endpoints":["ep"]}}}`, up.URL))
	s := e.get("/foo")
	expectProxied(t, s, 500)
	if got := upstreamStatusHeader(s.rr); got != `{"t":{"ep":[200,500,404]}}` {
		t.Errorf("%s = %q, want the status of each call", constants.HeaderGotoProxyUpstreamStatus, got)
	}
}

// A mapping of the upstream statuses is what the proxy answers with, but the header tells what the upstreams did.
func TestProxyStatusMappingAppliesToAFailedCall(t *testing.T) {
	e := newEnv(t)
	e.proxy.ProxyResponses = []*ProxyResponse{{UpResponseRange: []int{0, 0}, ProxyResponse: http.StatusGatewayTimeout}}
	e.addTarget("t", "/", deadURL(t))
	s := e.get("/foo")
	expectProxied(t, s, http.StatusGatewayTimeout)
	if got := upstreamStatusHeader(s.rr); got != `{"t":{"ep1":503}}` {
		t.Errorf("%s = %q, want the failed call as 503", constants.HeaderGotoProxyUpstreamStatus, got)
	}
}

// When the upstream is a proxy too, the statuses that it reports are additional values of the header, after the ones
// of this proxy, which is what a caller that reads the first value gets.
func TestProxyUpstreamStatusHeaderOfAnUpstreamProxyComesAfterTheOwn(t *testing.T) {
	e := newEnv(t)
	up := newUpstreamFunc(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(constants.HeaderGotoProxyUpstreamStatus, `{"behind":{"ep":200}}`)
		w.WriteHeader(200)
	})
	e.addTarget("t", "/", up.URL)
	s := e.get("/foo")
	expectProxied(t, s, 200)
	values := s.rr.Header().Values(constants.HeaderGotoProxyUpstreamStatus)
	if len(values) != 2 || values[0] != `{"t":{"ep1":200}}` || !strings.Contains(values[1], "behind") {
		t.Errorf("%s = %q, want the statuses of this proxy first, then the ones of the upstream proxy", constants.HeaderGotoProxyUpstreamStatus, values)
	}
}
