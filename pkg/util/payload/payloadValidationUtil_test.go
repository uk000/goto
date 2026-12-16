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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func mustInit(t *testing.T, v interface{ Init() error }) {
	t.Helper()
	if err := v.Init(); err != nil {
		t.Fatal(err)
	}
}

func TestHeaderValidation(t *testing.T) {
	tests := []struct {
		name    string
		hv      *HeaderValidation
		headers http.Header
		want    bool
	}{
		{"present", &HeaderValidation{Name: "X-A", IsPresent: true}, http.Header{"X-A": {"1"}}, true},
		{"present in another case", &HeaderValidation{Name: "x-a", IsPresent: true}, http.Header{"X-A": {"1"}}, true},
		{"absent", &HeaderValidation{Name: "X-A", IsPresent: true}, http.Header{"X-B": {"1"}}, false},
		{"inverted present", &HeaderValidation{Name: "X-A", IsPresent: true, Invert: true}, http.Header{"X-A": {"1"}}, false},
		{"inverted absent", &HeaderValidation{Name: "X-A", IsPresent: true, Invert: true}, nil, true},
		{"value in", &HeaderValidation{Name: "X-A", ValueIn: []string{"a", "b"}}, http.Header{"X-A": {"b"}}, true},
		{"value not in", &HeaderValidation{Name: "X-A", ValueIn: []string{"a", "b"}}, http.Header{"X-A": {"c"}}, false},
		{"value is not a part of another value", &HeaderValidation{Name: "X-A", ValueIn: []string{"prod"}}, http.Header{"X-A": {"production"}}, false},
		{"value by regex", &HeaderValidation{Name: "X-A", ValueIn: []string{"v[0-9]+", "x"}}, http.Header{"X-A": {"v12"}}, true},
		{"regex is not a part of the value", &HeaderValidation{Name: "X-A", ValueIn: []string{"v[0-9]+"}}, http.Header{"X-A": {"v12x"}}, false},
		{"value that is not a regex is compared as it is", &HeaderValidation{Name: "X-A", ValueIn: []string{"a(b"}}, http.Header{"X-A": {"a(b"}}, true},
		{"one of the values of the header", &HeaderValidation{Name: "X-A", ValueIn: []string{"b"}}, http.Header{"X-A": {"a", "b"}}, true},
		{"value in a header that is absent", &HeaderValidation{Name: "X-A", ValueIn: []string{"a"}}, nil, false},
		{"present and value in", &HeaderValidation{Name: "X-A", IsPresent: true, ValueIn: []string{"a"}}, http.Header{"X-A": {"a"}}, true},
		{"inverted value in", &HeaderValidation{Name: "X-A", ValueIn: []string{"a"}, Invert: true}, http.Header{"X-A": {"a"}}, false},
		{"inverted value not in", &HeaderValidation{Name: "X-A", ValueIn: []string{"a"}, Invert: true}, http.Header{"X-A": {"z"}}, true},
	}
	for _, tt := range tests {
		mustInit(t, tt.hv)
		if got, failure := tt.hv.Check(tt.headers); got != tt.want || (!got && (failure == nil || failure.Reason == "")) || (got && failure != nil) {
			t.Errorf("%s: Check = %v (%+v), want %v with the failure when it fails and none when it passes", tt.name, got, failure, tt.want)
		}
	}
}

func TestHeaderValidationInitRefusesWhatHasNothingToValidate(t *testing.T) {
	for _, hv := range []*HeaderValidation{{}, {Name: "  ", IsPresent: true}, {Name: "X-A"}} {
		if err := hv.Init(); err == nil {
			t.Errorf("%+v was accepted", hv)
		}
	}
}

func TestPayloadValidation(t *testing.T) {
	body := `{"user":{"id":42,"name":"alice","tags":["a","b"]},"ok":true,"empty":""}`
	tests := []struct {
		name string
		pv   *PayloadValidation
		body string
		want bool
	}{
		{"present", &PayloadValidation{IsPresent: true}, body, true},
		{"not present", &PayloadValidation{IsPresent: true}, "  \n", false},
		{"inverted not present", &PayloadValidation{IsPresent: true, Invert: true}, "", true},
		{"has paths", &PayloadValidation{HasPaths: []string{".user.id", "{.user.name}", "ok", "$.user.tags[1]"}}, body, true},
		{"a path is missing", &PayloadValidation{HasPaths: []string{".user.id", ".user.email"}}, body, false},
		{"a path of a field that is empty", &PayloadValidation{HasPaths: []string{".empty"}}, body, true},
		{"inverted path missing", &PayloadValidation{HasPaths: []string{".user.email"}, Invert: true}, body, true},
		{"has path values", &PayloadValidation{HasPathValues: [][2]string{{".user.id", "42"}, {".user.name", "al.*"}, {".ok", "true"}}}, body, true},
		{"a value differs", &PayloadValidation{HasPathValues: [][2]string{{".user.id", "42"}, {".user.name", "bob"}}}, body, false},
		{"a value is only a part of the field", &PayloadValidation{HasPathValues: [][2]string{{".user.name", "alic"}}}, body, false},
		{"the path of a value is missing", &PayloadValidation{HasPathValues: [][2]string{{".user.email", ".*"}}}, body, false},
		{"object value", &PayloadValidation{HasPathValues: [][2]string{{".user.tags", `["a","b"]`}}}, body, true},
		{"paths and values", &PayloadValidation{HasPaths: []string{".user"}, HasPathValues: [][2]string{{".ok", "true"}}}, body, true},
		{"yaml", &PayloadValidation{HasPathValues: [][2]string{{".user.name", "bob"}}}, "user:\n  name: bob\n", true},
		{"not a payload", &PayloadValidation{HasPaths: []string{".a"}}, "", false},
		{"text", &PayloadValidation{HasPaths: []string{".a"}}, "just text", false},
		{"inverted values", &PayloadValidation{HasPathValues: [][2]string{{".ok", "false"}}, Invert: true}, body, true},
		{"top level array", &PayloadValidation{HasPathValues: [][2]string{{"[1].a", "2"}}}, `[{"a":1},{"a":2}]`, true},
	}
	for _, tt := range tests {
		mustInit(t, tt.pv)
		if got, failures := tt.pv.Check(tt.body); got != tt.want || (!got && (len(failures) == 0 || failures[0].Reason == "")) || (got && len(failures) != 0) {
			t.Errorf("%s: Check = %v (%+v), want %v with the failures when it fails and none when it passes", tt.name, got, failures, tt.want)
		}
	}
}

func TestPayloadValidationInitReportsWhatIsNotValid(t *testing.T) {
	for name, pv := range map[string]*PayloadValidation{
		"nothing to validate": {},
		"path":                {HasPaths: []string{".a[?("}},
		"path of a value":     {HasPathValues: [][2]string{{"{.a", "x"}}},
	} {
		if err := pv.Init(); err == nil {
			t.Errorf("%s: was accepted", name)
		}
	}
}

func TestRequestValidationCheckAppliesAllValidations(t *testing.T) {
	rv := &RequestValidation{
		Headers: []*HeaderValidation{{Name: "X-A", IsPresent: true}, {Name: "X-B", ValueIn: []string{"b"}}},
		Payload: []*PayloadValidation{{HasPaths: []string{".id"}}},
	}
	mustInit(t, rv)
	reads := 0
	bodyOf := func() string { reads++; return `{"id":1}` }
	if ok, failures := rv.Check(http.Header{"X-A": {"1"}, "X-B": {"b"}}, bodyOf); !ok || len(failures) != 0 || reads != 1 {
		t.Errorf("Check = %v, %v (body read %d times), want a request that passes all", ok, failures, reads)
	}
	ok, failures := rv.Check(http.Header{"X-B": {"x"}}, func() string { return "{}" })
	if ok || len(failures) != 3 {
		t.Errorf("Check = %v, %v, want all three validations to be reported", ok, failures)
	}
	headersOnly := &RequestValidation{Headers: []*HeaderValidation{{Name: "X-A", IsPresent: true}}}
	mustInit(t, headersOnly)
	if headersOnly.NeedsBody() || !rv.NeedsBody() {
		t.Errorf("NeedsBody is not true for the validations of the body only")
	}
	headersOnly.Check(http.Header{"X-A": {"1"}}, func() string { t.Error("the body was read for validations of headers"); return "" })
	if ok, _ := (*RequestValidation)(nil).Check(nil, nil); !ok {
		t.Errorf("a request is not valid without validations")
	}
}

func TestRequestValidationInitReportsWhichValidationIsNotValid(t *testing.T) {
	rv := &RequestValidation{Headers: []*HeaderValidation{{Name: "X-A", IsPresent: true}, {Name: "X-B"}}}
	if err := rv.Init(); err == nil || !strings.Contains(err.Error(), "header validation 2") {
		t.Errorf("err = %v, want the second header validation to be named", err)
	}
	rv = &RequestValidation{Payload: []*PayloadValidation{nil}}
	if err := rv.Init(); err == nil || !strings.Contains(err.Error(), "payload validation 1") {
		t.Errorf("err = %v, want the null validation to be named", err)
	}
}

func TestValidationInitPreparesTheMatchTheCaptureAndTheValidations(t *testing.T) {
	v := &Validation{
		Match:           &RequestMatch{URIPrefix: "/v/{id}", Headers: map[string]string{"X-User": "{user}"}},
		Validate:        &RequestValidation{Headers: []*HeaderValidation{{Name: "X-A", IsPresent: true}}},
		Capture:         &RequestCapture{Queries: map[string]string{"page": "{page}"}},
		InvalidResponse: &RequestValidationResponse{StatusCode: 422, Payload: "no"},
	}
	if err := v.Init(nil); err != nil {
		t.Fatal(err)
	}
	if !v.Matches("/v/7", http.Header{"X-User": {"u"}}, nil, nil) || v.Matches("/other", http.Header{"X-User": {"u"}}, nil, nil) {
		t.Errorf("the match is not applied")
	}
	if v.Capture.headerCaptureKeys["x-user"] == nil {
		t.Errorf("the header that the match captures is not in the capture")
	}
	if ok, _ := v.Check(http.Header{"X-A": {"1"}}, nil); !ok {
		t.Errorf("a request that has the header is not valid")
	}
	if v.NeedsBody() {
		t.Errorf("the validation needs no body")
	}
	if !needsBody(t, &Validation{Match: &RequestMatch{BodyRegexes: []string{"x"}}}) {
		t.Errorf("the validation of a body match needs the body")
	}
	if !needsBody(t, &Validation{Capture: &RequestCapture{BodyPaths: []string{"a={.a}"}}}) {
		t.Errorf("the validation of a body capture needs the body")
	}
	if !needsBody(t, &Validation{Validate: &RequestValidation{Payload: []*PayloadValidation{{IsPresent: true}}}}) {
		t.Errorf("the validation of the payload needs the body")
	}
	if ok, failures := (&Validation{}).Check(nil, nil); !ok || len(failures) != 0 {
		t.Errorf("a validation of nothing failed: %v", failures)
	}
	if !(&Validation{}).Matches("/anything", nil, nil, nil) {
		t.Errorf("a validation without a match does not apply to all requests")
	}
}

// needsBody prepares the validation and tells if it needs the body.
func needsBody(t *testing.T, v *Validation) bool {
	t.Helper()
	if err := v.Init(nil); err != nil {
		t.Fatal(err)
	}
	return v.NeedsBody()
}

func TestValidationInitReportsWhatIsNotValid(t *testing.T) {
	tests := map[string]*Validation{
		"capture":          {Capture: &RequestCapture{BodyRegexes: map[string]string{"k": "("}}},
		"validation":       {Validate: &RequestValidation{Headers: []*HeaderValidation{{Name: "X"}}}},
		"match":            {Match: &RequestMatch{BodyRegexes: []string{"("}}},
		"valid status":     {ValidResponse: &RequestValidationResponse{StatusCode: 99}},
		"invalid status":   {InvalidResponse: &RequestValidationResponse{StatusCode: 600}},
		"match with query": {Match: &RequestMatch{Queries: map[string]string{"q": "{q}("}}, Capture: &RequestCapture{}},
	}
	for name, v := range tests {
		if err := v.Init(nil); err == nil {
			t.Errorf("%s: an invalid validation was accepted", name)
		}
	}
}

func TestRequestValidationResponseSend(t *testing.T) {
	tests := []struct {
		name        string
		r           *RequestValidationResponse
		defaultCode int
		wantCode    int
		wantType    string
		wantBody    string
	}{
		{"JSON with the default status", &RequestValidationResponse{Payload: `{"ok":true}`}, 200, 200, "application/json", `{"ok":true}`},
		{"text with a status", &RequestValidationResponse{StatusCode: 422, Payload: "bad input"}, 400, 422, "text/plain; charset=utf-8", "bad input"},
		{"given content type", &RequestValidationResponse{Payload: "a: 1", ContentType: "application/yaml"}, 200, 200, "application/yaml", "a: 1"},
		{"no payload", &RequestValidationResponse{StatusCode: 204}, 200, 204, "text/plain; charset=utf-8", ""},
	}
	for _, tt := range tests {
		rr := httptest.NewRecorder()
		tt.r.Send(rr, tt.defaultCode)
		if rr.Code != tt.wantCode || rr.Header().Get("Content-Type") != tt.wantType || rr.Body.String() != tt.wantBody {
			t.Errorf("%s: sent %d %q %q, want %d %q %q", tt.name, rr.Code, rr.Header().Get("Content-Type"), rr.Body.String(), tt.wantCode, tt.wantType, tt.wantBody)
		}
	}
}

func TestHeaderValidationRecordsTheConditionThatFailed(t *testing.T) {
	absent := &HeaderValidation{Name: "X-A", IsPresent: true, ValueIn: []string{"a", "b"}}
	mustInit(t, absent)
	_, f := absent.Check(http.Header{"X-B": {"1"}})
	if f == nil || f.Type != ValidationTypeHeader || f.Name != "X-A" || f.Condition != ConditionIsPresent || f.Expected != "present" || f.Actual != "absent" {
		t.Errorf("failure of an absent header = %+v, want the isPresent condition of the header", f)
	}
	_, f = absent.Check(http.Header{"X-A": {"c", "d"}})
	if f == nil || f.Condition != ConditionValueIn || !reflect.DeepEqual(f.Expected, []string{"a", "b"}) || !reflect.DeepEqual(f.Actual, []string{"c", "d"}) {
		t.Errorf("failure of a value that is not in = %+v, want the valueIn condition with the values that were expected and found", f)
	}
	inverted := &HeaderValidation{Name: "X-A", IsPresent: true, Invert: true}
	mustInit(t, inverted)
	_, f = inverted.Check(http.Header{"X-A": {"1"}})
	if f == nil || f.Condition != ConditionInvert || f.Name != "X-A" || f.Reason == "" {
		t.Errorf("failure of a validation that was meant to fail = %+v, want the invert condition", f)
	}
}

func TestPayloadValidationRecordsEveryConditionThatFailed(t *testing.T) {
	pv := &PayloadValidation{
		HasPaths:      []string{".id", ".name", ".user"},
		HasPathValues: [][2]string{{".type", "foo|bar"}, {".kind", "x"}, {".count", "1"}},
	}
	mustInit(t, pv)
	ok, failures := pv.Check(`{"user":{},"type":"baz","count":1}`)
	if ok {
		t.Fatalf("a payload that fails the validation passed")
	}
	type want struct{ condition, path, expected, actual string }
	wants := []want{
		{ConditionHasPaths, ".id", "present", "absent"},
		{ConditionHasPaths, ".name", "present", "absent"},
		{ConditionHasPathValues, ".type", "foo|bar", "baz"},
		{ConditionHasPathValues, ".kind", "x", "absent"},
	}
	if len(failures) != len(wants) {
		t.Fatalf("failures = %v, want %d: every path and value that fails, and not only the first", failures, len(wants))
	}
	for i, w := range wants {
		f := failures[i]
		if f.Type != ValidationTypePayload || f.Condition != w.condition || f.Path != w.path || f.Expected != w.expected || f.Actual != w.actual || f.Reason == "" {
			t.Errorf("failure %d = %+v, want %+v", i+1, f, w)
		}
	}
}

func TestPayloadValidationRecordsAPayloadThatIsMissingOrNotReadable(t *testing.T) {
	pv := &PayloadValidation{IsPresent: true, HasPaths: []string{".a"}}
	mustInit(t, pv)
	if _, failures := pv.Check("  "); len(failures) != 1 || failures[0].Condition != ConditionIsPresent {
		t.Errorf("failures of an empty payload = %+v, want the isPresent condition alone", failures)
	}
	if _, failures := pv.Check("just text"); len(failures) != 1 || failures[0].Condition != ConditionHasPaths || failures[0].Path != ".a" {
		t.Errorf("failures of text = %+v, want the path of it that is missing (text is a YAML value)", failures)
	}
	paths := &PayloadValidation{HasPaths: []string{".a"}}
	mustInit(t, paths)
	if _, failures := paths.Check(""); len(failures) != 1 || failures[0].Condition != ConditionFormat || failures[0].Expected != "JSON or YAML" {
		t.Errorf("failures of no payload = %+v, want the format condition", failures)
	}
	inverted := &PayloadValidation{HasPaths: []string{".a"}, Invert: true}
	mustInit(t, inverted)
	if _, failures := inverted.Check(`{"a":1}`); len(failures) != 1 || failures[0].Condition != ConditionInvert {
		t.Errorf("failures of a validation that was meant to fail = %+v, want the invert condition", failures)
	}
}

func TestRequestValidationRecordsThePositionOfTheValidationThatFailed(t *testing.T) {
	rv := &RequestValidation{
		Headers: []*HeaderValidation{{Name: "X-A", IsPresent: true}, {Name: "X-B", IsPresent: true}, {Name: "X-C", ValueIn: []string{"c"}}},
		Payload: []*PayloadValidation{{HasPaths: []string{".ok"}}, {HasPaths: []string{".p", ".q"}}},
	}
	mustInit(t, rv)
	_, failures := rv.Check(http.Header{"X-A": {"1"}, "X-C": {"x"}}, func() string { return `{"ok":1,"p":1}` })
	got := []string{}
	for _, f := range failures {
		got = append(got, fmt.Sprintf("%s#%d:%s:%s", f.Type, f.Index, f.Name+f.Path, f.Condition))
	}
	want := []string{"header#2:X-B:isPresent", "header#3:X-C:valueIn", "payload#2:.q:hasPaths"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("failures = %v, want %v", got, want)
	}
}

func TestSendValidationFailuresRespondsWithTheReport(t *testing.T) {
	failures := []*ValidationFailure{
		{Type: ValidationTypeHeader, Index: 1, Name: "X-A", Condition: ConditionIsPresent, Expected: "present", Actual: "absent", Reason: "header [X-A] is not present"},
		{Type: ValidationTypePayload, Index: 2, Condition: ConditionHasPathValues, Path: ".t", Expected: "a<b", Actual: "c", Reason: "payload field [.t] has value [c], not [a<b]"},
	}
	rr := httptest.NewRecorder()
	SendValidationFailures(rr, 0, 3, failures)
	if rr.Code != http.StatusBadRequest || rr.Header().Get("Content-Type") != "application/json" {
		t.Errorf("response = %d %q, want a JSON 400", rr.Code, rr.Header().Get("Content-Type"))
	}
	if !strings.Contains(rr.Body.String(), "a<b") {
		t.Errorf("body = %s, want the text not to be escaped for HTML", rr.Body.String())
	}
	report := &ValidationFailureReport{}
	if err := json.Unmarshal(rr.Body.Bytes(), report); err != nil {
		t.Fatalf("body %s is not the report: %v", rr.Body.String(), err)
	}
	if report.Error != "Request validation failed" || report.Validation != 3 || !reflect.DeepEqual(report.Failures, failures) {
		t.Errorf("report = %+v, want the failures and the validation they are of", report)
	}
	rr = httptest.NewRecorder()
	SendValidationFailures(rr, 422, 0, nil)
	if rr.Code != 422 || strings.Contains(rr.Body.String(), `"validation"`) || !strings.Contains(rr.Body.String(), `"failures": []`) {
		t.Errorf("response = %d %s, want the status given, no validation, and no failures as a list", rr.Code, rr.Body.String())
	}
	if got := ValidationFailureReasons(failures); got != "header [X-A] is not present; payload field [.t] has value [c], not [a<b]" {
		t.Errorf("reasons = %q", got)
	}
}
