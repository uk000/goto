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
	"io"
	"strings"
	"testing"
)

func rp(bodyRegexes, paths []string) *ResponsePayload {
	setupRoutes()
	r, err := newResponsePayload([]byte("x"), false, false, "text/plain", "", "", "", "", bodyRegexes, paths, nil, 0, 0)
	if err != nil {
		panic(err)
	}
	return r
}

func TestBodyMatch(t *testing.T) {
	byKeywords := rp([]string{"alpha", "beta"}, nil)
	byPath := rp(nil, []string{"a={.id}"})
	byOtherPath := rp(nil, []string{"b={.name}"})
	payloads := map[string]*ResponsePayload{"alpha,beta": byKeywords, "a={.id}": byPath, "b={.name}": byOtherPath}
	tests := []struct {
		name     string
		body     string
		want     *ResponsePayload
		captures map[string]string
	}{
		{"keywords", "ALPHA then beta", byKeywords, nil},
		{"path", `{"id":7}`, byPath, map[string]string{"a": "7"}},
		{"other path", `{"name":"n"}`, byOtherPath, map[string]string{"b": "n"}},
		{"keywords before paths", `{"id":7,"text":"alpha beta"}`, byKeywords, nil},
		{"nothing matches", `{"other":1}`, nil, nil},
		{"not JSON and no keywords", `plain text`, nil, nil},
		{"empty", ``, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for i := 0; i < 32; i++ {
				_, got, captures, matched := getPayloadForBodyMatch(nopBody(tt.body), payloads)
				if got != tt.want || matched != (tt.want != nil) {
					t.Fatalf("round %d: matched %v with %p, want %p", i, matched, got, tt.want)
				}
				for k, v := range tt.captures {
					if captures[k] != v {
						t.Fatalf("round %d: captures = %v, want %v", i, captures, tt.captures)
					}
				}
			}
		})
	}
}

func TestBodyMatchTriesEveryPayload(t *testing.T) {
	// A body that is not JSON can't match paths, but a keyword payload next to them still can.
	byKeywords := rp([]string{"needle"}, nil)
	byPath := rp(nil, []string{"{.id}"})
	payloads := map[string]*ResponsePayload{"a": byPath, "z": byKeywords}
	for i := 0; i < 32; i++ {
		if _, got, _, matched := getPayloadForBodyMatch(nopBody("a needle in plain text"), payloads); !matched || got != byKeywords {
			t.Fatalf("round %d: matched %v with %p, want the keywords payload", i, matched, got)
		}
	}
}

func TestGetPayloadForBodyMatchGivesTheBodyBack(t *testing.T) {
	byKeywords := rp([]string{"needle"}, nil)
	payloads := map[string]*ResponsePayload{"needle": byKeywords}
	tests := []struct {
		body        string
		wantMatched bool
	}{
		{"has a needle", true},
		{"has nothing", false},
	}
	for _, tt := range tests {
		reader, got, _, matched := getPayloadForBodyMatch(io.NopCloser(strings.NewReader(tt.body)), payloads)
		if matched != tt.wantMatched || (got != nil) != tt.wantMatched {
			t.Errorf("body %q: matched %v with %v", tt.body, matched, got)
		}
		if reader == nil {
			t.Fatalf("body %q: no reader was returned, so the body that was read is lost", tt.body)
		}
		if again, _ := io.ReadAll(reader); string(again) != tt.body {
			t.Errorf("body %q: the reader gives %q", tt.body, again)
		}
	}
	if reader, got, _, matched := getPayloadForBodyMatch(io.NopCloser(strings.NewReader("x")), nil); reader != nil || got != nil || matched {
		t.Errorf("without payloads: %v %v %v, want nothing", reader, got, matched)
	}
	if reader, got, _, matched := getPayloadForBodyMatch(nil, payloads); reader != nil || got != nil || matched {
		t.Errorf("without a body: %v %v %v, want nothing", reader, got, matched)
	}
}

func TestGetPayloadForKV(t *testing.T) {
	anyValue := rp(nil, nil)
	exact := rp(nil, nil)
	other := rp(nil, nil)
	payloads := map[string]map[string]*ResponsePayload{
		"x-env":   {"": anyValue, "prod": exact},
		"x-other": {"v": other},
	}
	tests := []struct {
		name string
		kv   map[string][]string
		want *ResponsePayload
	}{
		{"exact value", map[string][]string{"X-Env": {"prod"}}, exact},
		{"exact value in another case", map[string][]string{"x-ENV": {"PROD"}}, exact},
		{"any value", map[string][]string{"X-Env": {"dev"}}, anyValue},
		{"one of several values", map[string][]string{"X-Env": {"dev", "prod"}}, exact},
		{"another key", map[string][]string{"X-Other": {"v"}}, other},
		{"another key with another value", map[string][]string{"X-Other": {"w"}}, nil},
		{"unknown key", map[string][]string{"X-Unknown": {"v"}}, nil},
		{"key with no values", map[string][]string{"X-Env": nil}, anyValue},
		{"nothing", nil, nil},
	}
	for _, tt := range tests {
		got, found := getPayloadForKV(tt.kv, payloads)
		if got != tt.want || found != (tt.want != nil) {
			t.Errorf("%s: got %p (found %v), want %p", tt.name, got, found, tt.want)
		}
	}
	if got, found := getPayloadForKV(map[string][]string{"X-Env": {"prod"}}, nil); got != nil || found {
		t.Errorf("without payloads: %v %v", got, found)
	}
}
