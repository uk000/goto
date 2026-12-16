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
	"goto/pkg/constants"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// HeaderValidation validates a header of a message. The conditions that are given must all hold, and at least one is
// required.
type HeaderValidation struct {
	//identifies the header that shows up at runtime
	Name string `json:"name"`
	//validates that the header is present
	IsPresent bool `json:"isPresent"`
	//validates that the header value is in one of the given values, which can be regex (performs regex match). A value
	//matches if it is equal to the given one, or if the given one, as a regex, matches all of it.
	ValueIn []string `json:"valueIn"`
	//negates the overall outcome of this validation
	Invert       bool `json:"invert"`
	valueMatches []*valueMatch
}

// PayloadValidation validates the payload of a message. The conditions that are given must all hold, and at least one
// is required.
type PayloadValidation struct {
	//validates that the body is present
	IsPresent bool `json:"isPresent"`
	//validates that the request payload (json or yaml) has fields at the given json paths
	//multiple paths are treated as "AND" (conjunction)
	HasPaths []string `json:"hasPaths"`
	//validates that the request payload (json or yaml) has fields at the given json paths with the corresponding values. The [2] array has name and value.
	//multiple paths are treated as "AND" (conjunction)
	HasPathValues [][2]string `json:"hasPathValues"`
	//negates the overall outcome of this validation
	Invert     bool `json:"invert"`
	paths      []*payloadPath
	pathValues []*pathValueMatch
}

// RequestValidation is the validations of the headers and the payload of a message, which must all pass.
type RequestValidation struct {
	Headers []*HeaderValidation  `json:"headers"`
	Payload []*PayloadValidation `json:"payload"`
}

// RequestValidationResponse is the response to send for the outcome of a validation. The status is 200 for a valid
// message and 400 for an invalid one, unless it is given. The content type is JSON if the payload is, and text otherwise,
// unless it is given.
type RequestValidationResponse struct {
	StatusCode  int    `json:"statusCode"`
	Payload     string `json:"payload"`
	ContentType string `json:"contentType,omitempty"`
}

// Validation applies the validations to the requests that match, captures values from them, and responds to them when it
// has a response for the outcome. It is the same for the request side and the response side.
type Validation struct {
	Match           *RequestMatch              `json:"match"`
	Validate        *RequestValidation         `json:"validate"`
	Capture         *RequestCapture            `json:"capture"`
	ValidResponse   *RequestValidationResponse `json:"validResponse"`
	InvalidResponse *RequestValidationResponse `json:"invalidResponse"`
}

// The kinds of validation, and the conditions of them, that a ValidationFailure tells about.
const (
	ValidationTypeHeader  = "header"
	ValidationTypePayload = "payload"

	ConditionIsPresent     = "isPresent"
	ConditionValueIn       = "valueIn"
	ConditionHasPaths      = "hasPaths"
	ConditionHasPathValues = "hasPathValues"
	// ConditionFormat is the payload that can't be read as JSON or YAML, which hasPaths and hasPathValues need.
	ConditionFormat = "format"
	// ConditionInvert is a validation of which the outcome is negated, that passed: it was meant to fail.
	ConditionInvert = "invert"
)

// ValidationFailure is the record of a condition of a validation that a message did not meet: what was validated, which
// condition it was, what it was meant to be and what it was. Check records them as it validates, and they are what the
// response to an invalid message is made of.
type ValidationFailure struct {
	// Type is what was validated: "header" or "payload".
	Type string `json:"type"`
	// Index is the position (from 1) of the validation among the header validations, or the payload validations.
	Index int `json:"index"`
	// Name is the name of the header, for a header validation.
	Name string `json:"name,omitempty"`
	// Condition is the condition of the validation that failed: isPresent, valueIn, hasPaths, hasPathValues, format (the
	// payload is not JSON or YAML) or invert (a validation that was meant to fail did not).
	Condition string `json:"condition"`
	// Path is the JSON path of the payload that the condition is about, for hasPaths and hasPathValues.
	Path string `json:"path,omitempty"`
	// Expected is what the condition requires, and Actual is what the message has, where it is something to tell.
	Expected any `json:"expected,omitempty"`
	Actual   any `json:"actual,omitempty"`
	// Reason tells it all in a sentence.
	Reason string `json:"reason"`
}

// String is the reason of the failure.
func (f *ValidationFailure) String() string {
	return f.Reason
}

// ValidationFailureReport is the response that tells an invalid message what it failed, when the validation has no
// invalid response of its own.
type ValidationFailureReport struct {
	Error string `json:"error"`
	// Validation is the position (from 1) of the validation that the message failed, among the validations that apply.
	Validation int                  `json:"validation,omitempty"`
	Failures   []*ValidationFailure `json:"failures"`
}

// ValidationFailureReasons joins the reasons of the failures.
func ValidationFailureReasons(failures []*ValidationFailure) string {
	reasons := make([]string, 0, len(failures))
	for _, f := range failures {
		reasons = append(reasons, f.Reason)
	}
	return strings.Join(reasons, "; ")
}

// SendValidationFailures responds with the status (400 if it is not positive) and the report of the failures: what
// condition of which validation the message failed, with what was expected and what was found. The position of the
// validation (from 1) is left out if it is not positive.
func SendValidationFailures(w http.ResponseWriter, status int, validation int, failures []*ValidationFailure) {
	if status <= 0 {
		status = http.StatusBadRequest
	}
	if failures == nil {
		failures = []*ValidationFailure{}
	}
	w.Header().Set(constants.HeaderContentType, constants.ContentTypeJSON)
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	enc.Encode(&ValidationFailureReport{Error: "Request validation failed", Validation: validation, Failures: failures})
}

// valueMatch matches a value against a configured one, either as it is or as a regular expression.
type valueMatch struct {
	value string
	re    *regexp.Regexp
}

// pathValueMatch is a JSON path with the value that is expected at it.
type pathValueMatch struct {
	path  *payloadPath
	value *valueMatch
}

// newValueMatch prepares the matching of values with the configured one. A configured value that is not a valid regular
// expression is compared as it is.
func newValueMatch(value string) *valueMatch {
	vm := &valueMatch{value: value}
	if re, err := regexp.Compile("^(?:" + value + ")$"); err == nil {
		vm.re = re
	}
	return vm
}

func (vm *valueMatch) matches(v string) bool {
	return v == vm.value || (vm.re != nil && vm.re.MatchString(v))
}

// Init compiles the validations, and fails if one of them has nothing to validate, or has a regular expression or a JSON
// path that is not valid.
func (rv *RequestValidation) Init() error {
	for i, hv := range rv.Headers {
		if hv == nil {
			return fmt.Errorf("header validation %d is null", i+1)
		}
		if err := hv.Init(); err != nil {
			return fmt.Errorf("header validation %d: %s", i+1, err.Error())
		}
	}
	for i, pv := range rv.Payload {
		if pv == nil {
			return fmt.Errorf("payload validation %d is null", i+1)
		}
		if err := pv.Init(); err != nil {
			return fmt.Errorf("payload validation %d: %s", i+1, err.Error())
		}
	}
	return nil
}

// NeedsBody tells if the validations look at the payload.
func (rv *RequestValidation) NeedsBody() bool {
	return rv != nil && len(rv.Payload) > 0
}

// Check applies all the validations to the headers and the payload (which is read only if there is a validation of it),
// and returns whether all of them passed, and the conditions that failed, if some did not.
func (rv *RequestValidation) Check(headers http.Header, bodyOf func() string) (bool, []*ValidationFailure) {
	if rv == nil {
		return true, nil
	}
	failures := []*ValidationFailure{}
	for i, hv := range rv.Headers {
		if ok, failure := hv.Check(headers); !ok {
			failure.Index = i + 1
			failures = append(failures, failure)
		}
	}
	if len(rv.Payload) > 0 {
		body := ""
		if bodyOf != nil {
			body = bodyOf()
		}
		for i, pv := range rv.Payload {
			if ok, found := pv.Check(body); !ok {
				for _, failure := range found {
					failure.Index = i + 1
				}
				failures = append(failures, found...)
			}
		}
	}
	return len(failures) == 0, failures
}

// Init prepares the matching of the values.
func (hv *HeaderValidation) Init() error {
	if strings.TrimSpace(hv.Name) == "" {
		return fmt.Errorf("header name is required")
	}
	if !hv.IsPresent && len(hv.ValueIn) == 0 {
		return fmt.Errorf("header [%s]: isPresent or valueIn is required", hv.Name)
	}
	hv.valueMatches = make([]*valueMatch, 0, len(hv.ValueIn))
	for _, v := range hv.ValueIn {
		hv.valueMatches = append(hv.valueMatches, newValueMatch(v))
	}
	return nil
}

// Check tells if the headers satisfy the validation, and which condition they did not meet if they don't. The position
// of the validation is not known to it, and is left for the caller to fill.
func (hv *HeaderValidation) Check(headers http.Header) (bool, *ValidationFailure) {
	failure := hv.check(headers)
	if hv.Invert {
		if failure == nil {
			return false, &ValidationFailure{
				Type: ValidationTypeHeader, Name: hv.Name, Condition: ConditionInvert,
				Expected: "at least one condition to fail", Actual: "all conditions passed",
				Reason: fmt.Sprintf("header [%s] was expected to fail the validation", hv.Name),
			}
		}
		return true, nil
	}
	return failure == nil, failure
}

func (hv *HeaderValidation) check(headers http.Header) *ValidationFailure {
	values := headers.Values(hv.Name)
	if hv.IsPresent && len(values) == 0 {
		return &ValidationFailure{
			Type: ValidationTypeHeader, Name: hv.Name, Condition: ConditionIsPresent,
			Expected: "present", Actual: "absent",
			Reason: fmt.Sprintf("header [%s] is not present", hv.Name),
		}
	}
	if len(hv.ValueIn) > 0 {
		for _, v := range values {
			for _, vm := range hv.valueMatches {
				if vm.matches(v) {
					return nil
				}
			}
		}
		return &ValidationFailure{
			Type: ValidationTypeHeader, Name: hv.Name, Condition: ConditionValueIn,
			Expected: hv.ValueIn, Actual: values,
			Reason: fmt.Sprintf("header [%s] value %v is not one of %v", hv.Name, values, hv.ValueIn),
		}
	}
	return nil
}

// Init compiles the JSON paths.
func (pv *PayloadValidation) Init() error {
	if !pv.IsPresent && len(pv.HasPaths) == 0 && len(pv.HasPathValues) == 0 {
		return fmt.Errorf("isPresent, hasPaths or hasPathValues is required")
	}
	paths := make([]*payloadPath, 0, len(pv.HasPaths))
	for _, p := range pv.HasPaths {
		expr := normalizePathExpr(p)
		path, err := newPayloadPath(p, expr)
		if err != nil {
			return err
		}
		paths = append(paths, path)
	}
	pathValues := make([]*pathValueMatch, 0, len(pv.HasPathValues))
	for _, pair := range pv.HasPathValues {
		path, err := newPayloadPath(pair[0], normalizePathExpr(pair[0]))
		if err != nil {
			return err
		}
		pathValues = append(pathValues, &pathValueMatch{path: path, value: newValueMatch(pair[1])})
	}
	pv.paths = paths
	pv.pathValues = pathValues
	return nil
}

// Check tells if the payload satisfies the validation, and which conditions it did not meet if it doesn't: all of the
// paths and values that are missing or different, and not only the first. The position of the validation is not known
// to it, and is left for the caller to fill.
func (pv *PayloadValidation) Check(body string) (bool, []*ValidationFailure) {
	failures := pv.check(body)
	if pv.Invert {
		if len(failures) == 0 {
			return false, []*ValidationFailure{{
				Type: ValidationTypePayload, Condition: ConditionInvert,
				Expected: "at least one condition to fail", Actual: "all conditions passed",
				Reason: "payload was expected to fail the validation",
			}}
		}
		return true, nil
	}
	return len(failures) == 0, failures
}

func (pv *PayloadValidation) check(body string) []*ValidationFailure {
	if pv.IsPresent && strings.TrimSpace(body) == "" {
		return []*ValidationFailure{{
			Type: ValidationTypePayload, Condition: ConditionIsPresent,
			Expected: "present", Actual: "absent",
			Reason: "payload is not present",
		}}
	}
	if len(pv.paths) == 0 && len(pv.pathValues) == 0 {
		return nil
	}
	data, ok := parsePayload(body)
	if !ok {
		return []*ValidationFailure{{
			Type: ValidationTypePayload, Condition: ConditionFormat,
			Expected: "JSON or YAML",
			Reason:   "payload is not JSON or YAML",
		}}
	}
	var failures []*ValidationFailure
	for _, p := range pv.paths {
		if _, found := p.find(data); !found {
			failures = append(failures, &ValidationFailure{
				Type: ValidationTypePayload, Condition: ConditionHasPaths, Path: p.name,
				Expected: "present", Actual: "absent",
				Reason: fmt.Sprintf("payload has no field at [%s]", p.name),
			})
		}
	}
	for _, pm := range pv.pathValues {
		v, found := pm.path.find(data)
		if !found {
			failures = append(failures, &ValidationFailure{
				Type: ValidationTypePayload, Condition: ConditionHasPathValues, Path: pm.path.name,
				Expected: pm.value.value, Actual: "absent",
				Reason: fmt.Sprintf("payload has no field at [%s]", pm.path.name),
			})
		} else if text := valueText(v); !pm.value.matches(text) {
			failures = append(failures, &ValidationFailure{
				Type: ValidationTypePayload, Condition: ConditionHasPathValues, Path: pm.path.name,
				Expected: pm.value.value, Actual: text,
				Reason: fmt.Sprintf("payload field [%s] has value [%s], not [%s]", pm.path.name, text, pm.value.value),
			})
		}
	}
	return failures
}

// Init prepares the validation for use: the capture, the match (which adds to the capture the headers and queries that it
// matches with a {filler}), and the validations. The URI matcher builder is the one that the caller needs for the match
// (a nil one is RegexpURIMatcher, which registers no route). It fails, on the first error, if the validation is not valid.
func (v *Validation) Init(buildURIMatcher URIMatcherBuilder) error {
	if v.Capture != nil {
		if err := v.Capture.Init(); err != nil {
			return fmt.Errorf("invalid capture: %s", err.Error())
		}
	}
	if v.Validate != nil {
		if err := v.Validate.Init(); err != nil {
			return fmt.Errorf("invalid validation: %s", err.Error())
		}
	}
	for name, r := range map[string]*RequestValidationResponse{"validResponse": v.ValidResponse, "invalidResponse": v.InvalidResponse} {
		if r != nil && r.StatusCode != 0 && (r.StatusCode < 100 || r.StatusCode > 599) {
			return fmt.Errorf("invalid %s: status code %d", name, r.StatusCode)
		}
	}
	if v.Match != nil {
		if err := v.Match.Init(v.Capture, buildURIMatcher); err != nil {
			return fmt.Errorf("invalid match: %s", strings.TrimSpace(err.Error()))
		}
	}
	return nil
}

// Matches tells if the validation applies to the request. A validation without a match applies to all requests.
func (v *Validation) Matches(requestURI string, headers http.Header, query url.Values, bodyOf func() string) bool {
	return v.Match.MatchWithBody(requestURI, headers, query, bodyOf)
}

// NeedsBody tells if the validation looks at the body, to match, validate or capture.
func (v *Validation) NeedsBody() bool {
	return v.Match.HasBodyMatch() || v.Validate.NeedsBody() || v.Capture.HasBodyCaptures()
}

// Check applies the validations of the validation, if it has any, and returns the conditions that the request failed, if it
// isn't valid.
func (v *Validation) Check(headers http.Header, bodyOf func() string) (bool, []*ValidationFailure) {
	return v.Validate.Check(headers, bodyOf)
}

// Send responds with the status and the payload of the response; defaultStatus is the status if the response gives none.
func (r *RequestValidationResponse) Send(w http.ResponseWriter, defaultStatus int) {
	status := r.StatusCode
	if status == 0 {
		status = defaultStatus
	}
	contentType := r.ContentType
	if contentType == "" {
		if json.Valid([]byte(r.Payload)) {
			contentType = constants.ContentTypeJSON
		} else {
			contentType = "text/plain; charset=utf-8"
		}
	}
	w.Header().Set(constants.HeaderContentType, contentType)
	w.WriteHeader(status)
	if r.Payload != "" {
		io.WriteString(w, r.Payload)
	}
}
