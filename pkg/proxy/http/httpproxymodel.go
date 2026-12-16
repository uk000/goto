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

package httpproxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"goto/pkg/invocation"
	"goto/pkg/server/intercept"
	gototls "goto/pkg/tls"
	"goto/pkg/types"
	"goto/pkg/util"
	"goto/pkg/util/payload"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"sync"

	"github.com/gorilla/mux"
)

type ITarget interface {
	GetName() string
	Enable()
	Disable()
	IsRunning() bool
	Stop()
	Close()
}

type TargetEndpointResponse struct {
	target     string
	endpoint   string
	requestURI string
	url        string
	response   *invocation.InvocationResultResponse
}

type TargetMatch struct {
	URI       string                 `yaml:"uri" json:"uri"`
	URIPrefix string                 `yaml:"uriPrefix" json:"uriPrefix"`
	Headers   map[string]string      `yaml:"headers" json:"headers"`
	Vars      map[string]*util.Match `yaml:"vars" json:"vars"`
	uriRegexp *regexp.Regexp
	router    *mux.Router
}

type Keys struct {
	Add    map[string]string `yaml:"add" json:"add"`
	Remove []string          `yaml:"remove" json:"remove"`
	Map    map[string]string `yaml:"map" json:"map"`
	Lower  bool              `yaml:"lower" json:"lower"`
}

type TrafficConfig struct {
	Delay       *types.Delay `yaml:"delay" json:"delay"`
	Retries     int          `yaml:"retries" json:"retries"`
	RetryDelay  *types.Delay `yaml:"retryDelay" json:"retryDelay"`
	RetryOn     []int        `yaml:"retryOn" json:"retryOn"`
	Payload     bool         `yaml:"payload" json:"payload"`
	JsonPayload bool         `yaml:"jsonPayload" json:"jsonPayload"`
	YamlPayload bool         `yaml:"yamlPayload" json:"yamlPayload"`
	Transparent bool         `yaml:"transparent" json:"transparent"`
	Stream      bool         `yaml:"stream" json:"stream"`
}

type TrafficTransform struct {
	URIMap         map[string]string `yaml:"uriMap" json:"uriMap"`
	Headers        *Keys             `yaml:"headers" json:"headers"`
	Queries        *Keys             `yaml:"queries" json:"queries"`
	Payload        string            `yaml:"payload" json:"payload"`
	StripURI       string            `yaml:"stripURI" json:"stripURI"`
	RequestId      *types.RequestId  `yaml:"requestId" json:"requestId"`
	stripURIRegexp *regexp.Regexp
	// The headers are changed through the admin API while requests use them.
	lock sync.RWMutex
}

type TargetEndpoint struct {
	URL          string        `yaml:"url" json:"url"`
	Method       string        `yaml:"method" json:"method"`
	Protocol     string        `yaml:"protocol" json:"protocol"`
	Authority    string        `yaml:"authority" json:"authority"`
	IsTLS        bool          `yaml:"tls" json:"tls"`
	ALPN         *gototls.ALPN `yaml:"alpn" json:"alpn"`
	ClientCert   string        `yaml:"clientCert" json:"clientCert"`
	RequestCount int           `yaml:"requestCount" json:"requestCount"`
	Concurrent   int           `yaml:"concurrent" json:"concurrent"`
	Payload      bool          `yaml:"payload" json:"payload"`
	JsonPayload  bool          `yaml:"jsonPayload" json:"jsonPayload"`
	YamlPayload  bool          `yaml:"yamlPayload" json:"yamlPayload"`
	Transparent  bool          `yaml:"transparent" json:"transparent"`
	Stream       bool          `yaml:"stream" json:"stream"`
	CallCount    int           `yaml:"-" json:"callCount"`
	name         string
	target       *Target
	lock         sync.RWMutex
}

type EndpointInvocation struct {
	proxyPort int
	ep        *TargetEndpoint
	is        *invocation.InvocationSpec
	target    *Target
	// delay is the artificial delay that the traffic config of the endpoint makes the proxy apply before each call to
	// the endpoint, as a duration. It is empty if the traffic config has no delay.
	delay string
	// The invocations of requests are registered one at a time. Registering one sets the transport of the shared spec,
	// which creating the spec of another one (a copy of the shared one) reads.
	registerLock sync.Mutex
}

type TargetTrigger struct {
	MatchAny      []*TargetMatch    `yaml:"matchAny" json:"matchAny"`
	Endpoints     []string          `yaml:"endpoints" json:"endpoints"`
	Transform     *TrafficTransform `yaml:"transform" json:"transform"`
	TrafficConfig *TrafficConfig    `yaml:"trafficConfig" json:"trafficConfig"`
	CallCount     int               `yaml:"-" json:"callCount"`
	name          string
	epSpecs       map[string]*EndpointInvocation
	exactMatches  []*TargetMatch
	prefixMatches []*TargetMatch
	lock          sync.RWMutex
}

type Target struct {
	Port          int                        `yaml:"-" json:"port"`
	Name          string                     `yaml:"name" json:"name"`
	Enabled       bool                       `yaml:"enabled" json:"enabled"`
	Endpoints     map[string]*TargetEndpoint `yaml:"endpoints" json:"endpoints"`
	Triggers      map[string]*TargetTrigger  `yaml:"triggers" json:"triggers"`
	Transform     *TrafficTransform          `yaml:"transform" json:"transform"`
	TrafficConfig *TrafficConfig             `yaml:"trafficConfig" json:"trafficConfig"`
	CallCount     int                        `yaml:"-" json:"callCount"`
	streaming     bool
	lock          sync.RWMutex
}

type MatchedTarget struct {
	target         *Target
	trigger        *TargetTrigger
	endpoints      map[string]*EndpointInvocation
	transform      *TrafficTransform
	trafficConfig  *TrafficConfig
	matchedURI     string
	matchedHeaders map[string]string
	captureKeys    map[string]string
}

type TargetTracker struct {
	callCount          int
	writeSinceLastDrop int
	isRunning          bool
	stopChan           chan bool
}

type UpstreamResults map[string]map[string][]*invocation.InvocationResultResponse

// UpstreamStatuses has the status of every upstream call by target and endpoint, in the order that the calls were
// collected.
type UpstreamStatuses map[string]map[string][]int

// add records the status of a call to the endpoint of the target.
func (s UpstreamStatuses) add(target, endpoint string, status int) {
	if s[target] == nil {
		s[target] = map[string][]int{}
	}
	s[target][endpoint] = append(s[target][endpoint], status)
}

// MarshalJSON writes the status of an endpoint that was called once as that status, and the statuses of an endpoint
// that was called several times (by its request count and concurrency) as the list of them, so that the statuses of
// all the calls are reported and not just the one of the last.
func (s UpstreamStatuses) MarshalJSON() ([]byte, error) {
	out := make(map[string]map[string]interface{}, len(s))
	for target, endpoints := range s {
		out[target] = make(map[string]interface{}, len(endpoints))
		for endpoint, statuses := range endpoints {
			if len(statuses) == 1 {
				out[target][endpoint] = statuses[0]
			} else {
				out[target][endpoint] = statuses
			}
		}
	}
	return json.Marshal(out)
}

type ProxyResponse struct {
	UpResponseRange []int `yaml:"upResponseRange" json:"upResponseRange"`
	ProxyResponse   int   `yaml:"proxyResponse" json:"proxyResponse"`
}

type Proxy struct {
	Port           int                `yaml:"port" json:"port"`
	Targets        map[string]*Target `yaml:"targets" json:"targets"`
	Enabled        bool               `yaml:"enabled" json:"enabled"`
	ProxyResponses []*ProxyResponse   `yaml:"proxyResponses" json:"proxyResponses"`
	HTTPTracker    *HTTPProxyTracker  `yaml:"-" json:"tracker"`
	Router         *mux.Router        `yaml:"-" json:"-"`
	lock           sync.RWMutex
}

type ProxyTargets map[string]*MatchedTarget

type RequestContext struct {
	path        string
	method      string
	vars        map[string]string
	headers     map[string]string
	queries     map[string]string
	body        io.Reader
	rs          *util.RequestStore
	r           *http.Request
	respChan    chan byte
	w           http.ResponseWriter
	fw          intercept.FlushWriter
	c           chan []byte
	cw          io.Writer
	sendPayload bool
	sendHeaders bool
	yaml        bool
	parseJson   bool
	parseYaml   bool
	// proxyResponses are the mappings of the statuses of the upstreams to the status of the proxy, as they were when the
	// request started.
	proxyResponses []*ProxyResponse
	// The endpoints of a request report their response headers to the same response, from goroutines of their own.
	// headersLock guards them, and what is told by them below.
	headersLock sync.Mutex
	// streamStatus is the status of the first endpoint that streams to answer (as the proxy answers with it), and streamed
	// tells that the head of the response was sent for the stream, which is once and with the first bytes of it.
	streamStatus int
	streamed     bool
	streamOnce   sync.Once
	bodyOnce     sync.Once
	bodyContent  []byte
}

// bodyReader gives a reader of the body of the request for an endpoint of its own, as the endpoints of a request all
// send the same body, and a body can be read once.
func (rc *RequestContext) bodyReader() io.Reader {
	rc.bodyOnce.Do(func() {
		if rr, ok := rc.body.(*util.ReReader); ok {
			rc.bodyContent = rr.Content
		} else if rc.body != nil {
			rc.bodyContent = util.ReadBytes(rc.body)
		}
	})
	if len(rc.bodyContent) == 0 {
		return nil
	}
	return bytes.NewReader(rc.bodyContent)
}

// newProxy creates an enabled proxy for the port, with no targets, a fresh tracker and a router for its target URIs.
func newProxy(port int) *Proxy {
	p := &Proxy{
		Port:        port,
		Targets:     map[string]*Target{},
		Enabled:     true,
		HTTPTracker: NewHTTPTracker(),
		Router:      mux.NewRouter().SkipClean(true),
	}
	configureRouter(p.Router)
	return p
}

// newHTTPTarget creates an empty target.
func newHTTPTarget() *Target {
	return &Target{}
}

// parseTarget reads a target as JSON or YAML from the reader, and checks that it has a name, endpoints with URLs, and triggers with matches and endpoints.
func parseTarget(r io.Reader) (*Target, error) {
	target := newHTTPTarget()
	if err := payload.ReadJsonOrYamlPayloadFromBody(r, target); err != nil {
		return nil, err
	}
	if target.Name == "" {
		return nil, errors.New("target name missing")
	}
	if target.Endpoints == nil {
		return nil, errors.New("target endpoints missing")
	}
	for name, ep := range target.Endpoints {
		if ep.URL == "" {
			return nil, fmt.Errorf("target endpoint [%s] missing url", name)
		}
	}
	if len(target.Triggers) == 0 {
		return nil, fmt.Errorf("At least one trigger is required")
	}
	for i, t := range target.Triggers {
		if len(t.MatchAny) == 0 {
			return nil, fmt.Errorf("target trigger [%s] must specify matchAny", i)
		}
		if len(t.Endpoints) == 0 {
			return nil, fmt.Errorf("target trigger [%s] must specify one endpoint", i)
		}
	}
	return target, nil
}

// enable enables or disables the proxy.
func (p *Proxy) enable(enable bool) {
	p.lock.Lock()
	defer p.lock.Unlock()
	p.Enabled = enable
}

// isEnabled tells whether the proxy is enabled.
func (p *Proxy) isEnabled() bool {
	p.lock.RLock()
	defer p.lock.RUnlock()
	return p.Enabled
}

// setProxyResponses replaces the status mappings that the proxy uses for the responses of its upstreams.
func (p *Proxy) setProxyResponses(responses []*ProxyResponse) {
	p.lock.Lock()
	defer p.lock.Unlock()
	p.ProxyResponses = responses
}

// getProxyResponses returns the status mappings that the proxy uses for the responses of its upstreams.
func (p *Proxy) getProxyResponses() []*ProxyResponse {
	p.lock.RLock()
	defer p.lock.RUnlock()
	return p.ProxyResponses
}

// getTargets returns the targets, as a copy of the map that is changed as targets are added and removed.
func (p *Proxy) getTargets() map[string]*Target {
	p.lock.RLock()
	defer p.lock.RUnlock()
	return maps.Clone(p.Targets)
}

// MarshalJSON reports the proxy as it is at the moment, while requests keep updating its trackers and targets.
func (p *Proxy) MarshalJSON() ([]byte, error) {
	p.lock.RLock()
	defer p.lock.RUnlock()
	return json.Marshal(struct {
		Port           int                `json:"port"`
		Targets        map[string]*Target `json:"targets"`
		Enabled        bool               `json:"enabled"`
		ProxyResponses []*ProxyResponse   `json:"proxyResponses"`
		HTTPTracker    *HTTPProxyTracker  `json:"tracker"`
	}{p.Port, p.Targets, p.Enabled, p.ProxyResponses, p.HTTPTracker.snapshot()})
}

// MarshalJSON reports the target as it is at the moment, while requests keep updating its call counts.
func (t *Target) MarshalJSON() ([]byte, error) {
	t.lock.RLock()
	defer t.lock.RUnlock()
	type plain Target
	return json.Marshal((*plain)(t))
}

// MarshalJSON serializes the trigger under its read lock.
func (t *TargetTrigger) MarshalJSON() ([]byte, error) {
	t.lock.RLock()
	defer t.lock.RUnlock()
	type plain TargetTrigger
	return json.Marshal((*plain)(t))
}

// MarshalJSON serializes the endpoint under its read lock.
func (ep *TargetEndpoint) MarshalJSON() ([]byte, error) {
	ep.lock.RLock()
	defer ep.lock.RUnlock()
	type plain TargetEndpoint
	return json.Marshal((*plain)(ep))
}

// addProxyPath returns the subrouter of the proxy for the path prefix, creating and registering it if it doesn't exist.
func (p *Proxy) addProxyPath(path string) *mux.Router {
	proxyLock.Lock()
	defer proxyLock.Unlock()
	if proxyRouters[p.Port] == nil {
		proxyRouters[p.Port] = map[string]*mux.Router{}
	}
	if proxyRouters[p.Port][path] == nil {
		proxyRouters[p.Port][path] = p.Router.PathPrefix(path).Subrouter()
		configureRouter(proxyRouters[p.Port][path])
	}
	return proxyRouters[p.Port][path]
}

// AddTarget registers the URI matches of the target's triggers with the router, prepares their endpoint invocations and transforms, and adds the target to the proxy.
func (p *Proxy) AddTarget(t *Target) error {
	for _, trigger := range t.Triggers {
		for _, match := range trigger.MatchAny {
			//Registering URI with mux, so that the URI's embedded vars are extracted by mux
			uri := match.URI
			prefix := false
			if uri != "" {
				trigger.exactMatches = append(trigger.exactMatches, match)
				prefix = false
			} else {
				uri = match.URIPrefix
				trigger.prefixMatches = append(trigger.prefixMatches, match)
				prefix = true
			}
			rootURI, suffix := util.GetRootURI(uri)
			if rootURI == "" {
				rootURI = "/"
			}
			match.router = p.addProxyPath(rootURI)
			if re, err := util.BuildURIMatcherForRouter(suffix, prefix, ProxyRequest, match.router); err == nil {
				match.uriRegexp = re
			} else {
				return err
			}
		}
	}
	for epName, ep := range t.Endpoints {
		ep.name = epName
		ep.target = t
		if ep.RequestCount == 0 {
			ep.RequestCount = 1
		}
		if ep.Concurrent == 0 {
			ep.Concurrent = 1
		}
		if t.TrafficConfig != nil {
			if t.TrafficConfig.Stream {
				ep.Stream = true
			}
			if t.TrafficConfig.Payload {
				ep.Payload = true
			}
			if t.TrafficConfig.JsonPayload {
				ep.JsonPayload = true
			}
			if t.TrafficConfig.YamlPayload {
				ep.YamlPayload = true
			}
		}
		if ep.Stream {
			t.streaming = true
		}
	}
	for triggerName, trigger := range t.Triggers {
		trigger.name = triggerName
		for _, m := range trigger.MatchAny {
			for _, v := range m.Vars {
				v.Prepare()
			}
		}
		if trigger.Transform != nil {
			trigger.Transform.prepare()
		}
		trigger.epSpecs = map[string]*EndpointInvocation{}
		for _, epName := range trigger.Endpoints {
			ep := t.Endpoints[epName]
			if ep == nil {
				return fmt.Errorf("Target [%s] Trigger [%s] refers to Endpoint [%s] but endpoint not defined under target", t.Name, triggerName, epName)
			}
			tc := trigger.TrafficConfig
			if tc == nil {
				tc = t.TrafficConfig
			}
			if is, err := ep.prepareInvocationSpec(tc); err != nil {
				return err
			} else {
				trigger.epSpecs[epName] = &EndpointInvocation{
					proxyPort: p.Port,
					ep:        ep,
					is:        is,
					target:    t,
					delay:     artificialDelay(tc, is),
				}
			}
			ep.target = t
		}
	}
	if t.Transform != nil {
		t.Transform.prepare()
	}
	p.lock.Lock()
	defer p.lock.Unlock()
	p.Targets[t.Name] = t
	return nil
}

// getTarget returns the named target, or nil if there is none.
func (p *Proxy) getTarget(name string) *Target {
	p.lock.Lock()
	defer p.lock.Unlock()
	return p.Targets[name]
}

// clearTargets removes all the targets of the proxy.
func (p *Proxy) clearTargets() {
	p.lock.Lock()
	defer p.lock.Unlock()
	p.Targets = map[string]*Target{}
}

// removeTarget removes the named target, and tells whether it existed.
func (p *Proxy) removeTarget(target string) bool {
	p.lock.Lock()
	defer p.lock.Unlock()
	if p.Targets[target] != nil {
		delete(p.Targets, target)
		return true
	}
	return false
}

// enableTarget enables or disables the named target, and tells whether it exists.
func (p *Proxy) enableTarget(target string, enable bool) bool {
	p.lock.Lock()
	defer p.lock.Unlock()
	if t := p.Targets[target]; t != nil {
		// The target is also reported (marshalled) under its own lock, without the one of the proxy.
		t.lock.Lock()
		t.Enabled = enable
		t.lock.Unlock()
		return true
	}
	return false
}

// hasAnyTargets tells whether the proxy has any targets.
func (p *Proxy) hasAnyTargets() bool {
	p.lock.RLock()
	defer p.lock.RUnlock()
	return len(p.Targets) > 0
}

// addRemoveHeader adds a header to, or removes it from, the transform of the named target's trigger, and tells whether the target exists.
func (p *Proxy) addRemoveHeader(targetName, triggerName, header, value string, remove bool) bool {
	p.lock.Lock()
	target := p.Targets[targetName]
	p.lock.Unlock()
	if target == nil {
		return false
	}
	return target.addRemoveHeader(triggerName, header, value, remove)
}

// addRemoveHeader changes the header in the transform of the trigger if one is named, or else in the transform of the target and of all its triggers.
func (t *Target) addRemoveHeader(triggerName, header, value string, remove bool) bool {
	t.lock.Lock()
	defer t.lock.Unlock()
	if triggerName != "" {
		trigger := t.Triggers[triggerName]
		if trigger == nil {
			return false
		}
		return trigger.addRemoveHeader(header, value, remove)
	}
	if t.Transform == nil {
		t.Transform = &TrafficTransform{}
	}
	t.Transform.addRemoveHeader(header, value, remove)
	for _, tr := range t.Triggers {
		tr.lock.Lock()
		if tr.Transform == nil {
			tr.Transform = t.Transform
		} else if tr.Transform != t.Transform {
			// A trigger that shares the transform of the target has the header already.
			tr.Transform.addRemoveHeader(header, value, remove)
		}
		tr.lock.Unlock()
	}
	return true
}

// addRemoveHeader changes the header in the transform of the trigger, creating the transform if it has none.
func (t *TargetTrigger) addRemoveHeader(header, value string, remove bool) bool {
	t.lock.Lock()
	defer t.lock.Unlock()
	if t.Transform == nil {
		t.Transform = &TrafficTransform{}
	}
	return t.Transform.addRemoveHeader(header, value, remove)
}

// addRemoveHeader records the header to add with its value, or to remove, in the transform.
func (t *TrafficTransform) addRemoveHeader(header, value string, remove bool) bool {
	t.lock.Lock()
	defer t.lock.Unlock()
	if t.Headers == nil {
		t.Headers = &Keys{}
	}
	if remove {
		if !slices.Contains(t.Headers.Remove, header) {
			t.Headers.Remove = append(t.Headers.Remove, header)
		}
	} else {
		if t.Headers.Add == nil {
			t.Headers.Add = map[string]string{}
		}
		t.Headers.Add[header] = value
	}
	return true
}

// clearHeaders clears the header, or all the headers if none is given, of the named target's trigger, and tells whether the target exists.
func (p *Proxy) clearHeaders(targetName, triggerName, header string) bool {
	p.lock.Lock()
	target := p.Targets[targetName]
	defer p.lock.Unlock()
	if target != nil {
		return target.clearHeaders(triggerName, header)
	}
	return false
}

// clearHeaders clears the header in the transform of the trigger if one is named, or else in the transforms of the target and of all its triggers.
func (t *Target) clearHeaders(triggerName, header string) bool {
	t.lock.Lock()
	defer t.lock.Unlock()
	if triggerName != "" {
		trigger := t.Triggers[triggerName]
		if trigger == nil {
			return false
		}
		return trigger.clearHeaders(header)
	}
	if t.Transform != nil {
		t.Transform.clearHeaders(header)
	}
	for _, tr := range t.Triggers {
		tr.lock.RLock()
		transform := tr.Transform
		tr.lock.RUnlock()
		if transform != nil && transform != t.Transform {
			transform.clearHeaders(header)
		}
	}
	return true
}

// clearHeaders clears the header in the transform of the trigger, and tells whether the trigger has one.
func (t *TargetTrigger) clearHeaders(header string) bool {
	t.lock.Lock()
	defer t.lock.Unlock()
	if t.Transform != nil {
		return t.Transform.clearHeaders(header)
	}
	return false
}

// clearHeaders removes the header, or all the headers if none is given, from the add and remove lists of the transform.
func (t *TrafficTransform) clearHeaders(header string) bool {
	t.lock.Lock()
	defer t.lock.Unlock()
	if t.Headers != nil {
		if header != "" {
			delete(t.Headers.Add, header)
			t.Headers.Remove = slices.DeleteFunc(t.Headers.Remove, func(h string) bool { return h == header })
		} else {
			t.Headers.Add = map[string]string{}
			t.Headers.Remove = []string{}
		}
	}
	return true
}
