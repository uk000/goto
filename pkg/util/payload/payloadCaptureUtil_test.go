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
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestRequestCaptureNonNil(t *testing.T) {
	rc := &RequestCapture{}
	rc.NonNil()
	if rc.headerCaptureKeys == nil || rc.queryCaptureKeys == nil {
		t.Errorf("capture keys are not created: %+v", rc)
	}
	rc.headerCaptureKeys["h"] = nil
	rc.NonNil()
	if _, ok := rc.headerCaptureKeys["h"]; !ok {
		t.Errorf("NonNil replaced the keys that exist")
	}
}

func TestRequestCaptureInitCompilesTheCaptures(t *testing.T) {
	rc := &RequestCapture{
		Headers:     map[string]string{"x-ref": "ref-{ref}"},
		Queries:     map[string]string{"page": "p{page}"},
		BodyPaths:   []string{"name={.user.name}", ".user.id={uid}"},
		BodyRegexes: map[string]string{"order": `order-(\d+)`, "all": `ZZ-\d+`},
	}
	if err := rc.Init(); err != nil {
		t.Fatal(err)
	}
	if rc.headerCaptureKeys["x-ref"] == nil || rc.queryCaptureKeys["page"] == nil || len(rc.bodyPaths) != 2 || len(rc.bodyRegexps) != 2 {
		t.Errorf("the captures are not prepared: %+v", rc)
	}
	if !rc.HasBodyCaptures() || (&RequestCapture{}).HasBodyCaptures() || (*RequestCapture)(nil).HasBodyCaptures() {
		t.Errorf("HasBodyCaptures does not tell if the body is captured")
	}
}

func TestRequestCaptureInitReportsInvalidCapturesAndChangesNothing(t *testing.T) {
	for name, rc := range map[string]*RequestCapture{
		"header pattern": {Headers: map[string]string{"h": "x-{a}("}},
		"query pattern":  {Queries: map[string]string{"q": "(unclosed{a}"}},
		"body regex":     {BodyRegexes: map[string]string{"k": "(unclosed"}},
		"body path":      {BodyPaths: []string{"k={.a[}"}},
	} {
		if err := rc.Init(); err == nil {
			t.Errorf("%s: an invalid capture was accepted", name)
		}
		if len(rc.headerCaptureKeys) != 0 || len(rc.queryCaptureKeys) != 0 || len(rc.bodyPaths) != 0 || len(rc.bodyRegexps) != 0 {
			t.Errorf("%s: a capture that is invalid left things prepared: %+v", name, rc)
		}
	}
}

func TestRequestCaptureCapturesHeadersAndQueries(t *testing.T) {
	rc := &RequestCapture{
		Headers: map[string]string{"Authorization": "Bearer {token}", "X-Pair": "{a}:{b}"},
		Queries: map[string]string{"page": "p{page}"},
	}
	if err := rc.Init(); err != nil {
		t.Fatal(err)
	}
	headers := http.Header{"Authorization": {"Bearer abc"}, "X-Pair": {"1:2"}}
	if got, want := rc.CaptureHeaders(headers), map[string]string{"token": "abc", "a": "1", "b": "2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("headers captured = %v, want %v", got, want)
	}
	if got := rc.CaptureHeaders(http.Header{"Authorization": {"Basic abc"}}); len(got) != 0 {
		t.Errorf("captured %v from a header that the pattern does not match", got)
	}
	if got, want := rc.CaptureQueries(url.Values{"page": {"p3"}}), map[string]string{"page": "3"}; !reflect.DeepEqual(got, want) {
		t.Errorf("queries captured = %v, want %v", got, want)
	}
	if got := rc.CaptureQueries(nil); len(got) != 0 {
		t.Errorf("captured %v without queries", got)
	}
	if got := (*RequestCapture)(nil).CaptureHeaders(headers); len(got) != 0 {
		t.Errorf("a nil capture captured %v", got)
	}
}

func TestRequestCaptureReadsQueriesInAnyCase(t *testing.T) {
	// the capture of a query of a match is kept under the lower case name, and the request may write it in any case
	match := &RequestMatch{URIPrefix: "/q", Queries: map[string]string{"Page": "{page}"}}
	rc := NewRequestCapture()
	if err := match.Init(rc, nil); err != nil {
		t.Fatal(err)
	}
	for name, query := range map[string]url.Values{
		"as written in the match": {"Page": {"3"}},
		"in lower case":           {"page": {"3"}},
		"in upper case":           {"PAGE": {"3"}},
	} {
		if got := rc.CaptureQueries(query); got["page"] != "3" {
			t.Errorf("%s: captured %v, want page", name, got)
		}
		if got := rc.FillPayload("{page}", nil, query, false, false); got != "3" {
			t.Errorf("%s: filled %q, want the page", name, got)
		}
	}
	if got := rc.CaptureQueries(url.Values{"Page": {"", "4"}, "page": {"5"}}); got["page"] != "5" {
		t.Errorf("captured %v, want the param whose name is written as the capture's, if it has a value", got)
	}
	if got := rc.CaptureQueries(url.Values{"other": {"3"}}); len(got) != 0 {
		t.Errorf("captured %v from another param", got)
	}
}

func TestRequestCaptureCapturesBodyJSONAndYAML(t *testing.T) {
	rc := &RequestCapture{
		BodyPaths:   []string{"name={.user.name}", ".user.id={uid}", "first={.items[0].sku}", "user={.user}", `own={.items[?(@.sku=="b")].sku}`},
		BodyRegexes: map[string]string{"order": `order-(\d+)`, "whole": `ZZ-\d+`},
	}
	if err := rc.Init(); err != nil {
		t.Fatal(err)
	}
	json := `{"user":{"name":"alice","id":42},"items":[{"sku":"a"},{"sku":"b"}],"ref":"order-77 ZZ-5"}`
	want := map[string]string{"name": "alice", "uid": "42", "first": "a", "user": `{"id":42,"name":"alice"}`, "own": "b", "order": "77", "whole": "ZZ-5"}
	if got := rc.CaptureBody(json); !reflect.DeepEqual(got, want) {
		t.Errorf("captured from JSON = %v, want %v", got, want)
	}
	yaml := "user:\n  name: bob\n  id: 7\nitems:\n- sku: x\nref: order-1\n"
	got := rc.CaptureBody(yaml)
	if got["name"] != "bob" || got["uid"] != "7" || got["first"] != "x" || got["order"] != "1" {
		t.Errorf("captured from YAML = %v", got)
	}
	if got := rc.CaptureBody("not a payload"); len(got) != 0 {
		t.Errorf("captured %v from text that has nothing to capture", got)
	}
	if got := rc.CaptureBody(""); len(got) != 0 {
		t.Errorf("captured %v from an empty body", got)
	}
}

func TestRequestCaptureCapturesEverythingOfARequest(t *testing.T) {
	match := NewRequestMatch("/users/{userId}")
	rc := &RequestCapture{
		Headers:   map[string]string{"X-Env": "{env}"},
		Queries:   map[string]string{"page": "{page}"},
		BodyPaths: []string{"name={.name}"},
	}
	if err := rc.Init(); err != nil {
		t.Fatal(err)
	}
	if err := match.Init(rc, nil); err != nil {
		t.Fatal(err)
	}
	reads := 0
	bodyOf := func() string { reads++; return `{"name":"alice"}` }
	got := rc.Capture(match, "/users/9?page=2", http.Header{"X-Env": {"prod"}}, url.Values{"page": {"2"}}, bodyOf)
	want := map[string]string{"userId": "9", "env": "prod", "page": "2", "name": "alice"}
	if !reflect.DeepEqual(got, want) || reads != 1 {
		t.Errorf("captured = %v (body read %d times), want %v", got, reads, want)
	}
	// the body is only read for a capture that has something to capture from it
	plain := &RequestCapture{Headers: map[string]string{"X-Env": "{env}"}}
	_ = plain.Init()
	reads = 0
	plain.Capture(nil, "/x", http.Header{"X-Env": {"prod"}}, nil, bodyOf)
	if reads != 0 {
		t.Errorf("the body was read for a capture that has no use for it")
	}
	if got := (*RequestCapture)(nil).Capture(match, "/users/3", nil, nil, nil); got["userId"] != "3" {
		t.Errorf("a nil capture lost the URI variables: %v", got)
	}
}

func TestRequestCaptureFillPayload(t *testing.T) {
	rc := &RequestCapture{Headers: map[string]string{"x-v": "{v}"}, Queries: map[string]string{"page": "p{page}"}}
	if err := rc.Init(); err != nil {
		t.Fatal(err)
	}
	headers, query := http.Header{"X-V": {`{"a":1}`}}, url.Values{"page": {"p5"}}
	tests := []struct {
		name                string
		detectJSON, escJSON bool
		want                string
	}{
		{"as text", false, false, `v={"a":1} page=5`},
		{"detected JSON", true, false, `v={"a":1} page=5`},
		{"escaped JSON", false, true, `v="{\"a\":1}" page=5`},
	}
	for _, tt := range tests {
		payload := `v={v} page={page}`
		if tt.detectJSON || tt.escJSON {
			payload = `v="{v}" page={page}`
		}
		if got := rc.FillPayload(payload, headers, query, tt.detectJSON, tt.escJSON); got != tt.want {
			t.Errorf("%s: filled = %s, want %s", tt.name, got, tt.want)
		}
	}
	if got := rc.FillPayload("v={v}", http.Header{}, nil, false, false); got != "v={v}" {
		t.Errorf("filled = %s without the header, want the payload as it is", got)
	}
}

func TestRequestCaptureAddsCapturesWithoutReplacingThem(t *testing.T) {
	rc := NewRequestCapture()
	if err := rc.AddHeaderCapture("x-a", "a-{a}"); err != nil {
		t.Fatal(err)
	}
	first := rc.headerCaptureKeys["x-a"]
	if err := rc.AddHeaderCapture("x-a", "b-{b}"); err != nil || rc.headerCaptureKeys["x-a"] != first {
		t.Errorf("a header that is captured got its capture replaced (err %v)", err)
	}
	if err := rc.AddQueryCapture("q", "{q}("); err == nil || !strings.Contains(err.Error(), "query [q]") {
		t.Errorf("err = %v, want the query of the invalid pattern", err)
	}
}

func TestRequestCaptureOfTheSameRequestsConcurrently(t *testing.T) {
	rc := &RequestCapture{BodyPaths: []string{"n={.n}", "s={.s}"}, Headers: map[string]string{"x-id": "{id}"}}
	if err := rc.Init(); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				got := rc.Capture(nil, "/", http.Header{"X-Id": {"7"}}, nil, func() string { return `{"n":1,"s":"x"}` })
				if got["n"] != "1" || got["s"] != "x" || got["id"] != "7" {
					t.Errorf("captured = %v", got)
					return
				}
			}
		}()
	}
	wg.Wait()
}
