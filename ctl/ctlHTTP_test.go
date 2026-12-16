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

package ctl

import (
	"encoding/json"
	"goto/pkg/global"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"
)

func TestProcessHTTPSendsThePayloadsOfEveryServer(t *testing.T) {
	r := newRemote(t)
	useRemote(t, r.URL)
	config := ParseConfig("http.yaml", []byte(`
http:
  servers:
  - port: 8080
    response:
      payloads:
      - uriMatch: /one
        contentType: text/plain
      - uriMatch: /two
  - port: 9090
    response:
      payloads:
      - uriMatch: /three
  - port: 7070
`))
	if config == nil {
		t.Fatal("config not parsed")
	}
	within(t, "processHTTP", func() { processHTTP(config) })
	got := r.got()
	if len(got) != 3 {
		t.Fatalf("requests = %+v, want one per payload", got)
	}
	for i, want := range []struct{ path, uri string }{
		{"/port=8080/server/response/payload/set/matches", "/one"},
		{"/port=8080/server/response/payload/set/matches", "/two"},
		{"/port=9090/server/response/payload/set/matches", "/three"},
	} {
		if got[i].Method != "POST" || got[i].Path != want.path || got[i].ContentType != "application/json" {
			t.Errorf("request %d = %+v, want a POST of JSON to %s", i, got[i], want.path)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(got[i].Body), &payload); err != nil || payload["uriMatch"] != want.uri {
			t.Errorf("request %d body = %s, %v, want the payload of %s", i, got[i].Body, err, want.uri)
		}
	}
	if got[0].Body == "" || !json.Valid([]byte(got[0].Body)) {
		t.Errorf("body = %q", got[0].Body)
	}
}

func TestProcessHTTPWithNothingSendsNothing(t *testing.T) {
	r := newRemote(t)
	useRemote(t, r.URL)
	within(t, "processHTTP", func() {
		processHTTP(&GotoConfig{})
		processHTTP(&GotoConfig{HTTP: &HTTP{}})
		processHTTP(&GotoConfig{HTTP: &HTTP{Servers: []*HTTPServerConfig{{Port: 1}, {Port: 2, Response: &HTTPResponse{}}}}})
	})
	if got := r.got(); len(got) != 0 {
		t.Errorf("requests = %v, want none", got)
	}
}

func TestProcessHTTPResponseWhenTheRemoteFails(t *testing.T) {
	r := newRemote(t)
	r.setStatus(http.StatusBadRequest)
	useRemote(t, r.URL)
	config := ParseConfig("http.yaml", []byte("http:\n  servers:\n  - port: 80\n    response:\n      payloads:\n      - uriMatch: /a\n      - uriMatch: /b\n"))
	within(t, "processHTTP", func() { processHTTP(config) })
	if got := r.got(); len(got) != 2 {
		t.Errorf("requests = %d, want both payloads to be tried", len(got))
	}
}

func TestProcessHTTPResponseWhenTheRemoteIsGone(t *testing.T) {
	r := newRemote(t)
	url := r.URL
	r.Close()
	useRemote(t, url)
	config := ParseConfig("http.yaml", []byte("http:\n  servers:\n  - port: 80\n    response:\n      payloads:\n      - uriMatch: /a\n"))
	within(t, "processHTTP", func() { processHTTP(config) })
}

func TestProcessHTTPSendsTheRequestValidationsOfAServerInOneCall(t *testing.T) {
	r := newRemote(t)
	useRemote(t, r.URL)
	config := ParseConfig("http.yaml", []byte(`
http:
  servers:
  - port: 8080
    request:
      validations:
      - match:
          uriPrefix: /orders
        validate:
          headers:
          - name: X-Key
            isPresent: true
          payload:
          - hasPaths: [".id"]
        capture:
          headers:
            X-Key: "{key}"
        invalidResponse:
          statusCode: 422
          payload: "no"
      - match:
          uriPrefix: /other
        validResponse:
          statusCode: 202
    response:
      payloads:
      - uriMatch: /one
  - port: 9090
    request:
      validations:
      - validate:
          headers:
          - name: X-A
            isPresent: true
  - port: 7070
    request: {}
  - port: 6060
`))
	if config == nil {
		t.Fatal("config not parsed")
	}
	within(t, "processHTTP", func() { processHTTP(config) })
	got := r.got()
	paths := []string{}
	for _, g := range got {
		paths = append(paths, g.Method+" "+g.Path)
	}
	want := []string{
		"POST /port=8080/request/validation/add",
		"POST /port=8080/server/response/payload/set/matches",
		"POST /port=9090/request/validation/add",
	}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("requests = %v, want %v: one call of the validations for each port that has them, before its payloads", paths, want)
	}
	if got[0].ContentType != "application/json" {
		t.Errorf("content type = %q, want JSON", got[0].ContentType)
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(got[0].Body), &list); err != nil || len(list) != 2 {
		t.Fatalf("body = %s, %v, want the list of the 2 validations of the port", got[0].Body, err)
	}
	first := list[0]
	if match, _ := first["match"].(map[string]any); match["uriPrefix"] != "/orders" {
		t.Errorf("match of the first validation = %v", first["match"])
	}
	validate, _ := first["validate"].(map[string]any)
	headers, _ := validate["headers"].([]any)
	if len(headers) != 1 || headers[0].(map[string]any)["name"] != "X-Key" || headers[0].(map[string]any)["isPresent"] != true {
		t.Errorf("header validations of the first validation = %v", validate["headers"])
	}
	capture, _ := first["capture"].(map[string]any)
	if ch, _ := capture["headers"].(map[string]any); ch["X-Key"] != "{key}" {
		t.Errorf("capture of the first validation = %v", first["capture"])
	}
	if inv, _ := first["invalidResponse"].(map[string]any); inv["statusCode"] != float64(422) || inv["payload"] != "no" {
		t.Errorf("invalid response of the first validation = %v", first["invalidResponse"])
	}
	if valid, _ := list[1]["validResponse"].(map[string]any); valid["statusCode"] != float64(202) {
		t.Errorf("valid response of the second validation = %v", list[1]["validResponse"])
	}
}

func TestProcessHTTPRequestValidationsWhenTheRemoteRefusesOrIsGone(t *testing.T) {
	r := newRemote(t)
	r.setStatus(http.StatusBadRequest)
	useRemote(t, r.URL)
	config := ParseConfig("http.yaml", []byte("http:\n  servers:\n  - port: 80\n    request:\n      validations:\n      - validate:\n          headers:\n          - name: X\n            isPresent: true\n    response:\n      payloads:\n      - uriMatch: /a\n"))
	within(t, "processHTTP", func() { processHTTP(config) })
	if got := r.got(); len(got) != 2 {
		t.Errorf("requests = %d, want the payloads to be tried when the validations were refused", len(got))
	}
	url := r.URL
	r.Close()
	useRemote(t, url)
	within(t, "processHTTP", func() { processHTTP(config) })
}

// The http section of a config is applied by ctl apply, with the validations before the payloads of each port.
func TestCtlApplySendsTheHTTPConfig(t *testing.T) {
	dir := isolate(t)
	remote := newRemote(t)
	global.CtlConfig.ContextFile = filepath.Join(dir, "ctx", "ctx.yaml")
	global.CtlConfig.RemoteURL = remote.URL
	config := writeFile(t, dir, "config.yaml", `
http:
  servers:
  - port: 8080
    request:
      validations:
      - validate:
          headers:
          - name: X-Key
            isPresent: true
    response:
      payloads:
      - uriMatch: /one
`)
	within(t, "Ctl apply", func() { Ctl([]string{"apply", "-f", config}) })
	want := []string{"POST /port=8080/request/validation/add", "POST /port=8080/server/response/payload/set/matches"}
	if paths := remote.paths(); !reflect.DeepEqual(paths, want) {
		t.Errorf("requests = %v, want %v", paths, want)
	}
}
