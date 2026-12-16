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
	"fmt"
	"goto/pkg/util"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/gorilla/mux"
)

// RequestMatch describes the requests that a response payload or a request validation applies to: the URI prefix (in
// which {name} fillers are variables), the headers and queries that must be present (with the value that is given, unless
// it is a {filler} or "{}", which accept any value), and the keywords that must be in the body, in the given order.
// The same match serves the request side and the response side.
type RequestMatch struct {
	URIPrefix          string            `yaml:"uriPrefix" json:"uriPrefix,omitempty"`
	Headers            map[string]string `yaml:"headers" json:"headers,omitempty"`
	Queries            map[string]string `yaml:"queries" json:"queries,omitempty"`
	BodyRegexes        []string          `yaml:"bodyRegexes" json:"bodyRegexes,omitempty"`
	uriCaptureKeys     []string
	uriRegexp          *regexp.Regexp
	uriVarRegexp       *regexp.Regexp
	bodyRegexp         *regexp.Regexp
	headerValueMatches map[string]string
	queryValueMatches  map[string]string
	router             *mux.Router
}

// URIMatcherBuilder prepares the matching of a URI prefix, and returns its regular expression, along with the router that
// serves the URI if the builder registered it on one.
type URIMatcherBuilder func(uriPrefix string) (*regexp.Regexp, *mux.Router, error)

// NewRequestMatch creates a request match for the given URI prefix.
func NewRequestMatch(uriPrefix string) *RequestMatch {
	return &RequestMatch{
		URIPrefix: uriPrefix,
	}
}

// RegexpURIMatcher is the URIMatcherBuilder that only compiles the regular expression of the URI prefix. It registers no
// route, so that a request is not taken over by the URI that it matches, which is what a request side match wants.
func RegexpURIMatcher(uriPrefix string) (*regexp.Regexp, *mux.Router, error) {
	_, re, err := util.BuildURIRegexp(uriPrefix, true)
	return re, nil, err
}

// Init prepares the match for use: it lowercases the URI prefix, builds the URI matcher, and sets the headers and queries
// apart into the ones whose value has to match and the ones that are captured (a {filler} value adds a capture to the
// given one, if any, as a "{}" value is just required to be present). The body keywords are compiled. Nothing is
// registered by the URI matcher if the body keywords are not valid. A nil URI matcher builder is RegexpURIMatcher.
func (m *RequestMatch) Init(capture *RequestCapture, buildURIMatcher URIMatcherBuilder) error {
	var bodyRegexp *regexp.Regexp
	if len(m.BodyRegexes) > 0 {
		var err error
		if bodyRegexp, err = CompileBodyMatch(m.BodyRegexes); err != nil {
			return err
		}
	}
	if buildURIMatcher == nil {
		buildURIMatcher = RegexpURIMatcher
	}
	// The names of the {fillers} keep their case, which the URI is not matched in
	namedURI := m.URIPrefix
	m.URIPrefix = strings.ToLower(m.URIPrefix)
	uriRE, rr, err := buildURIMatcher(m.URIPrefix)
	if err != nil {
		return fmt.Errorf("failed to add URI match %s with error: %s\n", m.URIPrefix, err.Error())
	}
	m.uriRegexp = uriRE
	m.uriCaptureKeys = util.GetFillersUnmarked(namedURI)
	m.router = rr
	m.uriVarRegexp = nil
	if len(m.uriCaptureKeys) > 0 {
		if _, re, err := util.GetURIRegexp(namedURI); err == nil {
			m.uriVarRegexp = re
		}
	}
	m.bodyRegexp = bodyRegexp
	m.headerValueMatches = nil
	m.queryValueMatches = nil

	for h, v := range m.Headers {
		if h != "" {
			h = strings.ToLower(h)
			if util.IsFiller(v) {
				if capture != nil {
					if err := capture.AddHeaderCapture(h, v); err != nil {
						return err
					}
				}
			} else if v != "{}" {
				if m.headerValueMatches == nil {
					m.headerValueMatches = map[string]string{}
				}
				m.headerValueMatches[h] = v
			}
		}
	}
	for q, v := range m.Queries {
		if q != "" {
			q = strings.ToLower(q)
			if util.IsFiller(v) {
				if capture != nil {
					if err := capture.AddQueryCapture(q, v); err != nil {
						return err
					}
				}
			} else if v != "{}" {
				if m.queryValueMatches == nil {
					m.queryValueMatches = map[string]string{}
				}
				m.queryValueMatches[q] = v
			}
		}
	}
	return nil
}

// MatchURI tells if the request URI is under the URI prefix of the match. A match that was not prepared accepts all URIs.
func (m *RequestMatch) MatchURI(requestURI string) bool {
	return m == nil || m.uriRegexp == nil || m.uriRegexp.MatchString(requestURI)
}

// HasURIRegexp tells if the URI matching of the match is prepared.
func (m *RequestMatch) HasURIRegexp() bool {
	return m != nil && m.uriRegexp != nil
}

// Match tells if the request URI, headers and queries satisfy the match; headers and queries must be present, and equal
// their configured values where one is set. The body is not looked at.
func (m *RequestMatch) Match(requestURI string, headers http.Header, query url.Values) bool {
	if m == nil {
		return true
	}
	if m.uriRegexp != nil && !m.uriRegexp.MatchString(requestURI) {
		return false
	}
	for k := range m.Headers {
		if !MatchKV(k, m.headerValueMatches, headers.Get(k)) {
			return false
		}
	}
	for k := range m.Queries {
		if !MatchKV(k, m.queryValueMatches, query.Get(k)) {
			return false
		}
	}
	return true
}

// HasBodyMatch tells if the match has keywords that the body has to contain.
func (m *RequestMatch) HasBodyMatch() bool {
	return m != nil && m.bodyRegexp != nil
}

// MatchBody tells if the body contains the keywords of the match, in order. A match without keywords accepts any body.
func (m *RequestMatch) MatchBody(body string) bool {
	return m == nil || m.bodyRegexp == nil || m.bodyRegexp.MatchString(strings.ToLower(body))
}

// MatchWithBody is Match, and then MatchBody for the body that the function gives, which is called only if the match has
// keywords for it.
func (m *RequestMatch) MatchWithBody(requestURI string, headers http.Header, query url.Values, bodyOf func() string) bool {
	if !m.Match(requestURI, headers, query) {
		return false
	}
	if !m.HasBodyMatch() {
		return true
	}
	body := ""
	if bodyOf != nil {
		body = bodyOf()
	}
	return m.MatchBody(body)
}

// CaptureURI returns the values of the {fillers} of the URI prefix in the request URI, by name.
func (m *RequestMatch) CaptureURI(requestURI string) map[string]string {
	if m == nil || m.uriVarRegexp == nil {
		return nil
	}
	found := m.uriVarRegexp.FindStringSubmatch(requestURI)
	if found == nil {
		return nil
	}
	// The regexp names the groups in lower case, as it matches the URI in lower case.
	named := make(map[string]string, len(m.uriCaptureKeys))
	for _, key := range m.uriCaptureKeys {
		named[strings.ToLower(key)] = key
	}
	captures := map[string]string{}
	for i, name := range m.uriVarRegexp.SubexpNames() {
		if key := named[name]; key != "" && i < len(found) && found[i] != "" {
			captures[key] = found[i]
		}
	}
	return captures
}

// URICaptureKeys returns the names of the {fillers} of the URI prefix.
func (m *RequestMatch) URICaptureKeys() []string {
	return m.uriCaptureKeys
}

// MatchKV tells if a header or query value is present and equals the configured value for that name, if any
// (case-insensitively). The configured values are kept under the lowercase name of the header or the query.
func MatchKV(k string, valueMatches map[string]string, v string) bool {
	if len(v) == 0 {
		return false
	}
	if v2 := valueMatches[strings.ToLower(k)]; v2 != "" {
		if !strings.EqualFold(v, v2) {
			return false
		}
	}
	return true
}

// CompileBodyMatch builds the regular expression that a body is matched with: the keywords have to appear in the body
// in the given order. The body is matched in lower case.
func CompileBodyMatch(keywords []string) (*regexp.Regexp, error) {
	re, err := regexp.Compile("(?i)" + strings.Join(keywords, ".*") + ".*")
	if err != nil {
		return nil, fmt.Errorf("invalid body match %v: %s", keywords, err.Error())
	}
	return re, nil
}

// NormalizeBodyPaths lets the JSON paths of a body match be written the way the documentation writes them, the path
// first and then the name that its value is captured into (.foo.bar={a}). JSON paths are parsed from the other order,
// the name first and then the path (a={.foo.bar}), under which the documented form is a path that never matches.
func NormalizeBodyPaths(paths []string) []string {
	normalized := make([]string, 0, len(paths))
	for _, p := range paths {
		if pieces := strings.Split(p, "="); len(pieces) == 2 && strings.HasPrefix(pieces[0], ".") {
			name := pieces[1]
			if strings.HasPrefix(name, "{") && strings.HasSuffix(name, "}") && !strings.HasPrefix(name, "{.") &&
				!strings.ContainsAny(name[1:len(name)-1], "{}") {
				p = name[1:len(name)-1] + "={" + pieces[0] + "}"
			}
		}
		normalized = append(normalized, p)
	}
	return normalized
}

// MatchBody finds the candidate that matches the body: a candidate that is matched with keywords is preferred over one
// that is matched with JSON paths, and the candidates of a kind are tried in the order of their keys, so that the same body
// always gets the same candidate. The body is not required to be JSON, unless a candidate is matched with JSON paths.
// The matcher gives the keywords regexp and the JSON paths of a candidate (either can be nil), and the values that the
// JSON paths capture from the body are returned with the candidate that they match.
func MatchBody[T any](body string, candidates map[string]T, matcherOf func(T) (*regexp.Regexp, *util.JSONPath)) (match T, captures map[string]string, matched bool) {
	keys := make([]string, 0, len(candidates))
	for k := range candidates {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lowerBody := strings.ToLower(body)
	for _, k := range keys {
		if re, _ := matcherOf(candidates[k]); re != nil && re.MatchString(lowerBody) {
			return candidates[k], nil, true
		}
	}
	var data map[string]any
	parsed := false
	for _, k := range keys {
		_, jp := matcherOf(candidates[k])
		if jp == nil || jp.IsEmpty() {
			continue
		}
		if !parsed {
			if util.ReadJson(body, &data) != nil {
				// No JSON path can be found in a body that is not JSON.
				break
			}
			parsed = true
		}
		if captures, allMatched := jp.FindResults(data); allMatched {
			return candidates[k], captures, true
		}
	}
	var none T
	return none, nil, false
}

// FindByKV finds the item for the first key (in sorted order) of the headers or queries whose value has an item, falling
// back to the item of that key for any value (the empty value). The items are kept by the lowercase key and value.
func FindByKV[T any](kvMap map[string][]string, byKey map[string]map[string]T) (T, bool) {
	var none T
	if len(kvMap) == 0 || len(byKey) == 0 {
		return none, false
	}
	// The keys are tried in order, so that a request that matches several items always gets the same one.
	keys := make([]string, 0, len(kvMap))
	for k := range kvMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		k := strings.ToLower(key)
		if byKey[k] != nil {
			for _, v := range kvMap[key] {
				v = strings.ToLower(v)
				if p, found := byKey[k][v]; found {
					return p, found
				}
			}
			if p, found := byKey[k][""]; found {
				return p, found
			}
		}
	}
	return none, false
}
