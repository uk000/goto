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
	"errors"
	"fmt"
	"goto/pkg/types"
	"goto/pkg/util"
	"goto/pkg/util/payload"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
)

type StatusHeaderMatch struct {
	Header      string `json:"header"`
	HeaderValue string `json:"value"`
	Present     *bool  `json:"present"`
}

type StatusURIMatch struct {
	Prefix string `json:"prefix"`
	Exact  string `json:"exact"`
	Regex  string `json:"regex"`
	Not    bool   `json:"not"`
	regexp *regexp.Regexp
}

type StatusMatch struct {
	URIMatch      *StatusURIMatch      `json:"uri"`
	HeaderMatches []*StatusHeaderMatch `json:"headers"`
	MethodMatch   []string             `json:"methods"`
}

type StatusConfig struct {
	Port            int          `json:"port"`
	Statuses        []int        `json:"statuses"`
	Times           int          `json:"times"`
	LastStatusIndex int          `json:"lastStatusIndex"`
	LastStatus      int          `json:"lastStatus"`
	StatusCount     int          `json:"statusCount"`
	Match           *StatusMatch `json:"match"`
}

type StatusManager struct {
	PortStatus map[int][]*StatusConfig
	lock       sync.RWMutex
}

// TheStatusManager holds the statuses that are forced for the requests of the HTTP and gRPC servers, and is the one
// that the response status API of the server configures.
var TheStatusManager = NewStatusManager()

// IsForcedStatus tells if a status is forced for the request, for a limited number of times or forever. It only looks,
// as the status is counted when the response status is applied.
func IsForcedStatus(r *http.Request) bool {
	port := util.GetRequestOrListenerPortNum(r)
	return TheStatusManager.HasStatusFor(port, r.RequestURI, r.Header, r.Method)
}

// NewStatusManager creates a status manager with no configured statuses.
func NewStatusManager() *StatusManager {
	return &StatusManager{PortStatus: map[int][]*StatusConfig{}}
}

// newStatusConfig creates a status config for the given URI, optional header (with presence flag) and method match.
func newStatusConfig(uriExact, uriPrefix, header, headerValue string, methods []string, statusCodes []int, times int, present bool) *StatusConfig {
	sc := &StatusConfig{
		Statuses: statusCodes,
		Times:    times,
		Match: &StatusMatch{
			URIMatch: &StatusURIMatch{
				Exact:  uriExact,
				Prefix: uriPrefix,
			},
			HeaderMatches: []*StatusHeaderMatch{},
			MethodMatch:   methods,
		},
	}
	header = strings.TrimSpace(header)
	if header != "" {
		sc.Match.HeaderMatches = append(sc.Match.HeaderMatches, &StatusHeaderMatch{
			Header:      header,
			HeaderValue: headerValue,
			Present:     &present,
		})
	}
	return sc
}

// Clear removes the statuses of the port. Without a URI it removes all of them. With one, it removes every status that
// was set for the URI as the exact URI or as the prefix, whether or not it also matches headers or methods.
func (s *StatusManager) Clear(port int, uriExact, uriPrefix string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if uriExact == "" && uriPrefix == "" {
		s.PortStatus[port] = []*StatusConfig{}
		return
	}
	kept := []*StatusConfig{}
	for _, sc := range s.PortStatus[port] {
		um := sc.Match.URIMatch
		if um != nil && ((uriExact != "" && strings.EqualFold(um.Exact, uriExact)) ||
			(uriPrefix != "" && strings.EqualFold(um.Prefix, uriPrefix))) {
			continue
		}
		kept = append(kept, sc)
	}
	s.PortStatus[port] = kept
}

// ParseStatusConfig reads a status config from a JSON body.
func (s *StatusManager) ParseStatusConfig(body io.Reader) (sc *StatusConfig, err error) {
	sc = &StatusConfig{}
	if err = payload.ReadJsonPayloadFromBody(body, sc); err != nil {
		return nil, err
	}
	return sc, nil
}

// ParseAndApplyStatusConfig reads a status config from a JSON body and applies it to the port.
func (s *StatusManager) ParseAndApplyStatusConfig(port int, body io.Reader) (sc *StatusConfig, err error) {
	sc, err = s.ParseStatusConfig(body)
	if err == nil {
		err = s.ApplyStatusConfig(port, sc)
	}
	if err != nil {
		return nil, err
	}
	return sc, nil
}

// ApplyStatusConfig validates the config, fills in its defaults (times, match, port) and adds a copy of it to the port's statuses.
func (s *StatusManager) ApplyStatusConfig(port int, sc *StatusConfig) (err error) {
	if len(sc.Statuses) == 0 {
		return errors.New("no status")
	}
	for i, s := range sc.Statuses {
		if s < 0 {
			return errors.New("invalid status")
		} else if s == 0 {
			sc.Statuses[i] = 200
		}
	}
	if sc.Times < -1 {
		return errors.New("invalid status times")
	}
	if sc.Times == 0 {
		sc.Times = -1
	}
	if sc.Match, err = normalizedMatch(sc.Match); err != nil {
		return err
	}
	if sc.Port <= 0 {
		sc.Port = port
	}
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.PortStatus[sc.Port] == nil {
		s.PortStatus[sc.Port] = []*StatusConfig{}
	}
	// The manager keeps a copy. The caller keeps reading the config that it gave, while requests use the one of the
	// manager and count it down.
	s.PortStatus[sc.Port] = append(s.PortStatus[sc.Port], sc.snapshot())
	return nil
}

// normalizedMatch returns a copy of the match that is ready to be used. Requests are matched in lower case (their URI and
// their header names), so the prefix, the exact URI and the header names are given in lower case, whatever case they
// were configured in. The regex is compiled (it matches in any case), and a header is required to be present unless
// the match says otherwise.
func normalizedMatch(m *StatusMatch) (*StatusMatch, error) {
	n := &StatusMatch{HeaderMatches: []*StatusHeaderMatch{}}
	if m != nil {
		n.MethodMatch = m.MethodMatch
	}
	u := StatusURIMatch{}
	if m != nil && m.URIMatch != nil {
		u = *m.URIMatch
	}
	u.Prefix = strings.ToLower(u.Prefix)
	u.Exact = strings.ToLower(u.Exact)
	u.regexp = nil
	if u.Regex != "" {
		// Request URIs are matched in lower case, as they are for the prefix and the exact URI.
		re, err := regexp.Compile("(?i)" + u.Regex)
		if err != nil {
			return nil, err
		}
		u.regexp = re
	}
	n.URIMatch = &u
	if m != nil {
		for _, hm := range m.HeaderMatches {
			if hm == nil {
				continue
			}
			c := *hm
			c.Header = strings.ToLower(strings.TrimSpace(c.Header))
			present := true
			if c.Present != nil {
				present = *c.Present
			}
			c.Present = &present
			n.HeaderMatches = append(n.HeaderMatches, &c)
		}
	}
	return n, nil
}

// snapshot returns a copy of the config, which is safe to read, report and return while requests use the original.
// It must be called with the lock held, or on a config that is not shared yet.
func (s *StatusConfig) snapshot() *StatusConfig {
	cp := *s
	cp.Statuses = slices.Clone(s.Statuses)
	// Match is not changed after a config is created.
	return &cp
}

// Snapshot returns a copy of the configured statuses of all ports, for reporting them. They must not be read
// directly while requests are using them.
func (s *StatusManager) Snapshot() map[int][]*StatusConfig {
	s.lock.RLock()
	defer s.lock.RUnlock()
	snapshot := make(map[int][]*StatusConfig, len(s.PortStatus))
	for port, configs := range s.PortStatus {
		copies := make([]*StatusConfig, len(configs))
		for i, sc := range configs {
			copies[i] = sc.snapshot()
		}
		snapshot[port] = copies
	}
	return snapshot
}

// SetStatus sets a status for all requests of the port.
func (s *StatusManager) SetStatus(port int, statusCodes []int, times int, present bool) *StatusConfig {
	return s.SetStatusFor(port, "", "", "", "", nil, statusCodes, times, present)
}

// findOrRemoveStatusConfig finds (or removes) the config set for exactly the given URI, header and methods, under the lock.
func (s *StatusManager) findOrRemoveStatusConfig(port int, uriExact, uriPrefix, header, headerValue string, methods []string, present bool, remove bool) *StatusConfig {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.findOrRemoveStatusConfigLocked(port, uriExact, uriPrefix, header, headerValue, methods, present, remove)
}

// findOrRemoveStatusConfigLocked must be called with the lock held, since it removes configs. It finds the config that
// was set for exactly the given URI, header and methods: one that has other, or more, things to match is another
// config, as is one that was configured with a regex, which isn't something that can be set by the URI.
func (s *StatusManager) findOrRemoveStatusConfigLocked(port int, uriExact, uriPrefix, header, headerValue string, methods []string, present bool, remove bool) *StatusConfig {
	statuses := s.PortStatus[port]
	for i, sc := range statuses {
		if sc.isSetFor(uriExact, uriPrefix, header, headerValue, methods, present) {
			if remove {
				s.PortStatus[port] = statuses[0:i]
				s.PortStatus[port] = append(s.PortStatus[port], statuses[i+1:]...)
			}
			return sc
		}
	}
	return nil
}

// isSetFor tells if the config is the one that is made by setting a status for the URI, header and methods.
func (s *StatusConfig) isSetFor(uriExact, uriPrefix, header, headerValue string, methods []string, present bool) bool {
	if s.Match == nil {
		return false
	}
	um := s.Match.URIMatch
	if um == nil {
		um = &StatusURIMatch{}
	}
	if !strings.EqualFold(um.Exact, uriExact) || !strings.EqualFold(um.Prefix, uriPrefix) || um.Regex != "" || um.Not {
		return false
	}
	if header == "" {
		if len(s.Match.HeaderMatches) != 0 {
			return false
		}
	} else if len(s.Match.HeaderMatches) != 1 || !s.Match.HeaderMatches[0].matchOne(header, headerValue, present) {
		return false
	}
	return sameMethods(s.Match.MethodMatch, methods)
}

// sameMethods tells if the lists have the same methods, whatever the case and the order. None means all methods.
func sameMethods(a, b []string) bool {
	set := func(methods []string) map[string]bool {
		m := map[string]bool{}
		for _, method := range methods {
			m[strings.ToUpper(strings.TrimSpace(method))] = true
		}
		return m
	}
	sa, sb := set(a), set(b)
	if len(sa) != len(sb) {
		return false
	}
	for method := range sa {
		if !sb[method] {
			return false
		}
	}
	return true
}

// ParseMethods reads the methods that a status is set for, given as a comma separated list (e.g. "GET,POST"). The
// default is used when there is none. "*", "any" and "all" stand for every method, and are returned as no methods, as
// a status that is set for no particular method applies to all of them. It is not ok when a method isn't a name.
func ParseMethods(param string, defaultMethods ...string) (methods []string, ok bool) {
	param = strings.TrimSpace(param)
	if param == "" {
		return defaultMethods, true
	}
	seen := map[string]bool{}
	for _, m := range strings.Split(param, ",") {
		m = strings.ToUpper(strings.TrimSpace(m))
		if m == "" {
			continue
		}
		if m == "*" || m == "ANY" || m == "ALL" {
			return nil, true
		}
		for _, c := range m {
			if c < 'A' || c > 'Z' {
				return nil, false
			}
		}
		if !seen[m] {
			seen[m] = true
			methods = append(methods, m)
		}
	}
	return methods, len(methods) > 0
}

// SetStatusFor sets the status (limited to times, or forever) for the given URI, header and methods on the port, updating the config set for exactly those or else adding one; returns a copy.
func (s *StatusManager) SetStatusFor(port int, uriExact, uriPrefix, header, headerValue string, methods []string, statusCodes []int, times int, present bool) *StatusConfig {
	uriExact = strings.ToLower(uriExact)
	uriPrefix = strings.ToLower(uriPrefix)
	header = strings.ToLower(header)
	// Requests use the configs while they are being changed, so finding, changing and adding them is done under the
	// lock, as using a status is.
	s.lock.Lock()
	defer s.lock.Unlock()
	sc := s.findOrRemoveStatusConfigLocked(port, uriExact, uriPrefix, header, headerValue, methods, present, false)
	if sc != nil {
		sc.SetStatus(statusCodes, times)
	} else {
		sc = newStatusConfig(uriExact, uriPrefix, header, headerValue, methods, statusCodes, times, present)
		sc.Port = port
		s.PortStatus[port] = append(s.PortStatus[port], sc)
	}
	// A copy, as the caller reports it while requests use the config.
	return sc.snapshot()
}

// GetStatus returns the status that applies to any request on the port, counting its use.
func (s *StatusManager) GetStatus(port int) (status int, times int) {
	return s.GetStatusFor(port, "", nil, "")
}

// GetStatusFor finds the status that the request gets, and counts the use of it. See findStatusConfigLocked for which
// of the configured statuses is the one.
func (s *StatusManager) GetStatusFor(port int, uri string, headers map[string][]string, method string) (status int, times int) {
	// Not a read lock, as using a status counts it down.
	s.lock.Lock()
	defer s.lock.Unlock()
	if sc := s.findStatusConfigLocked(port, uri, headers, method); sc != nil {
		return sc.GetStatus()
	}
	return 0, 0
}

// PeekStatusFor tells the status that a request gets, and how many times it is left, without counting a use of it. It
// is for the ones that need to know if a status is forced, or to report it. Where the status is one of several, it is
// the first one.
func (s *StatusManager) PeekStatusFor(port int, uri string, headers map[string][]string, method string) (status int, times int) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if sc := s.findStatusConfigLocked(port, uri, headers, method); sc != nil && len(sc.Statuses) > 0 {
		return sc.Statuses[0], sc.Times
	}
	return 0, 0
}

// HasStatusFor tells if a status is forced for the request, whether for a limited number of times or forever, without
// counting a use of it.
func (s *StatusManager) HasStatusFor(port int, uri string, headers map[string][]string, method string) bool {
	status, _ := s.PeekStatusFor(port, uri, headers, method)
	return status > 0
}

// findStatusConfigLocked finds the config whose status the request gets. It does not change anything, but needs the
// lock to be held, since the configs change while they are used.
//
//   - The configs that match some of the requests (by URI, header, method) are tried before the ones that match every
//     request, so a status that is set for everything is what the requests get that no other status applies to. It
//     does not matter which of them was set first.
//   - Of the ones in a group, the first that was set and matches the request is the one.
//   - A config that is used up is passed over, so that the statuses that were set after it apply to the requests that
//     it matches.
//   - A config that was set to 0 for some requests keeps them from getting the status that is set for every request,
//     and the ones that were set after it. A config that was set to 0 for every request has nothing to say, it is
//     passed over like one that was never set.
func (s *StatusManager) findStatusConfigLocked(port int, uri string, headers map[string][]string, method string) *StatusConfig {
	statuses := s.PortStatus[port]
	if len(statuses) == 0 {
		return nil
	}
	uri = strings.ToLower(uri)
	lowerHeaders := util.ToLowerHeadersValues(headers)
	var forAll *StatusConfig
	for _, sc := range statuses {
		if sc.isUsedUp() || !sc.Match.match(uri, lowerHeaders, method) {
			continue
		}
		if !sc.Match.matchesAll() {
			return sc
		}
		if forAll == nil && len(sc.Statuses) > 0 {
			forAll = sc
		}
	}
	return forAll
}

// isUsedUp tells if the status was given a number of times, and all of them were used. A status that was set to 0
// is not used up, it never had a status to give.
func (s *StatusConfig) isUsedUp() bool {
	return s.Times == 0 && len(s.Statuses) > 0
}

// matchesAll tells if the match has nothing to tell the requests apart, so that it applies to all of them.
func (sm *StatusMatch) matchesAll() bool {
	if sm == nil {
		return true
	}
	if um := sm.URIMatch; um != nil && (um.Prefix != "" || um.Exact != "" || um.Regex != "") {
		return false
	}
	return len(sm.HeaderMatches) == 0 && len(sm.MethodMatch) == 0
}

// match tells if the request is the one that the match is for. The method is not matched when it is not known (empty),
// as it is not for the gRPC requests, or when the status is looked up to be reported.
func (sm *StatusMatch) match(uri string, headers map[string]string, method string) bool {
	if sm.URIMatch != nil {
		if sm.URIMatch.Prefix != "" {
			hasPrefix := strings.HasPrefix(uri, sm.URIMatch.Prefix)
			if hasPrefix == sm.URIMatch.Not {
				return false
			}
		}
		if sm.URIMatch.Exact != "" {
			isEqual := strings.EqualFold(uri, sm.URIMatch.Exact)
			if isEqual == sm.URIMatch.Not {
				return false
			}
		}
		if sm.URIMatch.regexp != nil {
			if sm.URIMatch.regexp.MatchString(uri) == sm.URIMatch.Not {
				return false
			}
		}
	}
	if len(sm.MethodMatch) > 0 && method != "" {
		found := false
		for _, m := range sm.MethodMatch {
			if strings.EqualFold(m, method) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if len(sm.HeaderMatches) == 0 {
		return true
	}
	matched := true
	for _, m := range sm.HeaderMatches {
		if !m.match(headers) {
			matched = false
			break
		}
	}
	return matched
}

// match tells if the headers satisfy the match: the header is absent if it is not meant to be present, else present and equal to the value if one is set.
func (m *StatusHeaderMatch) match(headers map[string]string) bool {
	hv, present := headers[strings.ToLower(m.Header)]
	if !*m.Present {
		return !present
	}
	if !present {
		return false
	}
	if m.HeaderValue == "" {
		return true
	}
	if strings.EqualFold(hv, m.HeaderValue) {
		return true
	}
	return false
}

// matchOne tells if the header name, value and presence are exactly the ones of the match.
func (m *StatusHeaderMatch) matchOne(h, hv string, present bool) bool {
	if *m.Present != present {
		return false
	}
	if !strings.EqualFold(h, m.Header) {
		return false
	}
	if !strings.EqualFold(hv, m.HeaderValue) {
		return false
	}
	return true
}

// SetStatus changes the config. It must be called with the lock of the StatusManager held (not a read lock), or on a
// config that is not shared.
func (s *StatusConfig) SetStatus(statusCodes []int, times int) bool {
	if len(statusCodes) > 0 && statusCodes[0] > 0 {
		s.Statuses = statusCodes
		s.Times = -1
		if times >= 1 {
			s.Times = times
		}
	} else {
		s.Statuses = []int{}
		s.Times = 0
	}
	return true
}

// GetStatus gives the status of the config, and counts its use down. Since it changes the config, it must be called
// with the lock of the StatusManager held (not a read lock), or on a config that is not shared.
func (s *StatusConfig) GetStatus() (status int, times int) {
	if s.Times >= 1 || s.Times == -1 {
		if s.Times >= 1 {
			s.Times--
		}
		if len(s.Statuses) > 0 {
			index := 0
			if len(s.Statuses) > 1 {
				index = types.Random(len(s.Statuses))
			}
			status = s.Statuses[index]
			s.StatusCount++
			s.LastStatus = status
			s.LastStatusIndex = index
			return status, s.Times
		}
	}
	return 0, 0
}

// Log describes in text what the config does on the port, for the given scope.
func (s *StatusConfig) Log(scope string, port int) string {
	statusFor := ""
	notURI := ""
	if s.Match.URIMatch.Not {
		notURI = "Not "
	}
	if s.Match.URIMatch.Prefix != "" {
		statusFor = fmt.Sprintf(" URI:[%sPrefix: %s]", notURI, s.Match.URIMatch.Prefix)
	} else if s.Match.URIMatch.Exact != "" {
		statusFor = fmt.Sprintf(" URI:[%sExact: %s]", notURI, s.Match.URIMatch.Exact)
	}
	if len(s.Match.HeaderMatches) > 0 {
		statusFor = fmt.Sprintf("%s Headers[", statusFor)
		for i, m := range s.Match.HeaderMatches {
			if i > 0 {
				statusFor = fmt.Sprintf("%s AND ", statusFor)
			}
			if m.Header != "" {
				if !*m.Present {
					statusFor = fmt.Sprintf("%s{No Header: %s}", statusFor, m.Header)
				} else {
					statusFor = fmt.Sprintf("%s{Header: %s}", statusFor, m.Header)
				}
			}
		}
		statusFor = fmt.Sprintf("%s]", statusFor)
	}
	msg := ""
	if len(s.Statuses) == 0 || s.Statuses[0] == 0 {
		msg = fmt.Sprintf("%s Port [%d] will respond normally with no forced status", scope, port)
	} else if s.Times > 0 {
		msg = fmt.Sprintf("%s Port [%d] will respond with forced statuses %+v for next [%d] requests", scope, port, s.Statuses, s.Times)
	} else if s.Times == -1 {
		msg = fmt.Sprintf("%s Port [%d] will respond with forced statuses %+v forever", scope, port, s.Statuses)
	} else {
		msg = fmt.Sprintf("%s Port [%d] will respond with no forced status as times count is 0", scope, port)
	}
	if statusFor != "" {
		msg = fmt.Sprintf("%s for %s", msg, statusFor)
	}
	return msg
}
