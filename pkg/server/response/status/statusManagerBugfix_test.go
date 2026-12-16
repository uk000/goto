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
	"slices"
	"testing"
)

func newManagerPort(t *testing.T) int {
	t.Helper()
	stubOnce.Do(stubGlobalFuncs)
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
