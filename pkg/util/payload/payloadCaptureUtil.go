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
	"goto/pkg/types"
	"goto/pkg/util"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"

	"k8s.io/client-go/util/jsonpath"
)

// RequestCapture describes the values to capture from a request, for the response payload that is filled with them or
// for the memory that they are stored in. The same capture serves the request side and the response side.
//
// Headers and Queries map a header or query name to a pattern, in which the {name} fillers are the values to capture
// (e.g. "Bearer {token}"). BodyPaths are JSON paths of the body, as "name={.path}". BodyRegexes map a name to a regular
// expression, whose first group (or the whole match if it has none) is captured. The body can be JSON or YAML.
type RequestCapture struct {
	Headers           map[string]string `yaml:"headers" json:"headers,omitempty"`
	Queries           map[string]string `yaml:"queries" json:"queries,omitempty"`
	BodyPaths         []string          `yaml:"bodyPaths" json:"bodyPaths,omitempty"`
	BodyRegexes       map[string]string `yaml:"bodyRegexes" json:"bodyRegexes,omitempty"`
	headerCaptureKeys map[string]*types.Pair[*regexp.Regexp, []string]
	queryCaptureKeys  map[string]*types.Pair[*regexp.Regexp, []string]
	bodyPaths         []*payloadPath
	bodyRegexps       map[string]*regexp.Regexp
}

// payloadPath is a JSON path that is read from payloads. The jsonpath of the library is not meant to be used by several
// callers at a time, and the paths are shared by all the requests that they apply to.
type payloadPath struct {
	name string
	expr string
	lock sync.Mutex
	jp   *jsonpath.JSONPath
}

// NewRequestCapture creates a request capture with empty capture maps.
func NewRequestCapture() *RequestCapture {
	rc := &RequestCapture{}
	rc.NonNil()
	return rc
}

// NonNil ensures the header and query capture maps are allocated.
func (rc *RequestCapture) NonNil() {
	if rc.headerCaptureKeys == nil {
		rc.headerCaptureKeys = map[string]*types.Pair[*regexp.Regexp, []string]{}
	}
	if rc.queryCaptureKeys == nil {
		rc.queryCaptureKeys = map[string]*types.Pair[*regexp.Regexp, []string]{}
	}
}

// Init compiles the header, query and body captures. It fails, leaving the capture as it was, if a pattern, a regular
// expression or a JSON path is not valid.
func (rc *RequestCapture) Init() error {
	headers := map[string]*types.Pair[*regexp.Regexp, []string]{}
	for k, v := range rc.Headers {
		pair, err := compileCapturePattern(v)
		if err != nil {
			return fmt.Errorf("header [%s]: %s", k, err.Error())
		}
		headers[k] = pair
	}
	queries := map[string]*types.Pair[*regexp.Regexp, []string]{}
	for k, v := range rc.Queries {
		pair, err := compileCapturePattern(v)
		if err != nil {
			return fmt.Errorf("query [%s]: %s", k, err.Error())
		}
		queries[k] = pair
	}
	paths := []*payloadPath{}
	for _, spec := range NormalizeBodyPaths(rc.BodyPaths) {
		name, expr := parseNamedPath(spec)
		p, err := newPayloadPath(name, expr)
		if err != nil {
			return err
		}
		paths = append(paths, p)
	}
	regexps := map[string]*regexp.Regexp{}
	for k, v := range rc.BodyRegexes {
		re, err := regexp.Compile("(?i)" + v)
		if err != nil {
			return fmt.Errorf("invalid body regex [%s] for [%s]: %s", v, k, err.Error())
		}
		regexps[k] = re
	}
	rc.NonNil()
	for k, pair := range headers {
		rc.headerCaptureKeys[k] = pair
	}
	for k, pair := range queries {
		rc.queryCaptureKeys[k] = pair
	}
	rc.bodyPaths = paths
	rc.bodyRegexps = regexps
	return nil
}

// AddHeaderCapture captures the header with the pattern, unless the header is captured already.
func (rc *RequestCapture) AddHeaderCapture(header, pattern string) error {
	rc.NonNil()
	if rc.headerCaptureKeys[header] != nil {
		return nil
	}
	pair, err := compileCapturePattern(pattern)
	if err != nil {
		return fmt.Errorf("header [%s]: %s", header, err.Error())
	}
	rc.headerCaptureKeys[header] = pair
	return nil
}

// AddQueryCapture captures the query param with the pattern, unless the param is captured already.
func (rc *RequestCapture) AddQueryCapture(query, pattern string) error {
	rc.NonNil()
	if rc.queryCaptureKeys[query] != nil {
		return nil
	}
	pair, err := compileCapturePattern(pattern)
	if err != nil {
		return fmt.Errorf("query [%s]: %s", query, err.Error())
	}
	rc.queryCaptureKeys[query] = pair
	return nil
}

// HasBodyCaptures tells if anything is captured from the body, so that a caller reads the body only when it is needed.
func (rc *RequestCapture) HasBodyCaptures() bool {
	return rc != nil && (len(rc.bodyPaths) > 0 || len(rc.bodyRegexps) > 0)
}

// compileCapturePattern turns the pattern into a regular expression, in which each {filler} is a capture group, and
// the fillers in order.
func compileCapturePattern(pattern string) (*types.Pair[*regexp.Regexp, []string], error) {
	fillers := util.GetFillers(pattern)
	text := pattern
	for _, filler := range fillers {
		text = strings.ReplaceAll(text, filler, "(.+)")
	}
	re, err := regexp.Compile(text)
	if err != nil {
		return nil, fmt.Errorf("invalid capture pattern [%s]: %s", pattern, err.Error())
	}
	return types.NewPair(re, fillers), nil
}

// CaptureHeaders returns the values that the configured header patterns capture from the headers, by the unmarked name
// of the filler.
func (rc *RequestCapture) CaptureHeaders(headers http.Header) map[string]string {
	captures := map[string]string{}
	if rc != nil {
		for k, pair := range rc.headerCaptureKeys {
			captureInto(captures, headers.Get(k), pair)
		}
	}
	return captures
}

// CaptureQueries returns the values that the configured query patterns capture from the query params, by the unmarked
// name of the filler.
func (rc *RequestCapture) CaptureQueries(query url.Values) map[string]string {
	captures := map[string]string{}
	if rc != nil {
		for k, pair := range rc.queryCaptureKeys {
			captureInto(captures, queryValue(query, k), pair)
		}
	}
	return captures
}

// CaptureBody returns the values that the configured JSON paths and regular expressions capture from the body.
func (rc *RequestCapture) CaptureBody(body string) map[string]string {
	captures := map[string]string{}
	if rc == nil || body == "" {
		return captures
	}
	for name, re := range rc.bodyRegexps {
		if m := re.FindStringSubmatch(body); m != nil {
			if len(m) > 1 {
				captures[name] = m[1]
			} else {
				captures[name] = m[0]
			}
		}
	}
	if len(rc.bodyPaths) > 0 {
		if data, ok := parsePayload(body); ok {
			for _, p := range rc.bodyPaths {
				if v, found := p.find(data); found {
					captures[p.name] = valueText(v)
				}
			}
		}
	}
	return captures
}

// Capture returns the values captured from the URI (the fillers of the URI prefix of the match, if any), the headers,
// the query params and the body of a request, by name. The body is read only when something is captured from it.
func (rc *RequestCapture) Capture(match *RequestMatch, requestURI string, headers http.Header, query url.Values, bodyOf func() string) map[string]string {
	captures := match.CaptureURI(requestURI)
	if captures == nil {
		captures = map[string]string{}
	}
	if rc == nil {
		return captures
	}
	for k, v := range rc.CaptureHeaders(headers) {
		captures[k] = v
	}
	for k, v := range rc.CaptureQueries(query) {
		captures[k] = v
	}
	if rc.HasBodyCaptures() && bodyOf != nil {
		for k, v := range rc.CaptureBody(bodyOf()) {
			captures[k] = v
		}
	}
	return captures
}

// FillPayload replaces the capture keys in the payload with the values that the configured header and query patterns
// capture from the request.
func (rc *RequestCapture) FillPayload(payload string, headers http.Header, query url.Values, detectJSON, escapeJSON bool) string {
	for k, pair := range rc.headerCaptureKeys {
		payload = ProcessCaptures(payload, headers.Get(k), pair, detectJSON, escapeJSON)
	}
	for k, pair := range rc.queryCaptureKeys {
		payload = ProcessCaptures(payload, queryValue(query, k), pair, detectJSON, escapeJSON)
	}
	return payload
}

// ProcessCaptures replaces the capture keys in the payload with the values captured from the given header or query
// value, quoting JSON-looking values as configured.
func ProcessCaptures(payload string, value string, pair *types.Pair[*regexp.Regexp, []string], detectJSON, escapeJSON bool) string {
	if value != "" && pair != nil && pair.Left != nil {
		captures := util.GetCaptureGroupValues(pair.Left, pair.Right, value)
		for k, v := range captures {
			isJSONValue := strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") || strings.HasPrefix(v, "{") && strings.HasSuffix(v, "}")
			if isJSONValue {
				if detectJSON {
					k = "\"" + k + "\""
				} else if escapeJSON {
					if v2, err := json.Marshal(v); err == nil {
						v = string(v2)
					}
					k = "\"" + k + "\""
				}
			}
			payload = strings.Replace(payload, k, v, -1)
		}
	}
	return payload
}

// queryValue is the first value of the query param, whatever case its name is written in (the names of the query params that
// a match captures are kept in lower case, while a request can have them in any case). The param that is written exactly
// as the name is preferred, and otherwise the first of the others, in the order of their names.
func queryValue(query url.Values, name string) string {
	if v := query.Get(name); v != "" {
		return v
	}
	names := make([]string, 0, len(query))
	for k := range query {
		if strings.EqualFold(k, name) {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	for _, k := range names {
		if v := query.Get(k); v != "" {
			return v
		}
	}
	return ""
}

// captureInto adds the values that the pattern captures from the value, by the unmarked name of the filler.
func captureInto(captures map[string]string, value string, pair *types.Pair[*regexp.Regexp, []string]) {
	if value == "" || pair == nil || pair.Left == nil {
		return
	}
	for k, v := range util.GetCaptureGroupValues(pair.Left, pair.Right, value) {
		captures[util.UnmarkFiller(k)] = v
	}
}

// parseNamedPath splits a "name={.path}" spec (a spec of just a path is named by the path).
func parseNamedPath(spec string) (name, expr string) {
	spec = strings.TrimSpace(spec)
	if i := strings.Index(spec, "="); i > 0 && !strings.ContainsAny(spec[:i], "{}.[]$") {
		return strings.TrimSpace(spec[:i]), normalizePathExpr(spec[i+1:])
	}
	return strings.Trim(spec, "{}.$ "), normalizePathExpr(spec)
}

// normalizePathExpr writes a JSON path the way that the JSON path library reads it: in braces, from the root.
func normalizePathExpr(p string) string {
	p = strings.TrimSpace(p)
	if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
		return p
	}
	p = strings.TrimPrefix(p, "$")
	if !strings.HasPrefix(p, ".") && !strings.HasPrefix(p, "[") {
		p = "." + p
	}
	return "{" + p + "}"
}

// newPayloadPath compiles the JSON path expression, which is in braces.
func newPayloadPath(name, expr string) (*payloadPath, error) {
	jp := jsonpath.New(name)
	if err := jp.Parse(expr); err != nil {
		return nil, fmt.Errorf("invalid JSON path [%s]: %s", expr, err.Error())
	}
	return &payloadPath{name: name, expr: expr, jp: jp}, nil
}

// find returns the first value that the path finds in the data (parsed JSON), if there is one.
func (p *payloadPath) find(data any) (any, bool) {
	p.lock.Lock()
	defer p.lock.Unlock()
	results, err := p.jp.FindResults(data)
	if err != nil || len(results) == 0 || len(results[0]) == 0 {
		return nil, false
	}
	v := results[0][0]
	if !v.IsValid() || !v.CanInterface() {
		return nil, false
	}
	return v.Interface(), true
}

// parsePayload reads the text as JSON, or as YAML if it isn't JSON.
func parsePayload(text string) (any, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, false
	}
	data, err := JsonOrYamlFromText(text)
	if err != nil {
		return nil, false
	}
	return data, true
}

// valueText writes a value that was found in a payload as text: scalars as they are, and objects and arrays as JSON.
func valueText(v any) string {
	if v == nil {
		return ""
	}
	switch reflect.TypeOf(v).Kind() {
	case reflect.Map, reflect.Slice, reflect.Array, reflect.Struct:
		if b, err := json.Marshal(v); err == nil {
			return string(b)
		}
	}
	return fmt.Sprint(v)
}
