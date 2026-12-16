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

package mcpclient

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

const (
	newProtocol    = "2026-07-28"
	headerSession  = "Mcp-Session-Id"
	headerProtocol = "Mcp-Protocol-Version"
	headerMethod   = "Mcp-Method"
	headerName     = "Mcp-Name"
)

// wireMethods gives the JSON-RPC methods of the POSTs that the server received, in order. A request that isn't a POST
// shows as its HTTP verb.
func wireMethods(srv *testMCPServer) []string {
	methods := []string{}
	for _, w := range srv.wireOf("") {
		if w.Verb != http.MethodPost {
			methods = append(methods, w.Verb)
		} else {
			methods = append(methods, w.Method)
		}
	}
	return methods
}

func hasMethod(methods []string, method string) bool {
	for _, m := range methods {
		if m == method {
			return true
		}
	}
	return false
}

// A call of a stateless server has no session: the client discovers the server, and each request carries the protocol
// version and what the client declares, in the headers and in the _meta of the request.
func TestCallOfAStatelessServerHasNoSession(t *testing.T) {
	setup(t)
	srv := newTestMCPServer(t)
	tc := newToolCall("echo", srv.statelessURL())
	tc.Args.Text = "stateless"
	res, err := invokeTool(t, false, tc)
	if err != nil {
		t.Fatal(err)
	}
	_, cr := onlyCall(t, res)
	if got := contentText(t, cr); got != "echo:stateless" {
		t.Errorf("content = %q", got)
	}
	// The _meta of the result is what the server gave.
	if cr.Meta["test-meta"] != "echo" {
		t.Errorf("call result _meta = %v", cr.Meta)
	}

	methods := wireMethods(srv)
	if !hasMethod(methods, "server/discover") || !hasMethod(methods, "tools/call") {
		t.Fatalf("the server received %v, want a discover and a call", methods)
	}
	for _, m := range []string{"initialize", "notifications/initialized", "ping", http.MethodGet, http.MethodDelete} {
		if hasMethod(methods, m) {
			t.Errorf("the server received [%s], which a stateless client doesn't send: %v", m, methods)
		}
	}
	for _, w := range srv.wireOf("") {
		if got := w.Header.Get(headerSession); got != "" {
			t.Errorf("%s %s has the session ID %q", w.Verb, w.Method, got)
		}
		if got := w.Header.Get(headerProtocol); got != newProtocol {
			t.Errorf("%s %s has the protocol version %q, want %s", w.Verb, w.Method, got, newProtocol)
		}
		if got := w.Header.Get(headerMethod); got != w.Method {
			t.Errorf("%s has the method header %q", w.Method, got)
		}
	}
	call := srv.wireOf("tools/call")[0]
	if got := call.Header.Get(headerName); got != "echo" {
		t.Errorf("tools/call has the name header %q, want echo", got)
	}
	// The protocol version, the client and what it declares are in the _meta of each request.
	rpc := struct {
		Params *struct {
			Meta map[string]json.RawMessage `json:"_meta"`
		}
	}{}
	if err := json.Unmarshal([]byte(call.Body), &rpc); err != nil || rpc.Params == nil {
		t.Fatalf("tools/call body = %s, %v", call.Body, err)
	}
	if got := strings.Trim(string(rpc.Params.Meta["io.modelcontextprotocol/protocolVersion"]), `"`); got != newProtocol {
		t.Errorf("tools/call _meta = %v, want the protocol version %s", rpc.Params.Meta, newProtocol)
	}
	for _, key := range []string{"io.modelcontextprotocol/clientInfo", "io.modelcontextprotocol/clientCapabilities"} {
		if _, found := rpc.Params.Meta[key]; !found {
			t.Errorf("tools/call _meta has no [%s]: %v", key, rpc.Params.Meta)
		}
	}
}

// A server that has sessions is started with the discovery too, which it answers with the version that it supports, and
// the client goes on to initialize the session.
func TestCallOfAServerWithSessionsFallsBackToInitialize(t *testing.T) {
	setup(t)
	srv := newTestMCPServer(t)
	tc := newToolCall("echo", srv.streamURL())
	tc.Args.Text = "stateful"
	if _, err := invokeTool(t, false, tc); err != nil {
		t.Fatal(err)
	}
	methods := wireMethods(srv)
	if !hasMethod(methods, "initialize") || !hasMethod(methods, "tools/call") {
		t.Fatalf("the server received %v, want an initialize and a call", methods)
	}
	call := srv.wireOf("tools/call")[0]
	if call.Header.Get(headerSession) == "" || call.Header.Get(headerProtocol) == newProtocol {
		t.Errorf("the call of a session has the headers %v", call.Header)
	}
}

// The protocol version of a call tells how the client starts: a version that has sessions skips the discovery, which a
// server that has them (and one that has none, on the SSE transport) can't answer.
func TestProtocolVersionOfACall(t *testing.T) {
	setup(t)
	for _, tt := range []struct {
		name, version string
		sse           bool
		url           func(*testMCPServer) string
		discovers     bool
		initializes   bool
	}{
		{"default on streamable", "", false, (*testMCPServer).streamURL, true, true},
		{"default on stateless", "", false, (*testMCPServer).statelessURL, true, false},
		{"default on sse", "", true, (*testMCPServer).sseURL, false, true},
		{"legacy on streamable", legacyProtocolVersion, false, (*testMCPServer).streamURL, false, true},
		{"legacy on stateless", legacyProtocolVersion, false, (*testMCPServer).statelessURL, false, true},
		{"new on streamable", newProtocol, false, (*testMCPServer).streamURL, true, true},
		{"new on stateless", newProtocol, false, (*testMCPServer).statelessURL, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := newTestMCPServer(t)
			tc := newToolCall("echo", tt.url(srv))
			tc.ProtocolVersion = tt.version
			tc.Args.Text = "version"
			res, err := invokeTool(t, tt.sse, tc)
			if err != nil {
				t.Fatal(err)
			}
			if _, cr := onlyCall(t, res); contentText(t, cr) != "echo:version" {
				t.Errorf("content = %+v", cr.Content)
			}
			methods := wireMethods(srv)
			if got := hasMethod(methods, "server/discover"); got != tt.discovers {
				t.Errorf("discovered = %t, want %t: %v", got, tt.discovers, methods)
			}
			if got := hasMethod(methods, "initialize"); got != tt.initializes {
				t.Errorf("initialized = %t, want %t: %v", got, tt.initializes, methods)
			}
		})
	}
}

// The responses to all the rounds of a call that asks the client for input are stored, and the call has the last of them,
// which is the one that has the result.
func TestResponseOfTheLastRoundIsTheOneOfTheCall(t *testing.T) {
	setup(t)
	for _, tool := range []string{"elicit", "sample", "roots"} {
		t.Run(tool, func(t *testing.T) {
			srv := newTestMCPServer(t)
			tc := newToolCall(tool, srv.statelessURL())
			tc.Args.Text = "rounds"
			res, err := invokeTool(t, false, tc)
			if err != nil {
				t.Fatal(err)
			}
			calls := srv.wireOf("tools/call")
			if len(calls) != 2 {
				t.Fatalf("the server received %d calls, want the call and its repeat with the input", len(calls))
			}
			if !strings.Contains(calls[1].Body, "inputResponses") || strings.Contains(calls[0].Body, "inputResponses") {
				t.Errorf("only the repeat of the call is to have the input responses: %v", []string{calls[0].Body, calls[1].Body})
			}
			// The requests of both rounds are of the one call.
			ids := map[string]bool{}
			for _, call := range calls {
				ids[call.Header.Get("Goto-Mcp-Request-Id")] = true
			}
			if len(ids) != 1 {
				t.Errorf("the rounds have the request IDs %v, want one", ids)
			}
			_, cr := onlyCall(t, res)
			want := strconv.Itoa(lastWireNumber(srv, "tools/call"))
			if got := cr.ResponseHeaders.Get(wireSeqHeader); got != want {
				t.Errorf("the call has the response with the number %q, want that of the last round (%s)", got, want)
			}
			if got := res.LastResponseHeaders.Get(wireSeqHeader); got != want {
				t.Errorf("the last response of the result has the number %q, want %s", got, want)
			}
			if cr.ResponseStatus != http.StatusOK {
				t.Errorf("response status = %d", cr.ResponseStatus)
			}
		})
	}
}

// lastWireNumber gives the number, in the order that the server received its requests (1 is the first), of the last
// request that has the method.
func lastWireNumber(srv *testMCPServer, method string) int {
	last := 0
	for i, w := range srv.wireOf("") {
		if w.Method == method {
			last = i + 1
		}
	}
	return last
}

// The list API reads the server over the protocol version that it is given.
func TestListAPIProtocolVersion(t *testing.T) {
	setup(t)
	for _, tt := range []struct {
		name, version string
		url           func(*testMCPServer) string
		discovers     bool
	}{
		{"default", "", (*testMCPServer).statelessURL, true},
		{"new", newProtocol, (*testMCPServer).statelessURL, true},
		{"legacy", legacyProtocolVersion, (*testMCPServer).statelessURL, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := newTestMCPServer(t)
			extra := []string{}
			if tt.version != "" {
				extra = []string{"protocolVersion", tt.version}
			}
			rr := apiCall(t, "GET", listURL("all", tt.url(srv), extra...), "")
			expectStatus(t, rr, http.StatusOK)
			got := struct{ Tools []struct{ Name string } }{}
			decodeJSON(t, rr, &got)
			if len(got.Tools) != 7 {
				t.Errorf("tools = %+v", got.Tools)
			}
			if got := hasMethod(wireMethods(srv), "server/discover"); got != tt.discovers {
				t.Errorf("discovered = %t, want %t: %v", got, tt.discovers, wireMethods(srv))
			}
		})
	}
}

// The API of a tool call has the protocol version in its payload, and the _meta of the result in the results of the calls.
func TestCallToolAPIProtocolVersionAndMeta(t *testing.T) {
	setup(t)
	srv := newTestMCPServer(t)
	body := toolCallBody(t, map[string]any{
		"tool": "echo", "url": srv.statelessURL(), "noEvents": true, "protocolVersion": legacyProtocolVersion,
		"args": map[string]any{"text": "pinned"},
	})
	rr := apiCall(t, "POST", "/mcpapi/client/call/tool", body)
	expectStatus(t, rr, http.StatusOK)
	out := struct {
		CallResults map[string]struct {
			Meta map[string]any `json:"_meta"`
		}
	}{}
	decodeJSON(t, rr, &out)
	for _, cr := range out.CallResults {
		if cr.Meta["test-meta"] != "echo" {
			t.Errorf("_meta of the call = %v, want the one that the server gave", cr.Meta)
		}
	}
	if methods := wireMethods(srv); hasMethod(methods, "server/discover") || !hasMethod(methods, "initialize") {
		t.Errorf("the server received %v, want a call that started with initialize", methods)
	}
}
