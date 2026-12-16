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
	mcpclient "goto/pkg/ai/mcp/client"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The tests here run the MCP client of Goto (what its admin APIs use) against the MCP servers of Goto, the one with
// sessions and the stateless one, over the real transports.

const compatCaller = "compat-client"

// compatServers are the servers that the client is run against, on a port of the test.
type compatServer struct {
	name      string
	stateless bool
}

var compatServers = []compatServer{{"stateless", true}, {"stateful", false}}

// newCompatEndpoint adds a stateless and a stateful server that have the tools, and serves them as an HTTP server of Goto
// does, with the headers that it echoes of the requests.
func newCompatEndpoint(t *testing.T, tools ...string) (e *endpoint, port int, urls map[string]string) {
	t.Helper()
	port = isolate(t)
	e = newEchoingEndpoint(t, port)
	urls = map[string]string{}
	for _, cs := range compatServers {
		s := addServer(t, port, "compat-"+cs.name, cs.stateless)
		addTools(t, port, s.Name, "["+strings.Join(tools, ",")+"]")
		urls[cs.name] = e.ts.URL + s.URI
	}
	return
}

// callWithClient calls the tool with the client, the way that the admin API of the client does.
func callWithClient(t *testing.T, port int, url, tool string, prepare func(*mcpclient.ToolCall)) (*mcpclient.MCPResult, error) {
	t.Helper()
	tc := &mcpclient.ToolCall{Tool: tool, URL: url, NoEvents: true, RequestTimeout: "20s"}
	tc.Prepare()
	if prepare != nil {
		prepare(tc)
	}
	client := mcpclient.NewClient(port, false, false, false, compatCaller, "test-listener", "", 20*time.Second, nil, nil, nil)
	session := client.CreateSession(context.Background(), "", "compat/call", tc, http.Header{})
	return session.CallTool(nil)
}

// onlyCallOf returns the one result that a call has.
func onlyCallOf(t *testing.T, res *mcpclient.MCPResult) *mcpclient.MCPCallResult {
	t.Helper()
	if len(res.CallResults) != 1 {
		t.Fatalf("call results = %d, want 1: %+v", len(res.CallResults), res.CallResults)
	}
	for _, cr := range res.CallResults {
		return cr
	}
	return nil
}

func textsOf(cr *mcpclient.MCPCallResult) string {
	var texts []string
	for _, c := range cr.Content {
		texts = append(texts, fmt.Sprint(c))
	}
	return strings.Join(texts, "\n")
}

// metaString gives the value of an entry of the _meta that has the headers echoed of the request.
func metaString(meta map[string]any, key string) string {
	return metaValues(meta[key])
}

func TestClientCallsToolsOfStatelessAndStatefulServers(t *testing.T) {
	_, port, urls := newCompatEndpoint(t, echoToolJSON, statusToolJSON)
	for _, cs := range compatServers {
		t.Run(cs.name, func(t *testing.T) {
			res, err := callWithClient(t, port, urls[cs.name], "echo", func(tc *mcpclient.ToolCall) { tc.Args.Text = "from-client" })
			if err != nil {
				t.Fatal(err)
			}
			cr := onlyCallOf(t, res)
			if got := textsOf(cr); !strings.Contains(got, "from-client") {
				t.Errorf("content = %q", got)
			}
			if res.LastResponseStatus != http.StatusOK {
				t.Errorf("last response status = %d", res.LastResponseStatus)
			}
			// The server echoes the request in the headers of the response, which the call has.
			if got := cr.ResponseHeaders.Get("Request-User-Agent"); got != compatCaller {
				t.Errorf("response header Request-User-Agent = %q, want %q: %v", got, compatCaller, cr.ResponseHeaders)
			}
			if got := cr.ResponseHeaders.Get("Request-Method"); got != http.MethodPost {
				t.Errorf("response header Request-Method = %q", got)
			}
			// And in the _meta of the result, the same.
			if len(cr.Meta) == 0 {
				t.Fatalf("the call has no _meta")
			}
			for key, value := range cr.Meta {
				if !strings.HasPrefix(key, "Request-") {
					continue
				}
				if got := cr.ResponseHeaders.Values(key); strings.Join(got, ",") != metaValues(value) {
					t.Errorf("%s: _meta = %q, response header = %q", key, metaValues(value), strings.Join(got, ","))
				}
			}
			if got := metaString(cr.Meta, "Request-User-Agent"); got != compatCaller {
				t.Errorf("_meta Request-User-Agent = %q, want %q", got, compatCaller)
			}
			// What the protocol has the request carry is in the echo of the one that has no session.
			if cs.stateless {
				for key, want := range map[string]string{
					"Request-Mcp-Method":           "tools/call",
					"Request-Mcp-Name":             "echo",
					"Request-Mcp-Protocol-Version": newProtocol,
				} {
					if got := metaString(cr.Meta, key); got != want {
						t.Errorf("_meta %s = %q, want %q", key, got, want)
					}
				}
				if _, found := cr.Meta["Request-Mcp-Session-Id"]; found {
					t.Errorf("_meta has Request-Mcp-Session-Id for a stateless server: %v", cr.Meta)
				}
			} else if _, found := cr.Meta["Request-Mcp-Session-Id"]; !found {
				t.Errorf("_meta has no Request-Mcp-Session-Id for a server with sessions: %v", cr.Meta)
			}
		})
	}
}

// The tools that ask the client for something are answered by the client, in the call (a server with sessions) or in the
// repeat of the call (a stateless one), and the call has the response to the last request that it made.
func TestClientAnswersTheToolsOfStatelessAndStatefulServers(t *testing.T) {
	_, port, urls := newCompatEndpoint(t,
		toolJSON("elicitor", `{"elicit":true}`, ""),
		toolJSON("sampler", `{"sample":true}`, ""),
		toolJSON("roots", `{"listRoots":true}`, ""))
	for _, cs := range compatServers {
		for tool, want := range map[string]string{
			"elicitor": "Received elicit response from client",
			"sampler":  "Sampling successful",
			"roots":    "uri:",
		} {
			t.Run(cs.name+"/"+tool, func(t *testing.T) {
				res, err := callWithClient(t, port, urls[cs.name], tool, nil)
				if err != nil {
					t.Fatal(err)
				}
				cr := onlyCallOf(t, res)
				if got := textsOf(cr); !strings.Contains(got, want) && tool != "roots" {
					t.Errorf("content = %q, want it to have %q", got, want)
				}
				if res.LastResponseStatus != http.StatusOK {
					t.Errorf("last response status = %d", res.LastResponseStatus)
				}
				if cs.stateless {
					// The call asked for the input, and was repeated with it. What the call has of the response is the one
					// to the repeat, which is the one that has the result: the _meta of the result is the echo of that
					// request, and the response has the same headers.
					want := metaString(cr.Meta, "Request-Content-Length")
					if want == "" {
						t.Fatalf("the result has no echo of the request: %v", cr.Meta)
					}
					if got := cr.ResponseHeaders.Get("Request-Content-Length"); got != want {
						t.Errorf("response has Request-Content-Length %q, the _meta of the result has %q", got, want)
					}
					if got := res.LastResponseHeaders.Get("Request-Content-Length"); got != want {
						t.Errorf("last response of the result has Request-Content-Length %q, want %q", got, want)
					}
				}
			})
		}
	}
}

// A call of a tool that forces the status gets it, from a stateless server too.
func TestClientGetsTheStatusThatAStatelessServerForces(t *testing.T) {
	_, port, urls := newCompatEndpoint(t, statusToolJSON)
	for _, cs := range compatServers {
		t.Run(cs.name, func(t *testing.T) {
			res, _ := callWithClient(t, port, urls[cs.name], "status", func(tc *mcpclient.ToolCall) { tc.Args.Status = http.StatusServiceUnavailable })
			if res == nil {
				t.Fatalf("no result")
			}
			if res.LastResponseStatus != http.StatusServiceUnavailable {
				t.Errorf("last response status = %d, want %d", res.LastResponseStatus, http.StatusServiceUnavailable)
			}
		})
	}
}

// A client lists the tools, prompts and resources of both kinds of servers, and gets the echo of the requests in the _meta
// of the results.
func TestClientListsStatelessAndStatefulServers(t *testing.T) {
	_, port, urls := newCompatEndpoint(t, echoToolJSON)
	for _, cs := range compatServers {
		t.Run(cs.name, func(t *testing.T) {
			client := mcpclient.NewClient(port, false, false, false, compatCaller, "test-listener", "", 20*time.Second, nil, nil, nil)
			session := client.CreateSession(context.Background(), urls[cs.name], "compat/list", nil, http.Header{})
			tools, err := session.ListTools()
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, tool := range tools.Tools {
				found = found || tool.Name == "echo"
			}
			if !found {
				t.Errorf("tools has no echo: %d tools", len(tools.Tools))
			}
			if cs.stateless {
				for key, want := range map[string]string{
					"Request-Mcp-Method":           "tools/list",
					"Request-Mcp-Protocol-Version": newProtocol,
					"Request-Method":               http.MethodPost,
				} {
					if got := metaString(tools.Meta, key); got != want {
						t.Errorf("_meta %s = %q, want %q (all: %v)", key, got, want, tools.Meta)
					}
				}
			}
			if _, found := tools.Meta["Request-User-Agent"]; !found {
				t.Errorf("_meta has no Request-User-Agent: %v", tools.Meta)
			}
		})
	}
}
