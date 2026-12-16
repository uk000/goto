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

package status

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// Statuses and counts are kept per port, so every test uses a port of its own.
var portSeq atomic.Int32

// A status that was set for a URI, or a prefix, and is used up must not keep the statuses that are set after it from
// applying to that URI. Used up, it is as if it was not set.
func TestUsedUpStatusDoesNotShadowLaterStatuses(t *testing.T) {
	port := int(40000 + portSeq.Add(1))
	t.Cleanup(func() { TheStatusManager.Clear(port, "", "") })
	TheStatusManager.SetStatusFor(port, "/once", "", "", "", nil, []int{429}, 1, true)
	TheStatusManager.SetStatusFor(port, "", "/pre", "", "", nil, []int{502}, 2, true)
	TheStatusManager.SetStatusFor(port, "", "", "", "", nil, []int{500}, -1, true)

	for _, tt := range []struct {
		uri        string
		wantStatus int
		wantTimes  int
	}{
		{"/once", 429, 0},
		{"/once", 500, -1}, // used up, so the status for all requests applies
		{"/once", 500, -1},
		{"/pre/a", 502, 1},
		{"/pre/b", 502, 0},
		{"/pre/c", 500, -1},
		{"/other", 500, -1},
	} {
		if status, times := TheStatusManager.GetStatusFor(port, tt.uri, nil, "GET"); status != tt.wantStatus || times != tt.wantTimes {
			t.Errorf("GetStatusFor(%s) = (%d, %d), want (%d, %d)", tt.uri, status, times, tt.wantStatus, tt.wantTimes)
		}
	}
}

func TestUsedUpStatusLeavesRequestsWithoutAnyOtherStatusAlone(t *testing.T) {
	port := int(40000 + portSeq.Add(1))
	t.Cleanup(func() { TheStatusManager.Clear(port, "", "") })
	TheStatusManager.SetStatusFor(port, "/once", "", "", "", nil, []int{429}, 1, true)

	if status, _ := TheStatusManager.GetStatusFor(port, "/once", nil, "GET"); status != 429 {
		t.Fatalf("first use = %d, want 429", status)
	}
	if status, times := TheStatusManager.GetStatusFor(port, "/once", nil, "GET"); status != 0 || times != 0 {
		t.Errorf("after it was used up = (%d, %d), want no status", status, times)
	}
}

// Every use of a status is counted once, however many requests ask for it at the same time, and the requests that
// come after it was used up get the status that follows.
func TestConcurrentUseOfALimitedStatusIsExact(t *testing.T) {
	const workers, rounds, limit = 8, 200, 300
	port := int(40000 + portSeq.Add(1))
	t.Cleanup(func() { TheStatusManager.Clear(port, "", "") })
	TheStatusManager.SetStatusFor(port, "/limited", "", "", "", nil, []int{429}, limit, true)
	TheStatusManager.SetStatusFor(port, "", "", "", "", nil, []int{500}, -1, true)

	var limited, fallback, unexpected atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				switch status, _ := TheStatusManager.GetStatusFor(port, "/limited", nil, "GET"); status {
				case 429:
					limited.Add(1)
				case 500:
					fallback.Add(1)
				default:
					unexpected.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	if limited.Load() != limit || fallback.Load() != workers*rounds-limit || unexpected.Load() != 0 {
		t.Errorf("limited status used %d times, status for all requests %d times, other %d times; want %d, %d, 0",
			limited.Load(), fallback.Load(), unexpected.Load(), limit, workers*rounds-limit)
	}
}

// Statuses are set and cleared while requests are using them.
func TestConcurrentUseWhileStatusesChange(t *testing.T) {
	const workers, rounds = 8, 300
	port := int(40000 + portSeq.Add(1))
	t.Cleanup(func() { TheStatusManager.Clear(port, "", "") })

	var unexpected atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			uri := "/uri" + strconv.Itoa(w%3)
			for i := 0; i < rounds; i++ {
				switch status, _ := TheStatusManager.GetStatusFor(port, uri, nil, "GET"); status {
				case 0, 429, 500, 502:
				default:
					unexpected.Add(1)
				}
			}
		}(w)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			uri := "/uri" + strconv.Itoa(i%3)
			TheStatusManager.SetStatusFor(port, uri, "", "", "", nil, []int{429}, 1+i%5, true)
			TheStatusManager.SetStatusFor(port, "", "/uri", "", "", nil, []int{502}, -1, true)
			TheStatusManager.SetStatusFor(port, "", "", "", "", nil, []int{500}, -1, true)
			TheStatusManager.SetStatusFor(port, uri, "", "", "", nil, []int{0}, -1, true)
			if i%7 == 0 {
				TheStatusManager.Clear(port, uri, "")
			}
		}
	}()
	wg.Wait()
	if unexpected.Load() != 0 {
		t.Errorf("%d requests got a status that was never set", unexpected.Load())
	}
}

// What the manager returns, or reports, is a copy: it does not change as requests use the statuses, which would
// have the readers race with them.
func TestReturnedStatusConfigsAreSnapshots(t *testing.T) {
	port := int(40000 + portSeq.Add(1))
	t.Cleanup(func() { TheStatusManager.Clear(port, "", "") })

	set := TheStatusManager.SetStatusFor(port, "/foo", "", "", "", nil, []int{429}, 3, true)
	TheStatusManager.GetStatusFor(port, "/foo", nil, "GET")
	TheStatusManager.GetStatusFor(port, "/foo", nil, "GET")
	if set.Times != 3 {
		t.Errorf("config returned by SetStatusFor has Times %d, want 3 as it was set", set.Times)
	}
	snapshot := TheStatusManager.Snapshot()[port]
	if len(snapshot) != 1 || snapshot[0].Times != 1 {
		t.Fatalf("snapshot = %+v, want the one config with 1 use left", snapshot)
	}
	TheStatusManager.GetStatusFor(port, "/foo", nil, "GET")
	if snapshot[0].Times != 1 {
		t.Errorf("snapshot has Times %d after a use, want it to stay 1", snapshot[0].Times)
	}
	if status, _ := TheStatusManager.GetStatusFor(port, "/foo", nil, "GET"); status != 0 {
		t.Errorf("status = %d after all uses, want none", status)
	}

	config := &StatusConfig{Statuses: []int{418}, Times: 2, Match: &StatusMatch{URIMatch: &StatusURIMatch{Exact: "/cfg"}}}
	if err := TheStatusManager.ApplyStatusConfig(port, config); err != nil {
		t.Fatal(err)
	}
	if status, _ := TheStatusManager.GetStatusFor(port, "/cfg", nil, "GET"); status != 418 {
		t.Errorf("status of the applied config = %d, want 418", status)
	}
	if config.Times != 2 {
		t.Errorf("config that was applied has Times %d, want it to be left as it was given: the manager keeps a copy", config.Times)
	}
}

func TestSnapshotKeepsTheShapeOfTheReport(t *testing.T) {
	port := int(40000 + portSeq.Add(1))
	t.Cleanup(func() { TheStatusManager.Clear(port, "", "") })
	// Setting a status to 0 for a config that exists empties its statuses.
	TheStatusManager.SetStatusFor(port, "/foo", "", "", "", nil, []int{429}, -1, true)
	TheStatusManager.SetStatusFor(port, "/foo", "", "", "", nil, []int{0}, -1, true)
	TheStatusManager.SetStatusFor(port, "/bar", "", "", "", nil, []int{418, 503}, 2, true)

	data, err := json.Marshal(TheStatusManager.Snapshot()[port])
	if err != nil {
		t.Fatal(err)
	}
	report := string(data)
	for _, want := range []string{`"statuses":[]`, `"statuses":[418,503]`, `"times":2`, `"exact":"/foo"`} {
		if !strings.Contains(report, want) {
			t.Errorf("report %s does not contain %s", report, want)
		}
	}
}

// Statuses of more specific requests keep the order that they were set in, and the first that was set applies.
func TestStatusesOfURIsKeepTheOrderTheyWereSetIn(t *testing.T) {
	port := int(40000 + portSeq.Add(1))
	t.Cleanup(func() { TheStatusManager.Clear(port, "", "") })
	TheStatusManager.SetStatusFor(port, "", "/api", "", "", nil, []int{503}, -1, true)
	TheStatusManager.SetStatusFor(port, "/api/x", "", "", "", nil, []int{418}, -1, true)
	if status, _ := TheStatusManager.GetStatusFor(port, "/api/x", nil, "GET"); status != 503 {
		t.Errorf("/api/x = %d, want 503 from the prefix that was set first", status)
	}
	if status, _ := TheStatusManager.GetStatusFor(port, "/api/y", nil, "GET"); status != 503 {
		t.Errorf("/api/y = %d, want 503", status)
	}
}

func TestPeekingAtStatusDoesNotUseItUp(t *testing.T) {
	port := int(40000 + portSeq.Add(1))
	t.Cleanup(func() { TheStatusManager.Clear(port, "", "") })
	TheStatusManager.SetStatusFor(port, "/limited", "", "", "", nil, []int{503}, 2, true)
	for i := 0; i < 10; i++ {
		if status, times := TheStatusManager.PeekStatusFor(port, "/limited", nil, "GET"); status != 503 || times != 2 {
			t.Fatalf("peek %d = (%d, %d), want (503, 2)", i, status, times)
		}
		if !TheStatusManager.HasStatusFor(port, "/limited", nil, "GET") {
			t.Fatalf("peek %d: status not reported as forced", i)
		}
	}
	if TheStatusManager.HasStatusFor(port, "/other", nil, "GET") {
		t.Errorf("status reported as forced for a URI that has none")
	}
	if status, times := TheStatusManager.GetStatusFor(port, "/limited", nil, "GET"); status != 503 || times != 1 {
		t.Errorf("first use = (%d, %d), want (503, 1)", status, times)
	}
	if status, times := TheStatusManager.GetStatusFor(port, "/limited", nil, "GET"); status != 503 || times != 0 {
		t.Errorf("second use = (%d, %d), want (503, 0)", status, times)
	}
	if TheStatusManager.HasStatusFor(port, "/limited", nil, "GET") {
		t.Errorf("status reported as forced after it was used up")
	}
}

func applyConfig(t *testing.T, port int, body string) {
	t.Helper()
	if _, err := TheStatusManager.ParseAndApplyStatusConfig(port, strings.NewReader(body)); err != nil {
		t.Fatalf("applying %s: %v", body, err)
	}
}

func TestStatusConfigOfMethodsAppliesToThoseMethodsOnly(t *testing.T) {
	port := int(40000 + portSeq.Add(1))
	t.Cleanup(func() { TheStatusManager.Clear(port, "", "") })
	applyConfig(t, port, `{"statuses":[503],"match":{"methods":["post","PUT"]}}`)
	for _, tt := range []struct {
		method string
		want   int
	}{
		{"POST", 503}, {"put", 503}, {"GET", 0}, {"DELETE", 0},
		{"", 503}, // the method is not known, e.g. for gRPC and for reporting
	} {
		if status, _ := TheStatusManager.GetStatusFor(port, "/foo", nil, tt.method); status != tt.want {
			t.Errorf("method %q = %d, want %d", tt.method, status, tt.want)
		}
	}
}

func TestStatusConfigOfURIRegex(t *testing.T) {
	port := int(40000 + portSeq.Add(1))
	t.Cleanup(func() { TheStatusManager.Clear(port, "", "") })
	applyConfig(t, port, `{"statuses":[503],"match":{"uri":{"regex":"^/API/v[0-9]+/"}}}`)
	applyConfig(t, port, `{"statuses":[418],"match":{"uri":{"regex":"^/internal/","not":true}}}`)
	for uri, want := range map[string]int{
		"/api/v2/users": 503, // matched in any case
		"/Api/V10/x":    503,
		"/api/users":    418,
		"/internal/x":   0,
	} {
		if status, _ := TheStatusManager.GetStatusFor(port, uri, nil, "GET"); status != want {
			t.Errorf("%s = %d, want %d", uri, status, want)
		}
	}
	if _, err := TheStatusManager.ParseAndApplyStatusConfig(port, strings.NewReader(`{"statuses":[503],"match":{"uri":{"regex":"("}}}`)); err == nil {
		t.Errorf("invalid regex was accepted")
	}
}

func TestClearStatusOfURIRemovesConfigsThatMatchHeaders(t *testing.T) {
	port := int(40000 + portSeq.Add(1))
	t.Cleanup(func() { TheStatusManager.Clear(port, "", "") })
	TheStatusManager.SetStatusFor(port, "/svc", "/svc", "x-env", "dev", []string{"POST"}, []int{503}, -1, true)
	TheStatusManager.SetStatusFor(port, "/svc", "/svc", "x-env", "", []string{"POST"}, []int{502}, -1, true)
	TheStatusManager.SetStatusFor(port, "/svc", "/svc", "x-env", "", []string{"POST"}, []int{504}, -1, false)
	TheStatusManager.SetStatusFor(port, "/svc", "/svc", "", "", []string{"POST"}, []int{500}, -1, true)
	TheStatusManager.SetStatusFor(port, "/svc2", "/svc2", "x-env", "dev", nil, []int{501}, -1, true)

	TheStatusManager.Clear(port, "/svc", "/svc")
	if status, _ := TheStatusManager.GetStatusFor(port, "/svc", map[string][]string{"X-Env": {"dev"}}, "POST"); status != 0 {
		t.Errorf("status of the cleared URI = %d, want none", status)
	}
	if status, _ := TheStatusManager.GetStatusFor(port, "/svc", nil, "POST"); status != 0 {
		t.Errorf("status of the cleared URI without the header = %d, want none", status)
	}
	if status, _ := TheStatusManager.GetStatusFor(port, "/svc2", map[string][]string{"X-Env": {"dev"}}, "GET"); status != 501 {
		t.Errorf("status of another URI = %d, want it kept at 501", status)
	}
}

func TestParseMethods(t *testing.T) {
	for name, tt := range map[string]struct {
		param string
		def   []string
		want  []string
		ok    bool
	}{
		"empty uses the default":       {"", []string{"POST"}, []string{"POST"}, true},
		"blank uses the default":       {"  ", []string{"POST"}, []string{"POST"}, true},
		"empty without a default":      {"", nil, nil, true},
		"one":                          {"get", []string{"POST"}, []string{"GET"}, true},
		"several in any case":          {"get, Post ,DELETE", []string{"POST"}, []string{"GET", "POST", "DELETE"}, true},
		"repeated":                     {"GET,get,GET", nil, []string{"GET"}, true},
		"star is all methods":          {"*", []string{"POST"}, nil, true},
		"any is all methods":           {"any", []string{"POST"}, nil, true},
		"all is all methods":           {"ALL", []string{"POST"}, nil, true},
		"star among others":            {"GET,*", []string{"POST"}, nil, true},
		"trailing comma":               {"GET,", nil, []string{"GET"}, true},
		"only commas":                  {",,", []string{"POST"}, nil, false},
		"not a name":                   {"GET,P0ST", nil, nil, false},
		"with a space inside":          {"GE T", nil, nil, false},
		"with punctuation":             {"GET;POST", nil, nil, false},
		"not even http method letters": {"GÉT", nil, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := ParseMethods(tt.param, tt.def...)
			if ok != tt.ok || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ParseMethods(%q, %v) = %v, %v; want %v, %v", tt.param, tt.def, got, ok, tt.want, tt.ok)
			}
		})
	}
}

// A status that is set for some methods is a status of its own: setting one for GET doesn't change the one that was set
// for POST of the same URI, and setting it again changes the one that it was.
func TestStatusesOfDifferentMethodsOfAURIAreSeparate(t *testing.T) {
	port := int(40000 + portSeq.Add(1))
	t.Cleanup(func() { TheStatusManager.Clear(port, "", "") })
	TheStatusManager.SetStatusFor(port, "/m", "/m", "", "", []string{"POST"}, []int{502}, -1, true)
	TheStatusManager.SetStatusFor(port, "/m", "/m", "", "", []string{"GET"}, []int{503}, -1, true)
	TheStatusManager.SetStatusFor(port, "/m", "/m", "", "", []string{"get"}, []int{429}, 1, true)
	if n := len(TheStatusManager.Snapshot()[port]); n != 2 {
		t.Fatalf("%d statuses were set, want 2: one for POST and one for GET", n)
	}
	for _, tt := range []struct {
		method string
		want   int
	}{
		{"POST", 502}, {"GET", 429}, {"GET", 0}, {"DELETE", 0}, {"POST", 502},
	} {
		// The GET status was set again, for 1 request: 429 once, and then it is used up.
		if status, _ := TheStatusManager.GetStatusFor(port, "/m", nil, tt.method); status != tt.want {
			t.Errorf("%s /m = %d, want %d", tt.method, status, tt.want)
		}
	}
}

func TestStatusesForAllMethodsAndForOneAreSeparate(t *testing.T) {
	port := int(40000 + portSeq.Add(1))
	t.Cleanup(func() { TheStatusManager.Clear(port, "", "") })
	TheStatusManager.SetStatusFor(port, "/m", "", "", "", []string{"GET"}, []int{503}, -1, true)
	TheStatusManager.SetStatusFor(port, "/m", "", "", "", nil, []int{500}, -1, true)
	if n := len(TheStatusManager.Snapshot()[port]); n != 2 {
		t.Fatalf("%d statuses were set, want 2", n)
	}
	for method, want := range map[string]int{"GET": 503, "POST": 500, "PUT": 500} {
		if status, _ := TheStatusManager.GetStatusFor(port, "/m", nil, method); status != want {
			t.Errorf("%s /m = %d, want %d", method, status, want)
		}
	}
}

// A status that is set for a header is not the status of the URI without the header. Looking for the config of the one
// found the other, since a config that has no header to match matched whatever header it was looked up with.
func TestStatusWithAHeaderAndWithoutAreSeparate(t *testing.T) {
	port := int(40000 + portSeq.Add(1))
	t.Cleanup(func() { TheStatusManager.Clear(port, "", "") })
	TheStatusManager.SetStatusFor(port, "/h", "", "", "", nil, []int{500}, -1, true)
	TheStatusManager.SetStatusFor(port, "/h", "", "x-env", "dev", nil, []int{503}, -1, true)
	TheStatusManager.SetStatusFor(port, "/h", "", "x-env", "dev", nil, []int{504}, -1, true)
	TheStatusManager.SetStatusFor(port, "/h", "", "x-env", "dev", nil, []int{418}, -1, false)

	var got []string
	for _, sc := range TheStatusManager.Snapshot()[port] {
		got = append(got, fmt.Sprintf("%v:%d", sc.Statuses, len(sc.Match.HeaderMatches)))
	}
	if want := []string{"[500]:0", "[504]:1", "[418]:1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("statuses = %v, want %v: one without a header, and one for the header present and one for it not present", got, want)
	}
}

func newManagerPort(t *testing.T) int {
	t.Helper()
	port := int(40000 + portSeq.Add(1))
	t.Cleanup(func() { TheStatusManager.Clear(port, "", "") })
	return port
}

// Requests are matched in lower case, and a config that was given the name of a header, or the prefix of a URI, with
// upper case letters never matched: a header that has to be present was never found, and one that has to be absent was
// never there.
func TestStatusConfigMatchesHeadersAndPrefixesInAnyCase(t *testing.T) {
	port := newManagerPort(t)
	applyConfig(t, port, `{"statuses":[418],"match":{"headers":[{"header":"X-Chaos","value":"Yes"}]}}`)
	applyConfig(t, port, `{"statuses":[429],"match":{"uri":{"prefix":"/API/Limited/"}}}`)
	applyConfig(t, port, `{"statuses":[503],"match":{"headers":[{"header":"X-Skip","present":false}],"uri":{"exact":"/Skippable"}}}`)

	for _, tt := range []struct {
		name    string
		uri     string
		headers map[string][]string
		want    int
	}{
		{"header present", "/x", map[string][]string{"X-Chaos": {"yes"}}, 418},
		{"header in lower case", "/x", map[string][]string{"x-chaos": {"YES"}}, 418},
		{"header absent", "/x", nil, 0},
		{"header with another value", "/x", map[string][]string{"X-Chaos": {"no"}}, 0},
		{"prefix", "/api/limited/users", nil, 429},
		{"prefix in the case of the request", "/API/LIMITED/users", nil, 429},
		{"another prefix", "/api/other", nil, 0},
		{"header that must be absent, absent", "/skippable", nil, 503},
		{"header that must be absent, present", "/skippable", map[string][]string{"X-Skip": {"1"}}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if status, _ := TheStatusManager.PeekStatusFor(port, tt.uri, tt.headers, "GET"); status != tt.want {
				t.Errorf("status = %d, want %d", status, tt.want)
			}
		})
	}

	// What the manager reports of the configs is what it matches: in lower case.
	reported := TheStatusManager.Snapshot()[port]
	if len(reported) != 3 {
		t.Fatalf("reported %d configs, want 3", len(reported))
	}
	if got := reported[0].Match.HeaderMatches[0].Header; got != "x-chaos" {
		t.Errorf("reported header = %q, want it in lower case", got)
	}
	if got := reported[1].Match.URIMatch.Prefix; got != "/api/limited/" {
		t.Errorf("reported prefix = %q, want it in lower case", got)
	}
	if got := reported[2].Match.URIMatch.Exact; got != "/skippable" {
		t.Errorf("reported exact URI = %q, want it in lower case", got)
	}
}

// A config that is applied is left as it was given, but for its defaults: the manager matches with a copy of its match.
func TestApplyStatusConfigDoesNotShareTheMatchOfTheCaller(t *testing.T) {
	port := newManagerPort(t)
	config := &StatusConfig{Statuses: []int{418}, Match: &StatusMatch{
		URIMatch:      &StatusURIMatch{Prefix: "/Foo"},
		HeaderMatches: []*StatusHeaderMatch{{Header: "X-A", HeaderValue: "1"}},
	}}
	given := config.Match
	if err := TheStatusManager.ApplyStatusConfig(port, config); err != nil {
		t.Fatal(err)
	}
	if given.URIMatch.Prefix != "/Foo" || given.HeaderMatches[0].Header != "X-A" || given.HeaderMatches[0].Present != nil {
		t.Errorf("the match that was given changed: %+v %+v", given.URIMatch, given.HeaderMatches[0])
	}
	given.URIMatch.Prefix = "/changed-by-the-caller"
	if status, _ := TheStatusManager.PeekStatusFor(port, "/foo/x", map[string][]string{"x-a": {"1"}}, "GET"); status != 418 {
		t.Errorf("status = %d, want 418: the caller changed what the manager matches with", status)
	}
}

// A status that is set for a URI, a header or methods belongs to the port, as one that is configured does. It was the
// port 0 in the report of the statuses.
func TestStatusThatIsSetHasThePort(t *testing.T) {
	port := newManagerPort(t)
	set := TheStatusManager.SetStatusFor(port, "/foo", "", "", "", nil, []int{429}, 3, true)
	if set.Port != port {
		t.Errorf("config that was set has the port %d, want %d", set.Port, port)
	}
	TheStatusManager.SetStatus(port, []int{500}, 1, true)
	TheStatusManager.SetStatusFor(port, "", "/pre", "x-h", "v", []string{"POST"}, []int{502}, -1, true)
	applyConfig(t, port, `{"statuses":[418]}`)
	reported := TheStatusManager.Snapshot()[port]
	if len(reported) != 4 {
		t.Fatalf("reported %d configs, want 4: %+v", len(reported), reported)
	}
	for i, sc := range reported {
		if sc.Port != port {
			t.Errorf("config #%d has the port %d, want %d", i+1, sc.Port, port)
		}
	}
	// The one that was set again is the one that was there.
	again := TheStatusManager.SetStatusFor(port, "/foo", "", "", "", nil, []int{430}, 3, true)
	if again.Port != port || len(TheStatusManager.Snapshot()[port]) != 4 {
		t.Errorf("config set again = %+v, configs = %d, want the same config on the port", again, len(TheStatusManager.Snapshot()[port]))
	}
}

// The counters that the report of a status has tell what it gave: how many times, and which status last.
func TestStatusCountersTellWhatWasGiven(t *testing.T) {
	port := newManagerPort(t)
	TheStatusManager.SetStatusFor(port, "/one", "", "", "", nil, []int{429}, 2, true)
	TheStatusManager.SetStatusFor(port, "/many", "", "", "", nil, []int{418, 503, 504}, -1, true)
	TheStatusManager.SetStatusFor(port, "/unused", "", "", "", nil, []int{500}, -1, true)

	for i := 0; i < 5; i++ {
		TheStatusManager.GetStatusFor(port, "/one", nil, "GET")
	}
	statuses := []int{418, 503, 504}
	for i := 0; i < 30; i++ {
		got, _ := TheStatusManager.GetStatusFor(port, "/many", nil, "GET")
		if !slices.Contains(statuses, got) {
			t.Fatalf("status = %d, want one of %v", got, statuses)
		}
	}
	// A peek at a status doesn't use it.
	TheStatusManager.PeekStatusFor(port, "/unused", nil, "GET")

	byURI := map[string]*StatusConfig{}
	for _, sc := range TheStatusManager.Snapshot()[port] {
		byURI[sc.Match.URIMatch.Exact] = sc
	}
	if sc := byURI["/one"]; sc.StatusCount != 2 || sc.LastStatus != 429 || sc.LastStatusIndex != 0 || sc.Times != 0 {
		t.Errorf("/one: count = %d, last = %d at %d, times = %d, want 2 uses of 429 (the third request was past the limit)", sc.StatusCount, sc.LastStatus, sc.LastStatusIndex, sc.Times)
	}
	sc := byURI["/many"]
	if sc.StatusCount != 30 {
		t.Errorf("/many: count = %d, want 30", sc.StatusCount)
	}
	if sc.LastStatusIndex < 0 || sc.LastStatusIndex >= len(statuses) || statuses[sc.LastStatusIndex] != sc.LastStatus {
		t.Errorf("/many: last status %d at index %d, want the index of the last status in %v", sc.LastStatus, sc.LastStatusIndex, statuses)
	}
	if sc := byURI["/unused"]; sc.StatusCount != 0 || sc.LastStatus != 0 {
		t.Errorf("/unused: count = %d, last = %d, want a status that wasn't given to have no counts", sc.StatusCount, sc.LastStatus)
	}
}
