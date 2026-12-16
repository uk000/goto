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

package mcpserver

import (
	"context"
	"fmt"
	"goto/pkg/util"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// What a request of protocol 2026-07-28 says about itself, since there is no initialize to say it before: the version, the
// client and what it can do, in the _meta of every request, and the method and the name that the request is about in the
// headers of it.
const newProtocol = "2026-07-28"

const newProtocolMeta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"raw","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}}`

// newProtocolMetaOf is the _meta of a request of the new protocol, of a client that has the capabilities (JSON text).
func newProtocolMetaOf(capabilities string) string {
	return strings.Replace(newProtocolMeta, `"io.modelcontextprotocol/clientCapabilities":{}`, `"io.modelcontextprotocol/clientCapabilities":`+capabilities, 1)
}

// newProtocolBody is the body of a request of the new protocol. The params are the members of the params of the request
// (that have no _meta), as the JSON text of them.
func newProtocolBody(id int, method, params string) string {
	return newProtocolBodyOf(id, method, params, newProtocolMeta)
}

// newProtocolBodyOf is newProtocolBody for a request that has the _meta.
func newProtocolBodyOf(id int, method, params, meta string) string {
	if params != "" {
		params += ","
	}
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":{%s%s}}`, id, method, params, meta)
}

// newProtocolHeaders are the headers that a request of the new protocol has.
func newProtocolHeaders(method, name string) map[string]string {
	h := map[string]string{"Mcp-Protocol-Version": newProtocol, "Mcp-Method": method}
	if name != "" {
		h["Mcp-Name"] = name
	}
	return h
}

// callNew posts a request of the new protocol.
func (e *endpoint) callNew(path, method, name, params string) rawResponse {
	e.t.Helper()
	return e.post(path, newProtocolBody(1, method, params), newProtocolHeaders(method, name))
}

// callNewAs posts a request of the new protocol, of a client that has the capabilities (JSON text).
func (e *endpoint) callNewAs(capabilities, path, method, name, params string) rawResponse {
	e.t.Helper()
	return e.post(path, newProtocolBodyOf(1, method, params, newProtocolMetaOf(capabilities)), newProtocolHeaders(method, name))
}

// What the client can be asked for is what it declared that it can answer.
const allClientCapabilities = `{"elicitation":{},"sampling":{},"roots":{}}`

// errorCode gives the code of the error of a JSON-RPC response, or 0 if it has none.
func errorCode(t *testing.T, body string) int {
	t.Helper()
	if err, ok := rpcResult(t, body)["error"].(map[string]any); ok {
		code, _ := err["code"].(float64)
		return int(code)
	}
	return 0
}

// resultOf gives the result of a JSON-RPC response.
func resultOf(t *testing.T, resp rawResponse) map[string]any {
	t.Helper()
	if resp.code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", resp.code, resp.body)
	}
	res, ok := rpcResult(t, resp.body)["result"].(map[string]any)
	if !ok {
		t.Fatalf("response has no result: %q", resp.body)
	}
	return res
}

func TestStatelessServerServesTheNewProtocolWithoutASession(t *testing.T) {
	port := isolate(t)
	s := addServer(t, port, "spec-new", true)
	addTools(t, port, "spec-new", "["+echoToolJSON+"]")
	e := newEndpoint(t, port)

	discover := e.callNew(s.URI, "server/discover", "", "")
	res := resultOf(t, discover)
	if versions, _ := res["supportedVersions"].([]any); !containsAny(versions, newProtocol) {
		t.Errorf("discover result doesn't list protocol %s: %v", newProtocol, res)
	}

	list := e.callNew(s.URI, "tools/list", "", "")
	if res := resultOf(t, list); res["resultType"] != "complete" || !strings.Contains(fmt.Sprint(res["tools"]), "echo") {
		t.Errorf("tools/list result = %v", res)
	}

	call := e.callNew(s.URI, "tools/call", "echo", `"name":"echo","arguments":{"text":"new protocol"}`)
	if res := resultOf(t, call); res["resultType"] != "complete" || !strings.Contains(fmt.Sprint(res["content"]), "new protocol") {
		t.Errorf("tools/call result = %v", res)
	}
	for name, resp := range map[string]rawResponse{"discover": discover, "tools/list": list, "tools/call": call} {
		if id := resp.header.Get(HeaderMCPSessionID); id != "" {
			t.Errorf("%s: a stateless server gave the session [%s]", name, id)
		}
	}
}

func containsAny(values []any, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

// A stateless server doesn't read the ID of a session from a request, so it doesn't keep what it says about it.
func TestStatelessServerIgnoresTheSessionOfARequest(t *testing.T) {
	port := isolate(t)
	s := addServer(t, port, "spec-nosession", true)
	addTools(t, port, "spec-nosession", "["+echoToolJSON+"]")
	e := newEndpoint(t, port)
	for name, resp := range map[string]rawResponse{
		"new protocol": e.post(s.URI, newProtocolBody(1, "tools/call", `"name":"echo","arguments":{}`),
			map[string]string{"Mcp-Protocol-Version": newProtocol, "Mcp-Method": "tools/call", "Mcp-Name": "echo", HeaderMCPSessionID: "spec-bogus"}),
		"legacy protocol": e.callTool(s.URI, "echo", `{}`, map[string]string{HeaderMCPSessionID: "spec-bogus"}),
	} {
		if resp.code != http.StatusOK {
			t.Errorf("%s: status = %d, body = %q", name, resp.code, resp.body)
		}
		if id := resp.header.Get(HeaderMCPSessionID); id != "" {
			t.Errorf("%s: a stateless server gave the session [%s]", name, id)
		}
	}
	if s.getSessionContext("spec-bogus") != nil {
		t.Error("a stateless server keeps the session that a request says it has")
	}
	sessionStoreLock.RLock()
	defer sessionStoreLock.RUnlock()
	if _, found := MCPRequestStoreBySession["spec-bogus"]; found {
		t.Error("a stateless server keeps the store of the session that a request says it has")
	}
}

// A stateless server only has requests to answer: there is no stream to open nor session to end, and it says so.
func TestStatelessServerRefusesWhatIsNotAPOST(t *testing.T) {
	port := isolate(t)
	s := addServer(t, port, "spec-refuse", true)
	e := newEndpoint(t, port)
	for _, method := range []string{"GET", "DELETE"} {
		for name, headers := range map[string]map[string]string{
			"without a session": nil,
			"with a session":    {HeaderMCPSessionID: "spec-refuse-session"},
		} {
			resp := e.do(method, s.URI, "", headers)
			if resp.code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s: status = %d, want 405", method, name, resp.code)
			}
			if allow := resp.header.Get("Allow"); allow != "POST" {
				t.Errorf("%s %s: Allow = %q, want POST", method, name, allow)
			}
		}
	}
	if s.getSessionContext("spec-refuse-session") != nil {
		t.Error("a stateless server keeps a session")
	}
}

// A request that ends a session that it doesn't name is not left without an answer.
func TestStatefulServerAnswersADeleteThatHasNoSession(t *testing.T) {
	port := isolate(t)
	s := addServer(t, port, "spec-delete", false)
	e := newEndpoint(t, port)
	if resp := e.do("DELETE", s.URI, "", nil); resp.code != http.StatusBadRequest {
		t.Errorf("DELETE without a session: status = %d, want 400", resp.code)
	}
	if resp := e.do("DELETE", s.URI, "", map[string]string{HeaderMCPSessionID: "spec-unknown"}); resp.code != http.StatusNotFound {
		t.Errorf("DELETE of an unknown session: status = %d, want 404", resp.code)
	}
	if s.getSessionContext("spec-unknown") != nil {
		t.Error("the session of a DELETE is kept after it")
	}
	// And one that names a session ends it.
	headers := e.openSession(s.URI)
	if resp := e.do("DELETE", s.URI, "", headers); resp.code/100 != 2 {
		t.Errorf("DELETE of the session: status = %d, want 2xx", resp.code)
	}
	if s.getSessionContext(headers[HeaderMCPSessionID]) != nil {
		t.Error("the session is kept after it was deleted")
	}
}

func TestRequestsOfTheNewProtocolAreChecked(t *testing.T) {
	port := isolate(t)
	stateless := addServer(t, port, "spec-check-a", true)
	stateful := addServer(t, port, "spec-check-b", false)
	e := newEndpoint(t, port)

	// The headers have to say what the request does.
	resp := e.post(stateless.URI, newProtocolBody(1, "tools/list", ""), newProtocolHeaders("tools/call", ""))
	if resp.code != http.StatusBadRequest || errorCode(t, resp.body) != gomcp.CodeHeaderMismatch {
		t.Errorf("header that doesn't match the body: status = %d, body = %q", resp.code, resp.body)
	}
	// The version of the header has to be the version that the request says it has.
	resp = e.post(stateless.URI, newProtocolBody(1, "tools/list", ""), map[string]string{"Mcp-Protocol-Version": "2025-11-25", "Mcp-Method": "tools/list"})
	if resp.code != http.StatusBadRequest || errorCode(t, resp.body) != gomcp.CodeHeaderMismatch {
		t.Errorf("version of the header that is not the one of the request: status = %d, body = %q", resp.code, resp.body)
	}
	// A version that nothing speaks is refused.
	resp = e.post(stateless.URI, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, map[string]string{"Mcp-Protocol-Version": "1999-01-01"})
	if resp.code != http.StatusBadRequest {
		t.Errorf("unknown version: status = %d, want 400", resp.code)
	}
	// A stateful server serves the sessions of the protocol that has them, and says so to a client that has none: the
	// error tells the versions that it does serve, for the client to speak one of them.
	resp = e.callNew(stateful.URI, "tools/list", "", "")
	if resp.code != http.StatusBadRequest || errorCode(t, resp.body) != gomcp.CodeUnsupportedProtocolVersion {
		t.Fatalf("new protocol on a stateful server: status = %d, body = %q", resp.code, resp.body)
	}
	if supported := rpcResult(t, resp.body)["error"].(map[string]any)["data"].(map[string]any)["supported"].([]any); containsAny(supported, newProtocol) || !containsAny(supported, legacyProtocol) {
		t.Errorf("versions that the stateful server serves = %v", supported)
	}
	// It does tell the versions that it serves to a client that asks, for it to find which to speak.
	if res := resultOf(t, e.callNew(stateful.URI, "server/discover", "", "")); res["supportedVersions"] == nil {
		t.Errorf("discover result of a stateful server = %v", res)
	}
}

// A tool that needs something of the client asks for it in its result, since a call of the new protocol is not sent a
// request by the server: the client answers it in the call that it repeats.
func TestStatelessToolsAskTheClientForInputInTheirResult(t *testing.T) {
	port := isolate(t)
	s := addServer(t, port, "spec-input", true)
	addTools(t, port, "spec-input", "["+toolJSON("elicitor", `{"elicit":true}`, "")+","+toolJSON("sampler", `{"sample":true}`, "")+","+toolJSON("roots", `{"listRoots":true}`, "")+"]")
	mustAdmin(t, port, "POST", "/mcpapi/server/spec-input/payload/tools/elicitor", elicitPayload)
	e := newEndpoint(t, port)

	for _, tt := range []struct {
		tool, key, method, answer, want string
	}{
		{"elicitor", "elicit", "elicitation/create", `{"action":"accept","content":{"name":"bob"}}`, "Received elicit response from client"},
		{"sampler", "sample", "sampling/createMessage", `{"role":"assistant","model":"m","stopReason":"endTurn","content":{"type":"text","text":"sampled"}}`, "Sampling successful"},
		{"roots", "roots", "roots/list", `{"roots":[{"name":"r1","uri":"file:///r1"}]}`, "r1 [uri: file:///r1]"},
	} {
		t.Run(tt.tool, func(t *testing.T) {
			args := fmt.Sprintf(`"name":%q,"arguments":{}`, tt.tool)
			first := resultOf(t, e.callNewAs(allClientCapabilities, s.URI, "tools/call", tt.tool, args))
			if first["resultType"] != "input_required" {
				t.Fatalf("resultType = %v, want input_required, result = %v", first["resultType"], first)
			}
			requests, _ := first["inputRequests"].(map[string]any)
			request, _ := requests[tt.key].(map[string]any)
			if request["method"] != tt.method {
				t.Errorf("input requests = %v, want the %s under [%s]", requests, tt.method, tt.key)
			}
			// There is nothing else in the result of a call that is not complete.
			for _, member := range []string{"content", "structuredContent"} {
				if first[member] != nil {
					t.Errorf("result that asks for input has [%s]: %v", member, first[member])
				}
			}

			retry := resultOf(t, e.callNewAs(allClientCapabilities, s.URI, "tools/call", tt.tool, args+fmt.Sprintf(`,"inputResponses":{%q:%s}`, tt.key, tt.answer)))
			if retry["resultType"] != "complete" || !strings.Contains(fmt.Sprint(retry["content"]), tt.want) {
				t.Errorf("result of the repeated call = %v, want it to have %q", retry, tt.want)
			}
		})
	}
}

// A call is not to ask the client for what the client didn't declare that it can answer.
func TestStatelessToolsAskOnlyForWhatTheClientCanAnswer(t *testing.T) {
	port := isolate(t)
	s := addServer(t, port, "spec-caps", true)
	addTools(t, port, "spec-caps", "["+toolJSON("elicitor", `{"elicit":true}`, "")+","+toolJSON("sampler", `{"sample":true}`, "")+","+toolJSON("roots", `{"listRoots":true}`, "")+"]")
	e := newEndpoint(t, port)
	for tool, failure := range map[string]string{
		"elicitor": "client does not support elicitation",
		"sampler":  "client does not support sampling",
		"roots":    "client does not support roots",
	} {
		resp := e.callNew(s.URI, "tools/call", tool, fmt.Sprintf(`"name":%q,"arguments":{}`, tool))
		if got := rpcResult(t, resp.body); !strings.Contains(fmt.Sprint(got), failure) {
			t.Errorf("%s: response = %v, want it to fail with %q", tool, got, failure)
		}
	}
}

// What a call asks the client for, and the repeat of it, are the same call.
func TestCallThatAsksForInputIsTrackedAsOneCall(t *testing.T) {
	port := isolate(t)
	s := addServer(t, port, "spec-tracked", true)
	addTools(t, port, "spec-tracked", "["+toolJSON("roots", `{"listRoots":true}`, "")+"]")
	e := newEndpoint(t, port)
	args := `"name":"roots","arguments":{}`
	e.callNewAs(allClientCapabilities, s.URI, "tools/call", "roots", args)
	if got := getPortServerCount(port, s.Name, "roots", ToolCallSuccessByPortServer); got != 0 {
		t.Errorf("successes after the call that asked for input = %d, want 0", got)
	}
	e.callNewAs(allClientCapabilities, s.URI, "tools/call", "roots", args+`,"inputResponses":{"roots":{"roots":[]}}`)
	for name, tracker := range map[string]TrackerByPortServer[int]{
		"calls": ToolCallsByPortServer, "successes": ToolCallSuccessByPortServer, "failures": ToolCallFailureByPortServer,
	} {
		want := 1
		if name == "failures" {
			want = 0
		}
		if got := getPortServerCount(port, s.Name, "roots", tracker); got != want {
			t.Errorf("%s = %d, want %d", name, got, want)
		}
	}
}

// What a call reports while it is on gets to the client of a stateless server too, that has no session to report it over.
func TestProgressOfACallGetsToTheClient(t *testing.T) {
	for _, tt := range []struct {
		name      string
		stateless bool
		version   string
	}{
		{"stateless, new protocol", true, ""},
		{"stateless, legacy protocol", true, legacyProtocol},
		{"stateful, legacy protocol", false, legacyProtocol},
	} {
		t.Run(tt.name, func(t *testing.T) {
			port := isolate(t)
			s := addServer(t, port, "spec-progress", tt.stateless)
			addTools(t, port, "spec-progress", "["+echoToolJSON+"]")
			e := newEndpoint(t, port)
			var notified atomic.Int32
			client := gomcp.NewClient(&gomcp.Implementation{Name: "test-client", Version: "1.0"}, &gomcp.ClientOptions{
				ProgressNotificationHandler: func(context.Context, *gomcp.ProgressNotificationClientRequest) { notified.Add(1) },
			})
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cs, err := client.Connect(ctx, &gomcp.StreamableClientTransport{Endpoint: e.ts.URL + s.URI}, &gomcp.ClientSessionOptions{ProtocolVersion: tt.version})
			if err != nil {
				t.Fatalf("connect: %v", err)
			}
			defer cs.Close()
			params := &gomcp.CallToolParams{Name: "echo", Arguments: map[string]any{"text": "progress"}}
			params.SetProgressToken("spec-progress-token")
			if _, err := cs.CallTool(ctx, params); err != nil {
				t.Fatalf("call: %v", err)
			}
			// What is sent over the stream of a session may get to the client after the result does.
			deadline := time.Now().Add(5 * time.Second)
			for notified.Load() == 0 && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			if notified.Load() == 0 {
				t.Error("the client got no progress of the call")
			}
		})
	}
}

// Every response of an MCP server has the headers of the request that it is the response to, with the prefix "Request-", of
// whatever the request is, and of whatever the answer is: a result, an error of the protocol, or one of the transport.
func TestEveryMCPResponseEchoesTheHeadersOfTheRequest(t *testing.T) {
	port := isolate(t)
	stateless := addServer(t, port, "spec-echo-a", true)
	stateful := addServer(t, port, "spec-echo-b", false)
	addTools(t, port, "spec-echo-a", "["+echoToolJSON+"]")
	addTools(t, port, "spec-echo-b", "["+echoToolJSON+"]")

	// The endpoint echoes the headers the way the connection of goto does before it hands the request over, and tells the
	// headers of the request that it got.
	var mu sync.Mutex
	var seen http.Header
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(context.WithValue(r.Context(), util.CurrentPortKey, port))
		_, r, _ = util.WithRequestStore(r, w)
		util.SendGotoHeaders(w, r)
		mu.Lock()
		seen = r.Header.Clone()
		mu.Unlock()
		MCPHandler().ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	e := &endpoint{t: t, port: port, ts: ts, hc: &http.Client{Timeout: 20 * time.Second}}

	extra := func(h map[string]string) map[string]string {
		if h == nil {
			h = map[string]string{}
		}
		h["X-Echo-Probe"] = "probe-value"
		h["Authorization"] = "Bearer probe"
		return h
	}
	type request struct {
		name, method, path, body string
		headers                  map[string]string
	}
	var requests []request
	for _, s := range []*MCPServer{stateless, stateful} {
		requests = append(requests,
			request{s.Name + " discover", "POST", s.URI, newProtocolBody(1, "server/discover", ""), extra(newProtocolHeaders("server/discover", ""))},
			request{s.Name + " tools/list", "POST", s.URI, newProtocolBody(1, "tools/list", ""), extra(newProtocolHeaders("tools/list", ""))},
			request{s.Name + " tools/call", "POST", s.URI, newProtocolBody(1, "tools/call", `"name":"echo","arguments":{}`), extra(newProtocolHeaders("tools/call", "echo"))},
			request{s.Name + " header mismatch", "POST", s.URI, newProtocolBody(1, "tools/list", ""), extra(newProtocolHeaders("tools/call", ""))},
			request{s.Name + " initialize", "POST", s.URI, initializeBody, extra(nil)},
			request{s.Name + " legacy tools/list", "POST", s.URI, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, extra(map[string]string{"Mcp-Protocol-Version": legacyProtocol})},
			request{s.Name + " notification", "POST", s.URI, initializedBody, extra(map[string]string{HeaderMCPSessionID: "spec-echo-session"})},
			request{s.Name + " GET", "GET", s.URI, "", extra(map[string]string{"Accept": "text/event-stream"})},
			request{s.Name + " DELETE", "DELETE", s.URI, "", extra(nil)},
			request{s.Name + " not JSON", "POST", s.URI, "x", extra(map[string]string{"Content-Type": "text/plain"})},
			request{s.Name + " unknown version", "POST", s.URI, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, extra(map[string]string{"Mcp-Protocol-Version": "1999-01-01"})},
		)
	}
	for _, r := range requests {
		t.Run(r.name, func(t *testing.T) {
			resp := e.do(r.method, r.path, r.body, r.headers)
			mu.Lock()
			sent := seen.Clone()
			mu.Unlock()
			var missing []string
			for h, values := range sent {
				if h == headerRequestKey {
					t.Errorf("the key of the request that the server makes is in the headers that the handler got")
					continue
				}
				if got := resp.header.Values("Request-" + h); strings.Join(got, ",") != strings.Join(values, ",") {
					missing = append(missing, fmt.Sprintf("%s=%v (echoed: %v)", h, values, got))
				}
			}
			sort.Strings(missing)
			if len(missing) > 0 {
				t.Errorf("status %d: headers of the request that the response doesn't echo: %v", resp.code, missing)
			}
			if got := resp.header.Get("Request-" + headerRequestKey); got != "" {
				t.Errorf("the key of the request is echoed: %q", got)
			}
		})
	}
}

// A client of protocol 2026-07-28 is told of what changes on the server over the stream of its subscriptions/listen request,
// which is open as long as the client wants it, so it can't be held until the call is over as the responses of the calls are.
func TestStatelessServerNotifiesTheClientOverItsSubscriptionStream(t *testing.T) {
	port := isolate(t)
	s := addServer(t, port, "spec-listen", true)
	e := newEndpoint(t, port)
	var changed atomic.Int32
	client := gomcp.NewClient(&gomcp.Implementation{Name: "test-client", Version: "1.0"}, &gomcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *gomcp.ToolListChangedRequest) { changed.Add(1) },
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cs, err := client.Connect(ctx, &gomcp.StreamableClientTransport{Endpoint: e.ts.URL + s.URI}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer cs.Close()
	if ir := cs.InitializeResult(); ir == nil || ir.ProtocolVersion != newProtocol {
		t.Fatalf("the client speaks %+v, want protocol %s", ir, newProtocol)
	}
	// The stream is open when the call that opens it is answered, which the client doesn't wait for.
	deadline := time.Now().Add(10 * time.Second)
	for i := 0; changed.Load() == 0 && time.Now().Before(deadline); i++ {
		addTools(t, port, "spec-listen", fmt.Sprintf(`[{"tool":{"name":"added-%d","description":"d","inputSchema":{"type":"object"}},"behavior":{"echo":true}}]`, i))
		time.Sleep(200 * time.Millisecond)
	}
	if changed.Load() == 0 {
		t.Error("the client wasn't told that the tools changed")
	}
}

// metaOf gives the _meta of the result of a JSON-RPC response.
func metaOf(t *testing.T, resp rawResponse) map[string]any {
	t.Helper()
	meta, _ := resultOf(t, resp)["_meta"].(map[string]any)
	return meta
}

// requestMetaOf gives the keys of the _meta that echo the request.
func requestMetaOf(meta map[string]any) map[string]any {
	echo := map[string]any{}
	for k, v := range meta {
		if strings.HasPrefix(k, "Request-") {
			echo[k] = v
		}
	}
	return echo
}

// A header has one value, or the values if it has several.
func metaValues(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case []any:
		values := make([]string, 0, len(v))
		for _, item := range v {
			values = append(values, fmt.Sprint(item))
		}
		return strings.Join(values, ",")
	}
	return fmt.Sprint(v)
}

// The result of every request has the echo of the request in its _meta, the same as the headers of the response have it:
// each of the headers, and the details of the request, under the prefix "Request-".
func TestResultsCarryTheEchoOfTheRequestInTheirMeta(t *testing.T) {
	port := isolate(t)
	stateless := addServer(t, port, "spec-meta-a", true)
	stateful := addServer(t, port, "spec-meta-b", false)
	for _, name := range []string{"spec-meta-a", "spec-meta-b"} {
		addTools(t, port, name, "["+echoToolJSON+"]")
		mustAdmin(t, port, "POST", "/mcpapi/server/"+name+"/prompts/add", `[{"prompt":{"name":"greet","description":"say hi"}}]`)
		mustAdmin(t, port, "POST", "/mcpapi/server/"+name+"/resources/add", `[{"resource":{"name":"doc","uri":"file:///doc.txt","text":"x"}}]`)
		mustAdmin(t, port, "POST", "/mcpapi/server/"+name+"/templates/add", `[{"template":{"name":"tpl","uriTemplate":"file:///{name}.txt","text":"t"}}]`)
	}
	e := newEchoingEndpoint(t, port)
	probe := map[string]string{"X-Echo-Probe": "probe-value", "Accept-Language": "en"}
	with := func(h map[string]string) map[string]string {
		for k, v := range probe {
			h[k] = v
		}
		return h
	}
	check := func(t *testing.T, resp rawResponse) {
		t.Helper()
		echo := requestMetaOf(metaOf(t, resp))
		for _, want := range []string{"Request-X-Echo-Probe", "Request-Accept-Language", "Request-Content-Type", "Request-Accept", "Request-Method", "Request-Uri", "Request-Host"} {
			if _, found := echo[want]; !found {
				t.Errorf("_meta has no [%s], it has %v", want, echo)
			}
		}
		if got := metaValues(echo["Request-X-Echo-Probe"]); got != "probe-value" {
			t.Errorf("_meta Request-X-Echo-Probe = %q", got)
		}
		// What the response has as headers is what the result has as _meta.
		for k, v := range echo {
			if got := strings.Join(resp.header.Values(k), ","); got != metaValues(v) {
				t.Errorf("%s: _meta = %q, header = %q", k, metaValues(v), got)
			}
		}
		if _, found := echo[headerRequestKey]; found || strings.Contains(fmt.Sprint(echo), strings.ToLower(headerRequestKey)) {
			t.Errorf("_meta has the key of the request: %v", echo)
		}
	}
	for _, tt := range []struct {
		method, name, params string
	}{
		{"server/discover", "", ""},
		{"tools/list", "", ""},
		{"tools/call", "echo", `"name":"echo","arguments":{"text":"meta"}`},
		{"prompts/list", "", ""},
		{"prompts/get", "greet", `"name":"greet","arguments":{}`},
		{"resources/list", "", ""},
		{"resources/templates/list", "", ""},
		{"resources/read", "file:///doc.txt", `"uri":"file:///doc.txt"`},
	} {
		t.Run("new protocol "+tt.method, func(t *testing.T) {
			resp := e.post(stateless.URI, newProtocolBody(1, tt.method, tt.params), with(newProtocolHeaders(tt.method, tt.name)))
			check(t, resp)
		})
	}
	// A call that asks the client for input is a result too.
	t.Run("new protocol input required", func(t *testing.T) {
		addTools(t, port, "spec-meta-a", "["+toolJSON("roots", `{"listRoots":true}`, "")+"]")
		resp := e.post(stateless.URI, newProtocolBodyOf(1, "tools/call", `"name":"roots","arguments":{}`, newProtocolMetaOf(allClientCapabilities)), with(newProtocolHeaders("tools/call", "roots")))
		if res := resultOf(t, resp); res["resultType"] != "input_required" {
			t.Fatalf("result = %v", res)
		}
		check(t, resp)
	})
	// A call that fails is a JSON-RPC error, which has no _meta, but the response still has the echo as its headers.
	t.Run("new protocol tool failure", func(t *testing.T) {
		addTools(t, port, "spec-meta-a", "["+toolJSON("roots", `{"listRoots":true}`, "")+"]")
		resp := e.post(stateless.URI, newProtocolBody(1, "tools/call", `"name":"roots","arguments":{}`), with(newProtocolHeaders("tools/call", "roots")))
		rpc := rpcResult(t, resp.body)
		if _, failed := rpc["error"]; !failed || strings.Contains(resp.body, `"_meta":{"Request-`) {
			t.Fatalf("response = %q", resp.body)
		}
		if got := resp.header.Get("Request-X-Echo-Probe"); got != "probe-value" {
			t.Errorf("header Request-X-Echo-Probe = %q", got)
		}
	})

	headers := with(e.openSession(stateful.URI))
	for _, tt := range []struct {
		name, body string
	}{
		{"tools/list", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`},
		{"tools/call", toolsCallBody(2, "echo", `{"text":"meta"}`)},
		{"prompts/list", `{"jsonrpc":"2.0","id":2,"method":"prompts/list"}`},
		{"resources/read", `{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"file:///doc.txt"}}`},
		{"ping", `{"jsonrpc":"2.0","id":2,"method":"ping"}`},
	} {
		t.Run("legacy protocol "+tt.name, func(t *testing.T) {
			resp := e.post(stateful.URI, tt.body, headers)
			if tt.name == "ping" {
				// The result of a ping has no _meta, and is not made to have one.
				if res := resultOf(t, resp); len(res) != 0 {
					t.Errorf("result of a ping = %v", res)
				}
				return
			}
			check(t, resp)
		})
	}
	t.Run("legacy protocol initialize", func(t *testing.T) {
		resp := e.post(stateful.URI, initializeBody, probe)
		check(t, resp)
	})
}

// What the client gets of a call, over a real connection, has the echo in its _meta.
func TestClientGetsTheEchoOfItsRequestsInTheMetaOfTheResults(t *testing.T) {
	for _, tt := range []struct {
		name      string
		stateless bool
		version   string
	}{
		{"stateless, new protocol", true, ""},
		{"stateless, legacy protocol", true, legacyProtocol},
		{"stateful, legacy protocol", false, legacyProtocol},
	} {
		t.Run(tt.name, func(t *testing.T) {
			port := isolate(t)
			s := addServer(t, port, "spec-client-meta", tt.stateless)
			addTools(t, port, "spec-client-meta", "["+echoToolJSON+"]")
			e := newEchoingEndpoint(t, port)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			client := gomcp.NewClient(&gomcp.Implementation{Name: "test-client", Version: "1.0"}, nil)
			cs, err := client.Connect(ctx, &gomcp.StreamableClientTransport{
				Endpoint:   e.ts.URL + s.URI,
				HTTPClient: &http.Client{Transport: headerTransport{"X-Echo-Probe": "client-probe"}},
			}, &gomcp.ClientSessionOptions{ProtocolVersion: tt.version})
			if err != nil {
				t.Fatalf("connect: %v", err)
			}
			defer cs.Close()
			call, err := cs.CallTool(ctx, &gomcp.CallToolParams{Name: "echo", Arguments: map[string]any{"text": "x"}})
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			list, err := cs.ListTools(ctx, nil)
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			for name, meta := range map[string]map[string]any{"tools/call": call.Meta, "tools/list": list.Meta} {
				if got := metaValues(meta["Request-X-Echo-Probe"]); got != "client-probe" {
					t.Errorf("%s: _meta Request-X-Echo-Probe = %q, _meta = %v", name, got, meta)
				}
				if _, found := meta["Request-Mcp-Method"]; tt.version == "" && !found {
					t.Errorf("%s: _meta has no Request-Mcp-Method of the new protocol, _meta = %v", name, meta)
				}
			}
		})
	}
}

// headerTransport adds headers to every request that it sends.
type headerTransport map[string]string

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range h {
		r.Header.Set(k, v)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// newEchoingEndpoint is newEndpoint with the echo of the headers of the request that the connection handling of goto does
// before it hands a request over (see util.SendGotoHeaders).
func newEchoingEndpoint(t *testing.T, port int) *endpoint {
	t.Helper()
	return newEndpointWith(t, port, func(r *http.Request, rs *util.RequestStore) { util.SendGotoHeaders(rs.ResponseWriter, r) })
}
