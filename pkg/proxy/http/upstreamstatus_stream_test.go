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
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"goto/pkg/constants"
	"goto/pkg/util"
)

// proxyServer is a real HTTP server in front of the proxy of the env, which is what the status line, the head and the
// trailers of a response are only told apart by (a recorder keeps whatever is set on the response, whenever it is set).
func (e *env) proxyServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(context.WithValue(r.Context(), util.CurrentPortKey, e.port))
		_, r, _ = util.WithRequestStore(r, nil)
		if ok, router := WillProxyHTTP(r); ok && router != nil {
			util.GetRequestStore(r).IsProxy = true
			router.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// fetched is a response as a client gets it: what the head has, and what the trailers have after the body.
type fetched struct {
	code    int
	head    []string
	trailer []string
	body    string
}

// fetch gets the URL and reads the response to its end, so that the trailers are there.
func fetch(t *testing.T, url string) fetched {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the response of %s: %v", url, err)
	}
	return fetched{
		code:    resp.StatusCode,
		head:    resp.Header.Values(constants.HeaderGotoProxyUpstreamStatus),
		trailer: resp.Trailer.Values(constants.HeaderGotoProxyUpstreamStatus),
		body:    string(body),
	}
}

// newStreamingUpstream is an upstream that answers with the status and then sends its body in pieces, slowly.
func newStreamingUpstream(t *testing.T, code int) *upstream {
	t.Helper()
	return newUpstreamFunc(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		for _, piece := range []string{"piece1 ", "piece2 ", "piece3"} {
			io.WriteString(w, piece)
			w.(http.Flusher).Flush()
			time.Sleep(20 * time.Millisecond)
		}
	})
}

// streamingTarget is a target whose endpoints (ep1, ep2, ...) stream their responses.
func streamingTarget(name string, endpointURLs ...string) string {
	eps := make([]string, len(endpointURLs))
	names := make([]string, len(endpointURLs))
	for i, u := range endpointURLs {
		eps[i] = fmt.Sprintf(`"ep%d":{"url":%q,"stream":true}`, i+1, u)
		names[i] = fmt.Sprintf(`"ep%d"`, i+1)
	}
	return fmt.Sprintf(`{"name":%q,"enabled":true,"endpoints":{%s},"triggers":{"t1":{"matchAny":[{"uriPrefix":"/"}],"endpoints":[%s]}}}`,
		name, strings.Join(eps, ","), strings.Join(names, ","))
}

// ---------------------------------------------------------------------------------------------------------------
// The status of the proxy when several upstreams were called

// The proxy answers with the failure if any upstream failed, whatever answered after it, and with the status of the
// last response only when all of them were a success.
func TestProxyAnswersWithTheWorstStatusOfTheUpstreams(t *testing.T) {
	tests := []struct {
		name  string
		codes []int // 0 is an upstream that can't be reached
		want  []int
	}{
		{"a failed call among successes", []int{200, 0, 200}, []int{503}},
		{"a server error among successes", []int{200, 500, 201}, []int{500}},
		{"a client error among successes", []int{200, 404, 201}, []int{404}},
		{"the highest of several failures", []int{404, 503, 500}, []int{503}},
		{"failed call and server error", []int{0, 500}, []int{503}},
		{"all successes", []int{200, 201, 202}, []int{200, 201, 202}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// The upstreams answer concurrently, so every order of their responses has to give the same status.
			for round := 0; round < 5; round++ {
				e := newEnv(t)
				urls := []string{}
				for _, code := range tc.codes {
					if code == 0 {
						urls = append(urls, deadURL(t))
					} else {
						urls = append(urls, newUpstream(t, code, "x").URL)
					}
				}
				e.addTarget("t", "/", urls...)
				s := e.get("/foo")
				if !s.proxied {
					t.Fatal("request was not proxied")
				}
				found := false
				for _, want := range tc.want {
					found = found || s.rr.Code == want
				}
				if !found {
					t.Fatalf("round %d: proxy status = %d, want one of %v for upstreams %v", round, s.rr.Code, tc.want, tc.codes)
				}
			}
		})
	}
}

// A mapping of the proxy responses is applied to each upstream before the worst is picked.
func TestProxyWorstStatusIsPickedAfterTheMappings(t *testing.T) {
	e := newEnv(t)
	e.proxy.ProxyResponses = []*ProxyResponse{{UpResponseRange: []int{404}, ProxyResponse: 200}}
	e.addTarget("t", "/", newUpstream(t, 404, "x").URL, newUpstream(t, 201, "x").URL)
	if s := e.get("/foo"); s.rr.Code != 200 && s.rr.Code != 201 {
		t.Errorf("proxy status = %d, want a success as the 404 is mapped to 200", s.rr.Code)
	}
}

// ---------------------------------------------------------------------------------------------------------------
// Streaming

// The status line is sent with the first bytes of a stream, so it is the status of the upstream that streams.
func TestStreamingProxyAnswersWithTheStatusOfTheUpstream(t *testing.T) {
	for _, code := range []int{200, 404, 500} {
		e := newEnv(t)
		up := newStreamingUpstream(t, code)
		e.addTargetSpec(streamingTarget("t", up.URL))
		got := fetch(t, e.proxyServer(t).URL+"/x")
		if got.code != code {
			t.Errorf("upstream answered %d: proxy status line = %d, want the status of the upstream", code, got.code)
		}
		if !strings.Contains(got.body, "piece1 piece2 piece3") {
			t.Errorf("body = %q, want the streamed pieces", got.body)
		}
	}
}

// A stream is sent before all the upstreams have answered, so what they answered is told by a trailer, and the head has
// no partial list of them.
func TestStreamingProxyReportsUpstreamStatusesInTrailer(t *testing.T) {
	e := newEnv(t)
	e.addTargetSpec(streamingTarget("t", newStreamingUpstream(t, 200).URL, deadURL(t)))
	got := fetch(t, e.proxyServer(t).URL+"/x")
	if len(got.head) != 0 {
		t.Errorf("head has %s = %q, want it in the trailer only", constants.HeaderGotoProxyUpstreamStatus, got.head)
	}
	if len(got.trailer) != 1 || got.trailer[0] != `{"t":{"ep1":200,"ep2":503}}` {
		t.Errorf("trailer %s = %q, want the status of every upstream", constants.HeaderGotoProxyUpstreamStatus, got.trailer)
	}
	if !strings.Contains(got.body, "piece3") {
		t.Errorf("body = %q, want the streamed pieces", got.body)
	}
}

// With nothing to stream, the response is not sent before the end, and the statuses are in its head like in any other
// response.
func TestStreamingProxyThatStreamsNothingReportsUpstreamStatusesInHead(t *testing.T) {
	e := newEnv(t)
	e.addTargetSpec(streamingTarget("t", deadURL(t)))
	got := fetch(t, e.proxyServer(t).URL+"/x")
	if got.code != http.StatusServiceUnavailable {
		t.Errorf("proxy status = %d, want 503 for the upstream that failed", got.code)
	}
	if len(got.head) != 1 || got.head[0] != `{"t":{"ep1":503}}` || len(got.trailer) != 0 {
		t.Errorf("head %s = %q, trailer = %q, want the statuses in the head", constants.HeaderGotoProxyUpstreamStatus, got.head, got.trailer)
	}
}

// A response that isn't streamed has the statuses in its head, and no trailer for them.
func TestProxyThatDoesNotStreamReportsUpstreamStatusesInHead(t *testing.T) {
	e := newEnv(t)
	e.addTarget("t", "/", newUpstream(t, 200, "ok").URL, deadURL(t))
	got := fetch(t, e.proxyServer(t).URL+"/x")
	if got.code != http.StatusServiceUnavailable {
		t.Errorf("proxy status = %d, want 503 for the upstream that failed", got.code)
	}
	if len(got.head) != 1 || got.head[0] != `{"t":{"ep1":200,"ep2":503}}` || len(got.trailer) != 0 {
		t.Errorf("head %s = %q, trailer = %q, want the statuses in the head", constants.HeaderGotoProxyUpstreamStatus, got.head, got.trailer)
	}
}

// ---------------------------------------------------------------------------------------------------------------
// Proxies behind proxies

// nestedStatuses reads the statuses that an upstream proxy reported, which a proxy adds to its own as the header values
// of the upstream by the target and endpoint that it called.
func nestedStatuses(t *testing.T, value, target, endpoint string) map[string]map[string]int {
	t.Helper()
	wrapped := map[string]map[string][]string{}
	if err := json.Unmarshal([]byte(value), &wrapped); err != nil {
		t.Fatalf("%q is not the statuses of an upstream proxy: %v", value, err)
	}
	if len(wrapped[target][endpoint]) != 1 {
		t.Fatalf("%q has no statuses of the upstream %s/%s", value, target, endpoint)
	}
	statuses := map[string]map[string]int{}
	if err := json.Unmarshal([]byte(wrapped[target][endpoint][0]), &statuses); err != nil {
		t.Fatalf("%q is not the statuses of the upstream proxy: %v", wrapped[target][endpoint][0], err)
	}
	return statuses
}

// nested sets up an inner proxy with the given target, and an outer proxy that has the inner one as its upstream, and
// returns the server of the outer one.
func nested(t *testing.T, streamOuter bool, innerTarget func(e *env)) *httptest.Server {
	t.Helper()
	inner := newEnv(t)
	innerTarget(inner)
	innerServer := inner.proxyServer(t)
	outer := newEnv(t)
	if streamOuter {
		outer.addTargetSpec(streamingTarget("outer", innerServer.URL))
	} else {
		outer.addTargetSpec(targetSpec("outer", "/", "", innerServer.URL))
	}
	return outer.proxyServer(t)
}

// The statuses that a proxy reports are added to the ones of the proxy in front of it, whose own come first.
func TestNestedProxyReportsStatusesOfTheUpstreamProxy(t *testing.T) {
	srv := nested(t, false, func(inner *env) {
		inner.addTarget("inner", "/", newUpstream(t, 200, "ok").URL, deadURL(t))
	})
	got := fetch(t, srv.URL+"/x")
	if got.code != http.StatusServiceUnavailable {
		t.Errorf("proxy status = %d, want the 503 that the proxy behind answered with", got.code)
	}
	if len(got.head) != 2 || got.head[0] != `{"outer":{"ep1":503}}` {
		t.Fatalf("head %s = %q, want the statuses of the proxy first, then the ones of the proxy behind it", constants.HeaderGotoProxyUpstreamStatus, got.head)
	}
	if inner := nestedStatuses(t, got.head[1], "outer", "ep1"); inner["inner"]["ep1"] != 200 || inner["inner"]["ep2"] != 503 {
		t.Errorf("statuses of the proxy behind = %v, want the status of each of its upstreams", inner)
	}
}

// A proxy behind that streams reports its statuses in a trailer, which the proxy in front has to read to report them.
func TestNestedProxyReportsStatusesOfAStreamingUpstreamProxy(t *testing.T) {
	srv := nested(t, false, func(inner *env) {
		inner.addTargetSpec(streamingTarget("inner", newStreamingUpstream(t, 200).URL, deadURL(t)))
	})
	got := fetch(t, srv.URL+"/x")
	if len(got.head) != 2 || got.head[0] != `{"outer":{"ep1":200}}` {
		t.Fatalf("head %s = %q, want the statuses of the proxy first, then the ones of the proxy behind it", constants.HeaderGotoProxyUpstreamStatus, got.head)
	}
	if inner := nestedStatuses(t, got.head[1], "outer", "ep1"); inner["inner"]["ep1"] != 200 || inner["inner"]["ep2"] != 503 {
		t.Errorf("statuses of the proxy behind = %v, want the status of each of its upstreams", inner)
	}
}

// When both stream, the statuses of both are in the trailer.
func TestNestedStreamingProxiesReportStatusesInTrailer(t *testing.T) {
	srv := nested(t, true, func(inner *env) {
		inner.addTargetSpec(streamingTarget("inner", newStreamingUpstream(t, 200).URL, deadURL(t)))
	})
	got := fetch(t, srv.URL+"/x")
	if len(got.head) != 0 {
		t.Errorf("head has %s = %q, want it in the trailer only", constants.HeaderGotoProxyUpstreamStatus, got.head)
	}
	if len(got.trailer) != 2 || got.trailer[0] != `{"outer":{"ep1":200}}` {
		t.Fatalf("trailer %s = %q, want the statuses of the proxy first, then the ones of the proxy behind it", constants.HeaderGotoProxyUpstreamStatus, got.trailer)
	}
	if inner := nestedStatuses(t, got.trailer[1], "outer", "ep1"); inner["inner"]["ep1"] != 200 || inner["inner"]["ep2"] != 503 {
		t.Errorf("statuses of the proxy behind = %v, want the status of each of its upstreams", inner)
	}
}

// The trailers of an upstream are in its result, for the callers that read what the upstream answered.
func TestUpstreamTrailersAreInTheResultOfTheCall(t *testing.T) {
	e := newEnv(t)
	up := newUpstreamFunc(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Trailer", "X-Final")
		io.WriteString(w, "body")
		w.Header().Set("X-Final", "done")
	})
	e.addTarget("t", "/", up.URL)
	s := e.get("/x")
	expectProxied(t, s, 200)
	var out map[string]map[string][]struct {
		Trailers map[string][]string `json:"trailers"`
	}
	if err := json.Unmarshal(s.rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("response is not the results: %v: %q", err, s.rr.Body.String())
	}
	if got := out["t"]["ep1"]; len(got) != 1 || len(got[0].Trailers["X-Final"]) != 1 || got[0].Trailers["X-Final"][0] != "done" {
		t.Errorf("results = %+v, want the trailer of the upstream", got)
	}
}
