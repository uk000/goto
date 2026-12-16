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

package validation

import (
	"context"
	"encoding/json"
	"goto/pkg/global"
	"goto/pkg/memory"
	"goto/pkg/util"
	"goto/pkg/util/payload"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/gorilla/mux"
)

var (
	stubOnce sync.Once
	portSeq  atomic.Int64
)

func stubGlobalFuncs() {
	global.Funcs.IsReadinessProbe = func(*http.Request) bool { return false }
	global.Funcs.IsLivenessProbe = func(*http.Request) bool { return false }
	global.Funcs.IsListenerPresent = func(int) bool { return false }
	global.Funcs.IsListenerOpen = func(int) bool { return false }
	global.Funcs.GetListenerID = func(int) string { return "" }
	global.Funcs.GetListenerLabel = func(*http.Request) string { return "" }
	global.Funcs.GetListenerLabelForPort = func(int) string { return "" }
	util.WillTunnel = func(*http.Request, *util.RequestStore) bool { return false }
}

// newPort is a port that the test has to itself, with no validations or memory when it ends.
func newPort(t *testing.T) int {
	t.Helper()
	stubOnce.Do(stubGlobalFuncs)
	port := int(47000 + portSeq.Add(1))
	t.Cleanup(func() {
		validationsLock.Lock()
		delete(validationsByPort, port)
		validationsLock.Unlock()
		memory.GetMemoryManager(port).Init()
	})
	return port
}

func newRequest(port int, method, target, body string, headers ...string) *http.Request {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	req = req.WithContext(context.WithValue(req.Context(), util.CurrentPortKey, port))
	_, req, _ = util.WithRequestStore(req, nil)
	return req
}

// admin calls the API that is at the path, on the port.
func admin(t *testing.T, port int, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	router := mux.NewRouter()
	setRoutes(router)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, newRequest(port, method, path, body))
	return rr
}

// traffic sends a request through the middleware, and tells what the handler that comes after it got.
type nextCall struct {
	called bool
	body   string
}

func traffic(port int, req *http.Request, markNonTraffic bool) (*httptest.ResponseRecorder, *nextCall) {
	if markNonTraffic {
		util.GetRequestStore(req).IsKnownNonTraffic = true
	}
	call := &nextCall{}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call.called = true
		if r.Body != nil {
			b, _ := io.ReadAll(r.Body)
			call.body = string(b)
		}
		w.WriteHeader(http.StatusAccepted)
	})
	rr := httptest.NewRecorder()
	Middleware.MiddlewareHandler(next).ServeHTTP(rr, req)
	return rr, call
}

func addOK(t *testing.T, port int, body string) {
	t.Helper()
	if rr := admin(t, port, "POST", "/validation/add", body); rr.Code != http.StatusOK {
		t.Fatalf("adding %s = %d %s, want 200", body, rr.Code, rr.Body.String())
	}
}

func TestMiddlewareIsNamedAndHasRoutesAndAHandler(t *testing.T) {
	if Middleware.Name != "validation" || Middleware.SetRoutes == nil || Middleware.MiddlewareHandler == nil {
		t.Errorf("middleware = %+v, want one named validation with routes and a handler", Middleware)
	}
}

func TestAddValidationAcceptsOneOrAListInJSONOrYAML(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/one"},"validate":{"headers":[{"name":"X-A","isPresent":true}]}}`)
	addOK(t, port, `[{"match":{"uriPrefix":"/two"},"invalidResponse":{"statusCode":422}},{"match":{"uriPrefix":"/three"},"validResponse":{"payload":"ok"}}]`)
	addOK(t, port, "match:\n  uriPrefix: /four\nvalidate:\n  payload:\n  - hasPaths: ['.id']\n")
	addOK(t, port, "- match:\n    uriPrefix: /five\n  capture:\n    headers:\n      x-id: '{id}'\n")
	rr := admin(t, port, "GET", "/validation", "")
	var listed []map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &listed); err != nil || len(listed) != 5 {
		t.Fatalf("validations = %s (%v), want the 5 that were added", rr.Body.String(), err)
	}
	if got := listed[0]["match"].(map[string]any)["uriPrefix"]; got != "/one" {
		t.Errorf("first validation = %v, want them to be kept in the order that they were added", got)
	}
	if got := listed[4]["match"].(map[string]any)["uriPrefix"]; got != "/five" {
		t.Errorf("last validation = %v", got)
	}
	if admin(t, port, "POST", "/validation/clear", "").Code != http.StatusOK {
		t.Errorf("clearing failed")
	}
	if rr := admin(t, port, "GET", "/validation", ""); strings.TrimSpace(rr.Body.String()) != "[]" {
		t.Errorf("validations after clearing = %s, want none", rr.Body.String())
	}
}

func TestAddValidationRefusesInvalidValidationsAndAddsNone(t *testing.T) {
	port := newPort(t)
	good := `{"match":{"uriPrefix":"/good"},"validResponse":{"payload":"ok"}}`
	bad := map[string]string{
		"empty body":              ``,
		"not a validation":        `"text"`,
		"nothing to do":           `{"match":{"uriPrefix":"/x"}}`,
		"null in a list":          `[` + good + `,null]`,
		"header without a check":  `{"validate":{"headers":[{"name":"X-A"}]}}`,
		"header without a name":   `{"validate":{"headers":[{"isPresent":true}]}}`,
		"payload without a check": `{"validate":{"payload":[{}]}}`,
		"invalid JSON path":       `{"validate":{"payload":[{"hasPaths":["{.a["]}]}}`,
		"invalid body match":      `{"match":{"bodyRegexes":["(unclosed"]},"validResponse":{}}`,
		"invalid capture":         `{"capture":{"headers":{"x":"{a}("}}}`,
		"invalid body capture":    `{"capture":{"bodyRegexes":{"k":"("}}}`,
		"invalid status":          `{"invalidResponse":{"statusCode":42}}`,
		"one bad in a list":       `[` + good + `,{"validate":{"headers":[{"name":"X"}]}}]`,
	}
	for name, body := range bad {
		rr := admin(t, port, "POST", "/validation/add", body)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "Invalid validation") {
			t.Errorf("%s: answer = %d %q, want 400 with the complaint", name, rr.Code, rr.Body.String())
		}
	}
	if got := GetPortValidations(port); len(got) != 0 {
		t.Errorf("%d validations were added by requests that were refused", len(got))
	}
}

func TestMiddlewareWithoutValidationsPassesTheRequestOn(t *testing.T) {
	port := newPort(t)
	rr, call := traffic(port, newRequest(port, "POST", "/anything", "body"), false)
	if !call.called || call.body != "body" || rr.Code != http.StatusAccepted {
		t.Errorf("response = %d, next called %v with %q, want the request to pass", rr.Code, call.called, call.body)
	}
	// and there is nothing after it
	req := newRequest(port, "GET", "/anything", "")
	rr = httptest.NewRecorder()
	Middleware.MiddlewareHandler(nil).ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Errorf("response = %d without a next handler", rr.Code)
	}
}

func TestMiddlewareRespondsWithTheValidResponse(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/api/v"},"validate":{"headers":[{"name":"X-Key","valueIn":["k1","k[0-9]+"]}]},`+
		`"validResponse":{"statusCode":201,"payload":"{\"valid\":true}"},"invalidResponse":{"statusCode":401,"payload":"no key"}}`)
	rr, call := traffic(port, newRequest(port, "GET", "/api/v/items", "", "X-Key", "k42"), false)
	if call.called || rr.Code != 201 || rr.Body.String() != `{"valid":true}` || rr.Header().Get("Content-Type") != "application/json" {
		t.Errorf("valid request: %d %q %q, next called %v, want the valid response", rr.Code, rr.Body.String(), rr.Header().Get("Content-Type"), call.called)
	}
	rr, call = traffic(port, newRequest(port, "GET", "/api/v/items", "", "X-Key", "other"), false)
	if call.called || rr.Code != 401 || rr.Body.String() != "no key" {
		t.Errorf("invalid request: %d %q, next called %v, want the invalid response", rr.Code, rr.Body.String(), call.called)
	}
}

func TestMiddlewareContinuesAfterAValidRequestWithoutAValidResponse(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/api"},"validate":{"headers":[{"name":"X-Key","isPresent":true}]}}`)
	rr, call := traffic(port, newRequest(port, "GET", "/api/x", "", "X-Key", "1"), false)
	if !call.called || rr.Code != http.StatusAccepted {
		t.Errorf("valid request: %d, next called %v, want the request to go on", rr.Code, call.called)
	}
}

func TestMiddlewareRespondsWith400ToAnInvalidRequestWithoutAnInvalidResponse(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/api"},"validate":{"headers":[{"name":"X-Key","isPresent":true}],"payload":[{"hasPaths":[".id"]}]},"validResponse":{"payload":"fine"}}`)
	rr, call := traffic(port, newRequest(port, "POST", "/api/x", `{"name":"a"}`), false)
	if call.called || rr.Code != http.StatusBadRequest {
		t.Fatalf("response = %d, next called %v, want 400", rr.Code, call.called)
	}
	if body := rr.Body.String(); !strings.Contains(body, "header [X-Key] is not present") || !strings.Contains(body, "no field at [.id]") {
		t.Errorf("body = %q, want the reasons", body)
	}
	if rr.Header().Get("Content-Type") != "application/json" {
		t.Errorf("content type = %q, want JSON", rr.Header().Get("Content-Type"))
	}
	// the report names the conditions that failed
	report := &payload.ValidationFailureReport{}
	if err := json.Unmarshal(rr.Body.Bytes(), report); err != nil {
		t.Fatalf("body %q is not the report of the failures: %v", rr.Body.String(), err)
	}
	if report.Error != "Request validation failed" || report.Validation != 1 || len(report.Failures) != 2 {
		t.Fatalf("report = %+v, want the first validation and 2 failures", report)
	}
	if f := report.Failures[0]; f.Type != "header" || f.Index != 1 || f.Name != "X-Key" || f.Condition != "isPresent" || f.Expected != "present" || f.Actual != "absent" {
		t.Errorf("failure 1 = %+v, want the isPresent condition of the header X-Key", f)
	}
	if f := report.Failures[1]; f.Type != "payload" || f.Index != 1 || f.Condition != "hasPaths" || f.Path != ".id" {
		t.Errorf("failure 2 = %+v, want the hasPaths condition of the payload at .id", f)
	}
	rr, call = traffic(port, newRequest(port, "POST", "/api/x", `{"id":1}`, "X-Key", "1"), false)
	if call.called || rr.Code != http.StatusOK || rr.Body.String() != "fine" {
		t.Errorf("valid request: %d %q, next called %v, want the valid response", rr.Code, rr.Body.String(), call.called)
	}
}

func TestMiddlewareAppliesOnlyTheValidationsThatMatch(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/api","headers":{"X-Tenant":"acme"},"queries":{"v":"2"}},"validate":{"headers":[{"name":"X-Key","isPresent":true}]}}`)
	tests := []struct {
		name string
		req  *http.Request
		next bool
	}{
		{"another URI", newRequest(port, "GET", "/other?v=2", "", "X-Tenant", "acme"), true},
		{"another header value", newRequest(port, "GET", "/api?v=2", "", "X-Tenant", "other"), true},
		{"another query value", newRequest(port, "GET", "/api?v=3", "", "X-Tenant", "acme"), true},
		{"all of it and not valid", newRequest(port, "GET", "/api?v=2", "", "X-Tenant", "acme"), false},
		{"all of it and valid", newRequest(port, "GET", "/api?v=2", "", "X-Tenant", "acme", "X-Key", "1"), true},
	}
	for _, tt := range tests {
		if _, call := traffic(port, tt.req, false); call.called != tt.next {
			t.Errorf("%s: next called = %v, want %v", tt.name, call.called, tt.next)
		}
	}
}

func TestMiddlewareMatchesTheBody(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/orders","bodyRegexes":["\"type\"","gift"]},"validResponse":{"statusCode":202,"payload":"gift order"}}`)
	rr, call := traffic(port, newRequest(port, "POST", "/orders", `{"type":"gift"}`), false)
	if call.called || rr.Code != 202 {
		t.Errorf("a gift order: %d, next called %v, want the valid response", rr.Code, call.called)
	}
	rr, call = traffic(port, newRequest(port, "POST", "/orders", `{"type":"regular"}`), false)
	if !call.called || call.body != `{"type":"regular"}` {
		t.Errorf("a regular order: next called %v with %q, want it to get the request with its body", call.called, call.body)
	}
}

func TestMiddlewareStopsAtTheFirstValidationThatResponds(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `[
	  {"match":{"uriPrefix":"/seq"},"validate":{"headers":[{"name":"X-One","isPresent":true}]}},
	  {"match":{"uriPrefix":"/seq"},"validate":{"headers":[{"name":"X-Two","isPresent":true}]},"invalidResponse":{"statusCode":418,"payload":"two"}},
	  {"match":{"uriPrefix":"/seq"},"validResponse":{"statusCode":200,"payload":"three"}},
	  {"match":{"uriPrefix":"/seq"},"validResponse":{"statusCode":200,"payload":"four"}}
	]`)
	rr, call := traffic(port, newRequest(port, "GET", "/seq", "", "X-One", "1"), false)
	if call.called || rr.Code != 418 || rr.Body.String() != "two" {
		t.Errorf("second validation fails: %d %q, next called %v, want its invalid response", rr.Code, rr.Body.String(), call.called)
	}
	rr, call = traffic(port, newRequest(port, "GET", "/seq", "", "X-One", "1", "X-Two", "2"), false)
	if call.called || rr.Code != 200 || rr.Body.String() != "three" {
		t.Errorf("all pass: %d %q, next called %v, want the first valid response that is defined", rr.Code, rr.Body.String(), call.called)
	}
	rr, call = traffic(port, newRequest(port, "GET", "/seq", ""), false)
	if call.called || rr.Code != http.StatusBadRequest {
		t.Errorf("the first validation fails: %d, next called %v, want 400", rr.Code, call.called)
	}
}

func TestMiddlewareLeavesTheBodyForTheHandlersThatFollow(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/body"},"validate":{"payload":[{"hasPathValues":[[".id","7"]]}]},"capture":{"bodyPaths":["id={.id}"]}}`)
	_, call := traffic(port, newRequest(port, "POST", "/body", `{"id":7}`), false)
	if !call.called || call.body != `{"id":7}` {
		t.Errorf("next called %v with %q, want it to read the body that was validated", call.called, call.body)
	}
}

func TestMiddlewareLeavesAdminAndNonTrafficRequestsAlone(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"invalidResponse":{"statusCode":503},"validate":{"headers":[{"name":"X-Never","isPresent":true}]}}`)
	if rr, call := traffic(port, newRequest(port, "GET", "/anything", ""), false); call.called || rr.Code != 503 {
		t.Fatalf("traffic: %d, next called %v, want the invalid response", rr.Code, call.called)
	}
	if rr, call := traffic(port, newRequest(port, "GET", "/anything", ""), true); !call.called || rr.Code != http.StatusAccepted {
		t.Errorf("non-traffic: %d, next called %v, want it to pass", rr.Code, call.called)
	}
	// the admin API must work to clear a validation that answers everything
	if rr := admin(t, port, "POST", "/validation/clear", ""); rr.Code != http.StatusOK {
		t.Errorf("clear = %d", rr.Code)
	}
	if _, call := traffic(port, newRequest(port, "GET", "/anything", ""), false); !call.called {
		t.Errorf("the request did not pass after the validations were cleared")
	}
}

func TestValidationsAreOfThePortThatTheyWereAddedTo(t *testing.T) {
	port1, port2 := newPort(t), newPort(t)
	addOK(t, port1, `{"invalidResponse":{"statusCode":503},"validate":{"headers":[{"name":"X-Never","isPresent":true}]}}`)
	if _, call := traffic(port1, newRequest(port1, "GET", "/x", ""), false); call.called {
		t.Errorf("the validation of the port did not apply to it")
	}
	if _, call := traffic(port2, newRequest(port2, "GET", "/x", ""), false); !call.called {
		t.Errorf("the validation of a port applied to another port")
	}
	if got := admin(t, port2, "GET", "/validation", "").Body.String(); strings.TrimSpace(got) != "[]" {
		t.Errorf("the validations of the other port = %s", got)
	}
}

func TestMiddlewareCapturesIntoANewMemoryContextForEachRequest(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/users/{userId}","headers":{"X-Tenant":"{tenant}"}},`+
		`"capture":{"headers":{"Authorization":"Bearer {token}"},"queries":{"page":"{page}"},"bodyPaths":["name={.name}"],"bodyRegexes":{"ref":"ref-(\\d+)"}},`+
		`"validate":{"headers":[{"name":"Authorization","isPresent":true}]}}`)
	for i, token := range []string{"t1", "t2"} {
		_, call := traffic(port, newRequest(port, "POST", "/users/9?page=3", `{"name":"alice","note":"ref-`+string(rune('5'+i))+`"}`,
			"X-Tenant", "acme", "Authorization", "Bearer "+token), false)
		if !call.called {
			t.Fatalf("request %d did not go on", i)
		}
	}
	// a request that doesn't match, and one that has nothing to capture, store nothing
	traffic(port, newRequest(port, "POST", "/elsewhere", `{}`, "Authorization", "Bearer x"), false)
	contexts := memory.GetMemoryManager(port).GetContexts()
	if len(contexts) != 2 {
		t.Fatalf("contexts = %v, want one for each request that matched", contexts)
	}
	namePattern := regexp.MustCompile(`^\d+-\d{8}T\d{6}\.\d{3}Z$`)
	tokens := map[string]bool{}
	for name, mem := range contexts {
		if !namePattern.MatchString(name) || mem.Context != name {
			t.Errorf("context %q (named %q), want a number and a timestamp as the name", name, mem.Context)
		}
		items := mem.Items
		if items["userId"] != "9" || items["tenant"] != "acme" || items["page"] != "3" || items["name"] != "alice" || items["ref"] != "5" && items["ref"] != "6" {
			t.Errorf("captured into %s = %v", name, items)
		}
		tokens[items["token"]] = true
	}
	if !tokens["t1"] || !tokens["t2"] {
		t.Errorf("tokens = %v, want each request in a context of its own", tokens)
	}
}

func TestMiddlewareCapturesFromRequestsThatAreNotValidToo(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/c"},"capture":{"headers":{"X-Id":"{id}"}},"validate":{"headers":[{"name":"X-Key","isPresent":true}]}}`)
	rr, call := traffic(port, newRequest(port, "GET", "/c", "", "X-Id", "77"), false)
	if call.called || rr.Code != http.StatusBadRequest {
		t.Fatalf("response = %d, next called %v, want 400", rr.Code, call.called)
	}
	contexts := memory.GetMemoryManager(port).GetContexts()
	if len(contexts) != 1 {
		t.Fatalf("contexts = %v, want the capture of the request that was not valid", contexts)
	}
	for _, mem := range contexts {
		if mem.Items["id"] != "77" {
			t.Errorf("captured = %v", mem.Items)
		}
	}
}

func TestMiddlewareCreatesNoContextWhenNothingIsCaptured(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/c"},"capture":{"headers":{"X-Id":"{id}"}}}`)
	traffic(port, newRequest(port, "GET", "/c", ""), false)
	if contexts := memory.GetMemoryManager(port).GetContexts(); len(contexts) != 0 {
		t.Errorf("contexts = %v, want none", contexts)
	}
}

func TestMiddlewareConcurrentlyWithChangesToTheValidations(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/race"},"capture":{"headers":{"X-Id":"{id}"}},"validate":{"headers":[{"name":"X-Id","isPresent":true}]}}`)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if i%4 == 0 {
					admin(t, port, "POST", "/validation/add", `{"validResponse":{"payload":"x"},"match":{"uriPrefix":"/nothing-here"}}`)
					continue
				}
				traffic(port, newRequest(port, "GET", "/race", "", "X-Id", "1"), false)
			}
		}(i)
	}
	wg.Wait()
}

func TestMiddlewareReportsWhichValidationTheRequestFailed(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/api"},"validate":{"headers":[{"name":"X-Key","isPresent":true}]},"validResponse":{"statusCode":202}}`)
	addOK(t, port, `{"match":{"uriPrefix":"/api/b"},"validate":{"payload":[{"hasPathValues":[[".kind","a|b"]]}]}}`)
	// the first validation applies to the request too, and the key that it needs is missing
	rr, call := traffic(port, newRequest(port, "POST", "/api/b", `{"kind":"c"}`), false)
	if call.called || rr.Code != http.StatusBadRequest {
		t.Fatalf("response = %d, next called %v, want 400 for the first validation, which the missing key fails", rr.Code, call.called)
	}
	report := &payload.ValidationFailureReport{}
	if err := json.Unmarshal(rr.Body.Bytes(), report); err != nil {
		t.Fatal(err)
	}
	if report.Validation != 1 || len(report.Failures) != 1 || report.Failures[0].Condition != "isPresent" {
		t.Errorf("report = %+v, want the first validation to be the one that failed", report)
	}
	// a request that passes the first validation (it has no valid response, so the request goes on to the second one)
	port = newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/api"},"validate":{"headers":[{"name":"X-Key","isPresent":true}]}}`)
	addOK(t, port, `{"match":{"uriPrefix":"/api/b"},"validate":{"payload":[{"hasPathValues":[[".kind","a|b"]]}]}}`)
	rr, call = traffic(port, newRequest(port, "POST", "/api/b", `{"kind":"c"}`, "X-Key", "1"), false)
	if call.called || rr.Code != http.StatusBadRequest {
		t.Fatalf("response = %d, next called %v, want 400 for the second validation", rr.Code, call.called)
	}
	report = &payload.ValidationFailureReport{}
	if err := json.Unmarshal(rr.Body.Bytes(), report); err != nil {
		t.Fatal(err)
	}
	if report.Validation != 2 || len(report.Failures) != 1 {
		t.Fatalf("report = %+v, want the second validation to be the one that failed", report)
	}
	if f := report.Failures[0]; f.Type != "payload" || f.Condition != "hasPathValues" || f.Path != ".kind" || f.Expected != "a|b" || f.Actual != "c" {
		t.Errorf("failure = %+v, want the value at .kind that is c and not a|b", f)
	}
}

func TestAddValidationsAddsAllOrNone(t *testing.T) {
	port := newPort(t)
	mk := func(prefix string) *payload.Validation {
		return &payload.Validation{Match: &payload.RequestMatch{URIPrefix: prefix}, Validate: &payload.RequestValidation{Headers: []*payload.HeaderValidation{{Name: "X-A", IsPresent: true}}}}
	}
	a, b := mk("/a"), mk("/b")
	if err := AddValidations(port, []*payload.Validation{a, b}); err != nil {
		t.Fatal(err)
	}
	if got := GetPortValidations(port); len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("validations = %v, want the two that were added, in order", got)
	}
	bad := &payload.Validation{Validate: &payload.RequestValidation{Headers: []*payload.HeaderValidation{{Name: "X-B"}}}}
	for name, list := range map[string][]*payload.Validation{
		"one that is not valid":   {mk("/c"), bad},
		"one that is null":        {mk("/c"), nil},
		"one that has no content": {mk("/c"), {}},
	} {
		if err := AddValidations(port, list); err == nil || !strings.Contains(err.Error(), "validation 2") {
			t.Errorf("%s: err = %v, want the second validation to be named", name, err)
		}
		if got := GetPortValidations(port); len(got) != 2 {
			t.Fatalf("%s: validations = %d, want none to be added when one is not valid", name, len(got))
		}
	}
}

func TestRemoveValidationsRemovesOnlyTheOnesGiven(t *testing.T) {
	port := newPort(t)
	mk := func(prefix string) *payload.Validation {
		return &payload.Validation{Match: &payload.RequestMatch{URIPrefix: prefix}, Validate: &payload.RequestValidation{Headers: []*payload.HeaderValidation{{Name: "X-A", IsPresent: true}}}}
	}
	a, b, c := mk("/a"), mk("/b"), mk("/c")
	if err := AddValidations(port, []*payload.Validation{a, b}); err != nil {
		t.Fatal(err)
	}
	if err := AddValidations(port, []*payload.Validation{c}); err != nil {
		t.Fatal(err)
	}
	before := GetPortValidations(port)
	RemoveValidations(port, []*payload.Validation{b, mk("/c"), nil})
	if got := GetPortValidations(port); len(got) != 2 || got[0] != a || got[1] != c {
		t.Errorf("validations = %v, want a and c: an equal validation that was not added is not the one that was", got)
	}
	if len(before) != 3 {
		t.Errorf("the list that was got before the removal changed: %v", before)
	}
	RemoveValidations(port, nil)
	RemoveValidations(port, []*payload.Validation{a, c})
	if got := GetPortValidations(port); len(got) != 0 {
		t.Errorf("validations = %v, want none", got)
	}
	RemoveValidations(port, []*payload.Validation{a})
	if err := AddValidations(port, []*payload.Validation{a}); err != nil {
		t.Fatal(err)
	}
	ClearAllValidations(port)
	if got := GetPortValidations(port); len(got) != 0 {
		t.Errorf("validations = %v, want them all to be cleared", got)
	}
}

// onlyContext returns the one context that the port has in memory.
func onlyContext(t *testing.T, port int) *memory.Memory {
	t.Helper()
	contexts := memory.GetMemoryManager(port).GetContexts()
	if len(contexts) != 1 {
		t.Fatalf("contexts = %v, want one", contexts)
	}
	for _, mem := range contexts {
		return mem
	}
	return nil
}

func TestMiddlewareStoresThePayloadAndTheReasonsOfAnInvalidRequest(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/api"},"validate":{"headers":[{"name":"X-Key","isPresent":true}],"payload":[{"hasPaths":[".id"],"hasPathValues":[[".kind","a|b"]]}]}}`)
	body := `{"name":"alice","kind":"c"}`
	rr, call := traffic(port, newRequest(port, "POST", "/api/x?q=1", body), false)
	if call.called || rr.Code != http.StatusBadRequest {
		t.Fatalf("response = %d, next called %v, want 400", rr.Code, call.called)
	}
	mem := onlyContext(t, port)
	items := mem.Items
	if items[MemoryKeyInvalidPayload] != body {
		t.Errorf("payload = %q, want the body of the request", items[MemoryKeyInvalidPayload])
	}
	reason := items[MemoryKeyInvalidReason]
	for _, want := range []string{"header [X-Key] is not present", "payload has no field at [.id]", "payload field [.kind] has value [c], not [a|b]"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason = %q, want it to have %q", reason, want)
		}
	}
	var failures []*payload.ValidationFailure
	if err := json.Unmarshal([]byte(items[MemoryKeyInvalidFailures]), &failures); err != nil || len(failures) != 3 {
		t.Fatalf("failures = %q, %v, want the 3 conditions that failed", items[MemoryKeyInvalidFailures], err)
	}
	if failures[0].Type != "header" || failures[0].Condition != "isPresent" || failures[2].Path != ".kind" || failures[2].Actual != "c" {
		t.Errorf("failures = %+v %+v %+v", failures[0], failures[1], failures[2])
	}
	if items[MemoryKeyInvalidRequest] != "POST /api/x?q=1" || items[MemoryKeyInvalidValidation] != "1" {
		t.Errorf("request = %q, validation = %q", items[MemoryKeyInvalidRequest], items[MemoryKeyInvalidValidation])
	}
	// what the response reports is what is kept
	report := &payload.ValidationFailureReport{}
	if err := json.Unmarshal(rr.Body.Bytes(), report); err != nil || len(report.Failures) != len(failures) {
		t.Errorf("report = %s, %v", rr.Body.String(), err)
	}
}

func TestMiddlewareStoresNothingForARequestThatIsValidAndHasNothingToCapture(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/api"},"validate":{"headers":[{"name":"X-Key","isPresent":true}]}}`)
	traffic(port, newRequest(port, "POST", "/api/x", `{"a":1}`, "X-Key", "k"), false)
	if contexts := memory.GetMemoryManager(port).GetContexts(); len(contexts) != 0 {
		t.Errorf("contexts = %v, want none for a request that is valid", contexts)
	}
}

func TestMiddlewareKeepsThePayloadOfAnInvalidRequestWithItsCaptures(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/c"},"capture":{"headers":{"X-Id":"{id}"},"bodyPaths":["name={.name}"]},`+
		`"validate":{"headers":[{"name":"X-Key","isPresent":true}]},"invalidResponse":{"statusCode":401}}`)
	traffic(port, newRequest(port, "POST", "/c", `{"name":"alice"}`, "X-Id", "77"), false)
	items := onlyContext(t, port).Items
	if items["id"] != "77" || items["name"] != "alice" || items[MemoryKeyInvalidPayload] != `{"name":"alice"}` || !strings.Contains(items[MemoryKeyInvalidReason], "X-Key") {
		t.Errorf("items = %v, want the captures with the payload and the reason, in the one context of the request", items)
	}
	// a request that is valid has its captures, and nothing of what is not valid
	port = newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/c"},"capture":{"headers":{"X-Id":"{id}"}},"validate":{"headers":[{"name":"X-Key","isPresent":true}]}}`)
	traffic(port, newRequest(port, "POST", "/c", `{"name":"alice"}`, "X-Id", "78", "X-Key", "k"), false)
	for k := range onlyContext(t, port).Items {
		if strings.HasPrefix(k, "invalid.") {
			t.Errorf("a request that is valid has %q", k)
		}
	}
}

func TestMiddlewareStoresThePayloadWhenOnlyTheHeadersAreValidated(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/h"},"validate":{"headers":[{"name":"X-Key","valueIn":["k1"]}]},"invalidResponse":{"statusCode":403}}`)
	traffic(port, newRequest(port, "PUT", "/h", "plain text body", "X-Key", "other"), false)
	items := onlyContext(t, port).Items
	if items[MemoryKeyInvalidPayload] != "plain text body" || !strings.Contains(items[MemoryKeyInvalidReason], "is not one of") {
		t.Errorf("items = %v, want the body and the reason of a header that is not valid", items)
	}
}

func TestMiddlewareTellsWhichValidationTheStoredRequestFailed(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/p"},"validate":{"headers":[{"name":"X-A","isPresent":true}]}}`)
	addOK(t, port, `{"match":{"uriPrefix":"/p"},"validate":{"headers":[{"name":"X-B","isPresent":true}]}}`)
	traffic(port, newRequest(port, "GET", "/p", "", "X-A", "1"), false)
	items := onlyContext(t, port).Items
	if items[MemoryKeyInvalidValidation] != "2" || !strings.Contains(items[MemoryKeyInvalidReason], "X-B") {
		t.Errorf("items = %v, want the second validation to be the one that is stored as failed", items)
	}
}

func TestStoredPayloadIsCutAtTheLimit(t *testing.T) {
	small := strings.Repeat("a", MaxStoredPayloadSize)
	if got := storedPayload(small); got != small {
		t.Errorf("a payload of the limit was changed (%d bytes)", len(got))
	}
	large := strings.Repeat("a", MaxStoredPayloadSize+10)
	got := storedPayload(large)
	if !strings.HasPrefix(got, small) || !strings.HasSuffix(got, "[cut: 65536 of 65546 bytes are kept]") {
		t.Errorf("cut payload = ...%q", got[len(got)-60:])
	}
	// a cut is not made inside a character: é is two bytes, and the limit falls between them
	multi := "x" + strings.Repeat("é", MaxStoredPayloadSize)
	got = storedPayload(multi)
	if !utf8.ValidString(got) || !strings.Contains(got, "[cut: 65536 of") && !strings.Contains(got, "[cut: 65535 of") {
		t.Errorf("cut payload is not valid text, or lacks the note: %q", got[len(got)-60:])
	}
}

func TestMiddlewareStoresACutPayloadOfALargeRequest(t *testing.T) {
	port := newPort(t)
	addOK(t, port, `{"match":{"uriPrefix":"/big"},"validate":{"headers":[{"name":"X-Key","isPresent":true}]}}`)
	body := strings.Repeat("z", MaxStoredPayloadSize*2)
	traffic(port, newRequest(port, "POST", "/big", body), false)
	stored := onlyContext(t, port).Items[MemoryKeyInvalidPayload]
	if len(stored) >= len(body) || !strings.HasPrefix(stored, strings.Repeat("z", MaxStoredPayloadSize)) || !strings.Contains(stored, "bytes are kept") {
		t.Errorf("stored payload has %d bytes of the %d, want it cut at the limit, with a note", len(stored), len(body))
	}
}
