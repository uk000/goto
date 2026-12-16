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

package startup

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"goto/ctl"
	"goto/pkg/server/request/validation"
	"goto/pkg/server/response/payload"
	utilpayload "goto/pkg/util/payload"
)

func httpPayloadOf(body string, prefixes ...string) *payload.ResponsePayload {
	rp := &payload.ResponsePayload{Payload: []byte(body), ContentType: "text/plain"}
	for _, p := range prefixes {
		rp.RequestMatches = append(rp.RequestMatches, &payload.RequestMatch{URIPrefix: p})
	}
	return rp
}

func TestLoadHTTPNothingToLoad(t *testing.T) {
	resetState(t)
	loadHTTP(nil)
	clearHTTP(nil)
	loadHTTP(&ctl.HTTP{})
	loadHTTP(&ctl.HTTP{Servers: []*ctl.HTTPServerConfig{nil, {Port: newPort()}}}) // an entry without anything, and a server without a response
	clearHTTP(&ctl.HTTP{Servers: []*ctl.HTTPServerConfig{nil}})
}

func TestLoadHTTPServesThePayloadsOfEachServer(t *testing.T) {
	resetState(t)
	p1, p2 := newPort(), newPort()
	loadHTTP(&ctl.HTTP{Servers: []*ctl.HTTPServerConfig{
		{Port: p1, Response: &ctl.HTTPResponse{Payloads: []*payload.ResponsePayload{httpPayloadOf("one", "/one"), httpPayloadOf("two", "/two", "/second")}}},
		{Port: p2, Response: &ctl.HTTPResponse{Payloads: []*payload.ResponsePayload{httpPayloadOf("other", "/one")}}},
	}})
	for _, tc := range []struct {
		port      int
		uri, body string
	}{
		{p1, "/one", "one"}, {p1, "/two", "two"}, {p1, "/second", "two"}, {p1, "/ONE/more", "one"}, {p2, "/one", "other"},
	} {
		if body, ok := httpPayload(tc.port, tc.uri); !ok || body != tc.body {
			t.Errorf("port %d %s: payload = %q, %t, want %q", tc.port, tc.uri, body, ok, tc.body)
		}
	}
	if _, ok := httpPayload(p2, "/two"); ok {
		t.Error("a payload of one server is served by another")
	}
	if _, ok := httpPayload(p1, "/unknown"); ok {
		t.Error("a URI without a payload has one")
	}
}

func TestLoadHTTPSkipsPayloadsThatAreNotValid(t *testing.T) {
	resetState(t)
	port := newPort()
	logged := captureLog(t)
	loadHTTP(&ctl.HTTP{Servers: []*ctl.HTTPServerConfig{{Port: port, Response: &ctl.HTTPResponse{Payloads: []*payload.ResponsePayload{
		nil,
		httpPayloadOf("no uri", ""), // a match must have a URI
		httpPayloadOf("valid", "/valid"),
	}}}}})
	if body, ok := httpPayload(port, "/valid"); !ok || body != "valid" {
		t.Errorf("the payload after the ones that are not valid = %q, %t", body, ok)
	}
	if !strings.Contains(logged.String(), "Error processing HTTP response") {
		t.Errorf("the payload without a URI match was not reported: %s", logged.String())
	}
}

func TestClearHTTPRemovesThePayloadsOfItsServersOnly(t *testing.T) {
	resetState(t)
	p1, p2 := newPort(), newPort()
	h1 := &ctl.HTTP{Servers: []*ctl.HTTPServerConfig{{Port: p1, Response: &ctl.HTTPResponse{Payloads: []*payload.ResponsePayload{httpPayloadOf("a", "/a")}}}}}
	h2 := &ctl.HTTP{Servers: []*ctl.HTTPServerConfig{{Port: p2, Response: &ctl.HTTPResponse{Payloads: []*payload.ResponsePayload{httpPayloadOf("b", "/b")}}}}}
	loadHTTP(h1)
	loadHTTP(h2)
	clearHTTP(h1)
	if _, ok := httpPayload(p1, "/a"); ok {
		t.Error("the payload of the cleared server is still served")
	}
	if _, ok := httpPayload(p2, "/b"); !ok {
		t.Error("the payload of the other server was cleared")
	}
}

func TestLoadConfigHTTPFromYAML(t *testing.T) {
	resetState(t)
	port := newPort()
	loadConfig(parse(t, "yaml.yaml", fmt.Sprintf(`
http:
  servers:
  - port: %d
    response:
      payloads:
      - payload: "from yaml"
        contentType: text/plain
        matches:
        - uriPrefix: /yaml
      -
`, port)))
	if body, ok := httpPayload(port, "/yaml"); !ok || body != "from yaml" {
		t.Errorf("payload = %q, %t", body, ok)
	}
}

func validationsYAML(port int, uriPrefix, header string) string {
	return fmt.Sprintf(`
http:
  servers:
  - port: %d
    request:
      validations:
      - match:
          uriPrefix: %s
        validate:
          headers:
          - name: %s
            isPresent: true
        capture:
          headers:
            %s: "{key}"
        invalidResponse:
          statusCode: 422
          payload: "missing %s"
    response:
      payloads:
      - payload: "served"
        contentType: text/plain
        matches:
        - uriPrefix: %s
`, port, uriPrefix, header, header, header, uriPrefix)
}

func TestLoadConfigHTTPAddsTheRequestValidationsWithTheResponsePayloads(t *testing.T) {
	resetState(t)
	port := newPort()
	loadConfig(parse(t, "validations.yaml", validationsYAML(port, "/orders", "X-Key")))
	got := validation.GetPortValidations(port)
	if len(got) != 1 {
		t.Fatalf("validations of the port = %d, want the one of the config", len(got))
	}
	v := got[0]
	if v.Match == nil || v.Match.URIPrefix != "/orders" || v.Validate == nil || len(v.Validate.Headers) != 1 || v.Validate.Headers[0].Name != "X-Key" ||
		v.Capture == nil || v.InvalidResponse == nil || v.InvalidResponse.StatusCode != 422 || v.InvalidResponse.Payload != "missing X-Key" {
		t.Errorf("validation = %+v, want what the config says", v)
	}
	if ok, failures := v.Check(http.Header{}, nil); ok || len(failures) != 1 || failures[0].Name != "X-Key" {
		t.Errorf("a request without the header: valid = %t, failures %v, want it to fail the validation that was loaded", ok, failures)
	}
	if ok, _ := v.Check(http.Header{"X-Key": {"k"}}, nil); !ok {
		t.Errorf("a request with the header is not valid")
	}
	if body, ok := httpPayload(port, "/orders"); !ok || body != "served" {
		t.Errorf("payload = %q, %t, want the one of the config, which the requests that are valid get", body, ok)
	}
}

func TestLoadHTTPAddsNoRequestValidationsUnlessAllAreValid(t *testing.T) {
	resetState(t)
	port := newPort()
	logged := captureLog(t)
	valid := &utilpayload.Validation{Validate: &utilpayload.RequestValidation{Headers: []*utilpayload.HeaderValidation{{Name: "X-A", IsPresent: true}}}}
	notValid := &utilpayload.Validation{Validate: &utilpayload.RequestValidation{Headers: []*utilpayload.HeaderValidation{{Name: "X-B"}}}}
	loadHTTP(&ctl.HTTP{Servers: []*ctl.HTTPServerConfig{{Port: port,
		Request:  &ctl.HTTPRequest{Validations: []*utilpayload.Validation{valid, notValid}},
		Response: &ctl.HTTPResponse{Payloads: []*payload.ResponsePayload{httpPayloadOf("still served", "/still")}},
	}}})
	if got := validation.GetPortValidations(port); len(got) != 0 {
		t.Errorf("validations = %d, want none, as one of them is not valid", len(got))
	}
	if !strings.Contains(logged.String(), "Error processing HTTP request validations: validation 2") {
		t.Errorf("the validation that is not valid was not reported: %s", logged.String())
	}
	if body, ok := httpPayload(port, "/still"); !ok || body != "still served" {
		t.Errorf("payload = %q, %t, want the payloads to be loaded all the same", body, ok)
	}
	loadHTTP(&ctl.HTTP{Servers: []*ctl.HTTPServerConfig{{Port: port, Request: &ctl.HTTPRequest{}}, {Port: port}}})
}

func TestClearHTTPRemovesTheValidationsOfTheConfigAndNotTheOthersOfThePort(t *testing.T) {
	resetState(t)
	port := newPort()
	other := &utilpayload.Validation{Validate: &utilpayload.RequestValidation{Headers: []*utilpayload.HeaderValidation{{Name: "X-Api", IsPresent: true}}}}
	if err := validation.AddValidations(port, []*utilpayload.Validation{other}); err != nil {
		t.Fatal(err)
	}
	mine := &utilpayload.Validation{Validate: &utilpayload.RequestValidation{Headers: []*utilpayload.HeaderValidation{{Name: "X-Cfg", IsPresent: true}}}}
	h := &ctl.HTTP{Servers: []*ctl.HTTPServerConfig{nil, {Port: port, Request: &ctl.HTTPRequest{Validations: []*utilpayload.Validation{mine}}}}}
	loadHTTP(h)
	if got := validation.GetPortValidations(port); len(got) != 2 || got[0] != other || got[1] != mine {
		t.Fatalf("validations = %v, want the one that the port had and the one of the config", got)
	}
	clearHTTP(h)
	if got := validation.GetPortValidations(port); len(got) != 1 || got[0] != other {
		t.Errorf("validations = %v, want only the one that the config did not add", got)
	}
}

func TestReloadingAConfigReplacesItsRequestValidations(t *testing.T) {
	resetState(t)
	port := newPort()
	loadConfig(parse(t, "reload.yaml", validationsYAML(port, "/orders", "X-Key")))
	loadConfig(parse(t, "reload.yaml", validationsYAML(port, "/items", "X-Token")))
	got := validation.GetPortValidations(port)
	if len(got) != 1 || got[0].Match.URIPrefix != "/items" || got[0].Validate.Headers[0].Name != "X-Token" {
		t.Fatalf("validations = %+v, want only the one of the file as it is now", got)
	}
	removeConfigs("/configs/reload.yaml")
	if got := validation.GetPortValidations(port); len(got) != 0 {
		t.Errorf("validations = %v, want them removed with the file", got)
	}
}
