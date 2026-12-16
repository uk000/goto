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

package payload

import (
	"goto/pkg/util"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestMatchKV(t *testing.T) {
	values := map[string]string{"x-env": "prod"}
	tests := []struct {
		name  string
		key   string
		value string
		want  bool
	}{
		{"value", "x-env", "prod", true},
		{"value in another case", "x-env", "PROD", true},
		{"another value", "x-env", "dev", false},
		{"key in another case", "X-Env", "prod", true},
		{"key in another case with another value", "X-Env", "dev", false},
		{"no value", "x-env", "", false},
		{"key without a value to match", "x-other", "anything", true},
		{"key without a value to match and no value", "x-other", "", false},
	}
	for _, tt := range tests {
		if got := MatchKV(tt.key, values, tt.value); got != tt.want {
			t.Errorf("%s: MatchKV(%q, %q) = %v, want %v", tt.name, tt.key, tt.value, got, tt.want)
		}
	}
	if !MatchKV("k", nil, "v") || MatchKV("k", nil, "") {
		t.Errorf("MatchKV without value matches does not check that there is a value")
	}
}

func TestRequestMatchInitPreparesTheMatch(t *testing.T) {
	match := NewRequestMatch("/Init-Match/{id}")
	match.Headers = map[string]string{"X-Env": "prod", "X-User": "{user}", "X-Any": "{}"}
	match.Queries = map[string]string{"Mode": "fast", "Who": "{who}"}
	capture := NewRequestCapture()
	if err := match.Init(capture, nil); err != nil {
		t.Fatal(err)
	}
	if match.URIPrefix != "/init-match/{id}" || match.uriRegexp == nil || match.router != nil || strings.Join(match.uriCaptureKeys, ",") != "id" {
		t.Errorf("the URI of the match is not prepared: %+v", match)
	}
	if len(match.headerValueMatches) != 1 || match.headerValueMatches["x-env"] != "prod" {
		t.Errorf("header value matches = %v, want only x-env", match.headerValueMatches)
	}
	if len(match.queryValueMatches) != 1 || match.queryValueMatches["mode"] != "fast" {
		t.Errorf("query value matches = %v, want only mode", match.queryValueMatches)
	}
	if capture.headerCaptureKeys["x-user"] == nil || capture.headerCaptureKeys["x-any"] != nil || capture.queryCaptureKeys["who"] == nil {
		t.Errorf("captures = %v and %v, want the ones with a filler only", capture.headerCaptureKeys, capture.queryCaptureKeys)
	}
	// without a capture, a filler only requires the value to be there
	other := &RequestMatch{URIPrefix: "/other", Headers: map[string]string{"X-User": "{user}"}}
	if err := other.Init(nil, nil); err != nil {
		t.Fatal(err)
	}
	if !other.Match("/other", http.Header{"X-User": {"u"}}, nil) || other.Match("/other", nil, nil) {
		t.Errorf("a header with a filler is not required to be present")
	}
}

func TestRequestMatchInitReportsInvalidMatches(t *testing.T) {
	m := &RequestMatch{URIPrefix: "/x", BodyRegexes: []string{"(unclosed"}}
	if err := m.Init(nil, nil); err == nil || !strings.Contains(err.Error(), "invalid body match") {
		t.Errorf("err = %v, want a complaint about the body match", err)
	}
	m = &RequestMatch{URIPrefix: "/x", Headers: map[string]string{"X-A": "a-{a}["}}
	if err := m.Init(NewRequestCapture(), nil); err == nil {
		t.Errorf("a capture pattern that is not a regular expression was accepted")
	}
}

func TestRequestMatchMatchesURIHeadersQueriesAndBody(t *testing.T) {
	m := &RequestMatch{
		URIPrefix:   "/match",
		Headers:     map[string]string{"X-Env": "prod", "X-Id": "{id}"},
		Queries:     map[string]string{"Mode": "fast", "Page": "{page}"},
		BodyRegexes: []string{"first", "second"},
	}
	if err := m.Init(nil, nil); err != nil {
		t.Fatal(err)
	}
	full := func() (string, http.Header, url.Values) {
		return "/match/sub?Mode=fast&Page=3", http.Header{"X-Env": {"prod"}, "X-Id": {"7"}}, url.Values{"Mode": {"fast"}, "Page": {"3"}}
	}
	body := func(s string) func() string { return func() string { return s } }
	if u, h, q := full(); !m.MatchWithBody(u, h, q, body("A First and a second")) {
		t.Errorf("the match does not match a request that has everything")
	}
	if u, h, q := full(); !m.Match(u, h, q) {
		t.Errorf("Match looks at the body")
	}
	tests := []struct {
		name   string
		change func(uri *string, h http.Header, q url.Values)
		body   string
	}{
		{"another URI", func(uri *string, h http.Header, q url.Values) { *uri = "/other" }, "first second"},
		{"header with another value", func(uri *string, h http.Header, q url.Values) { h.Set("X-Env", "dev") }, "first second"},
		{"missing header with a value to match", func(uri *string, h http.Header, q url.Values) { h.Del("X-Env") }, "first second"},
		{"missing header to capture", func(uri *string, h http.Header, q url.Values) { h.Del("X-Id") }, "first second"},
		{"query with another value", func(uri *string, h http.Header, q url.Values) { q.Set("Mode", "slow") }, "first second"},
		{"missing query to capture", func(uri *string, h http.Header, q url.Values) { q.Del("Page") }, "first second"},
		{"body keywords in another order", nil, "second first"},
		{"body without the keywords", nil, "nothing"},
		{"no body", nil, ""},
	}
	for _, tt := range tests {
		u, h, q := full()
		if tt.change != nil {
			tt.change(&u, h, q)
		}
		if m.MatchWithBody(u, h, q, body(tt.body)) {
			t.Errorf("%s: matched", tt.name)
		}
	}
	if !(&RequestMatch{}).Match("/anything", nil, nil) || !(*RequestMatch)(nil).Match("/anything", nil, nil) {
		t.Errorf("a match with nothing in it does not match every request")
	}
	if m.MatchBody("") {
		t.Errorf("a match with body keywords accepts an empty body")
	}
	called := false
	noBody := &RequestMatch{URIPrefix: "/nobody"}
	_ = noBody.Init(nil, nil)
	if !noBody.MatchWithBody("/nobody", nil, nil, func() string { called = true; return "" }) || called {
		t.Errorf("the body is read for a match that has no keywords for it (read: %v)", called)
	}
}

func TestRequestMatchWithoutURIMatchesEveryURI(t *testing.T) {
	m := &RequestMatch{Headers: map[string]string{"X-A": "{}"}}
	if err := m.Init(nil, nil); err != nil {
		t.Fatal(err)
	}
	if !m.MatchURI("/whatever") || !m.Match("/whatever?x=1", http.Header{"X-A": {"1"}}, nil) || m.Match("/whatever", nil, nil) {
		t.Errorf("a match without a URI does not match by the headers only")
	}
}

func TestRequestMatchCapturesURIVariables(t *testing.T) {
	m := NewRequestMatch("/orders/{orderId}/items/{item}")
	if err := m.Init(nil, nil); err != nil {
		t.Fatal(err)
	}
	got := m.CaptureURI("/orders/17/items/abc?x=1")
	if len(got) != 2 || got["orderId"] != "17" || got["item"] != "abc" {
		t.Errorf("captured = %v, want orderId and item", got)
	}
	if got := m.CaptureURI("/elsewhere"); got != nil {
		t.Errorf("captured = %v from another URI, want nothing", got)
	}
	if got := NewRequestMatch("/plain").CaptureURI("/plain"); got != nil {
		t.Errorf("captured = %v from a URI without variables, want nothing", got)
	}
	if got := (*RequestMatch)(nil).CaptureURI("/x"); got != nil {
		t.Errorf("a nil match captured %v", got)
	}
}

func TestRequestMatchRegexpURIMatcherRegistersNoRoute(t *testing.T) {
	re, router, err := RegexpURIMatcher("/regexp-only")
	if err != nil || re == nil || router != nil {
		t.Fatalf("matcher = %v, %v, %v, want a regexp only", re, router, err)
	}
	if !re.MatchString("/regexp-only/more") || re.MatchString("/other") {
		t.Errorf("the regexp does not match by the URI prefix")
	}
	if re, _, err := RegexpURIMatcher(""); err != nil || !re.MatchString("/anything") {
		t.Errorf("the empty URI does not match everything: %v", err)
	}
}

func TestNormalizeBodyPaths(t *testing.T) {
	got := NormalizeBodyPaths([]string{".foo.bar={a}", "a={.foo.bar}", ".x={.y}", ".z", ".p=q"})
	want := []string{"a={.foo.bar}", "a={.foo.bar}", ".x={.y}", ".z", ".p=q"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("path %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestCompileBodyMatch(t *testing.T) {
	re, err := CompileBodyMatch([]string{"first", "sec.nd"})
	if err != nil || !re.MatchString("a first and a second") || re.MatchString("second first") {
		t.Errorf("keywords are not matched in order: %v", err)
	}
	if _, err := CompileBodyMatch([]string{"(unclosed"}); err == nil || !strings.Contains(err.Error(), "invalid body match") {
		t.Errorf("err = %v, want a complaint about the body match", err)
	}
}

type bodyCandidate struct {
	keywords *regexp.Regexp
	paths    *util.JSONPath
}

func candidateOf(c *bodyCandidate) (*regexp.Regexp, *util.JSONPath) {
	if c == nil {
		return nil, nil
	}
	return c.keywords, c.paths
}

func TestMatchBodyPrefersKeywordsOverPathsAndIsStable(t *testing.T) {
	byKeywords := &bodyCandidate{keywords: regexp.MustCompile("(?i)needle.*")}
	byPath := &bodyCandidate{paths: util.NewJSONPath().Parse([]string{"id={.id}"})}
	candidates := map[string]*bodyCandidate{"a": byPath, "b": byPath, "c": byPath, "z": byKeywords, "n": nil}
	for i := 0; i < 32; i++ {
		if got, _, ok := MatchBody("a NEEDLE in plain text", candidates, candidateOf); !ok || got != byKeywords {
			t.Fatalf("round %d: matched %v with %p, want the candidate that matches keywords", i, ok, got)
		}
		if got, captures, ok := MatchBody(`{"id":7}`, candidates, candidateOf); !ok || got != byPath || captures["id"] != "7" {
			t.Fatalf("round %d: matched %v with %p and %v, want the candidate that matches paths", i, ok, got, captures)
		}
	}
	if got, _, ok := MatchBody("not json, no keyword", candidates, candidateOf); ok || got != nil {
		t.Errorf("matched %p, want nothing", got)
	}
	if _, _, ok := MatchBody(`{"other":1}`, candidates, candidateOf); ok {
		t.Errorf("matched a body that has none of the paths")
	}
}

func TestFindByKVTriesKeysInOrderAndFallsBackToAnyValue(t *testing.T) {
	a, b, any := "a", "b", "any"
	items := map[string]map[string]*string{"x-a": {"1": &a, "": &any}, "x-b": {"2": &b}}
	tests := []struct {
		kv   map[string][]string
		want *string
	}{
		{map[string][]string{"X-A": {"1"}}, &a},
		{map[string][]string{"X-A": {"other"}}, &any},
		{map[string][]string{"X-B": {"2"}}, &b},
		{map[string][]string{"X-B": {"3"}}, nil},
		{map[string][]string{"X-B": {"2"}, "X-A": {"1"}}, &a},
		{map[string][]string{"X-C": {"1"}}, nil},
	}
	for _, tt := range tests {
		for i := 0; i < 16; i++ {
			if got, found := FindByKV(tt.kv, items); got != tt.want || found != (tt.want != nil) {
				t.Errorf("FindByKV(%v) = %v, %v, want %v", tt.kv, got, found, tt.want)
				break
			}
		}
	}
	if got, found := FindByKV[*string](map[string][]string{"X-A": {"1"}}, nil); got != nil || found {
		t.Errorf("found %v without items", got)
	}
}
