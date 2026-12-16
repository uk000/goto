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

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"goto/pkg/global"
	"goto/pkg/memory"
	"goto/pkg/server/middleware"
	"goto/pkg/server/request/validation"
	"goto/pkg/util"
)

// The request validations are linked into the chain of the server, and apply to the requests that the routes of the
// response payload URIs answer as well, which don't go through the intercepted chain.
func TestRequestValidationsApplyToTrafficThroughTheServerRouters(t *testing.T) {
	global.Funcs.IsReadinessProbe = func(*http.Request) bool { return false }
	global.Funcs.IsLivenessProbe = func(*http.Request) bool { return false }
	global.Funcs.IsListenerPresent = func(int) bool { return false }
	global.Funcs.IsListenerOpen = func(int) bool { return false }
	global.Funcs.GetListenerID = func(int) string { return "" }
	global.Funcs.GetListenerLabel = func(*http.Request) string { return "" }
	global.Funcs.GetListenerLabelForPort = func(int) string { return "" }
	util.WillTunnel = func(*http.Request, *util.RequestStore) bool { return false }

	oldCore, oldRoot := coreRouter, RootRouter
	oldGRPCHead, oldHead := middleware.MiddlewareGRPCChainHead, middleware.MiddlewareChainHead
	oldUtilCore, oldUtilRoot, oldUtilPort, oldUtilMatch, oldPrefix := util.CoreRouter, util.RootRouter, util.PortRouter, util.MatchRouter, util.RoutePrefixRegexp
	t.Cleanup(func() {
		coreRouter, RootRouter = oldCore, oldRoot
		middleware.MiddlewareGRPCChainHead, middleware.MiddlewareChainHead = oldGRPCHead, oldHead
		util.CoreRouter, util.RootRouter, util.PortRouter, util.MatchRouter, util.RoutePrefixRegexp = oldUtilCore, oldUtilRoot, oldUtilPort, oldUtilMatch, oldPrefix
	})
	configureHTTPRouter()

	const port = 48555
	serve := func(method, uri, body string, headers ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, uri, strings.NewReader(body))
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		req = req.WithContext(context.WithValue(req.Context(), util.CurrentPortKey, port))
		rec := httptest.NewRecorder()
		_, req, rs := util.WithRequestStore(req, rec)
		loadRouter(req, rs)
		rs.CurrentRouter.ServeHTTP(rec, req)
		return rec
	}
	t.Cleanup(func() {
		serve("POST", "/request/validation/clear", "")
		serve("POST", "/response/payload/clear", "")
		memory.GetMemoryManager(port).Init()
	})
	if rr := serve("POST", "/request/validation/add", `{"match":{"uriPrefix":"/vx"},"capture":{"headers":{"X-Id":"{id}"}},`+
		`"validate":{"headers":[{"name":"X-Key","isPresent":true}]},"invalidResponse":{"statusCode":401,"payload":"nokey"}}`); rr.Code != http.StatusOK ||
		!strings.Contains(rr.Body.String(), "Added [1] validations") {
		t.Fatalf("add = %d %q, want the validation to be added by the API of the server", rr.Code, rr.Body.String())
	}
	contexts := func() int { return len(memory.GetMemoryManager(port).GetContexts()) }

	// traffic that no payload answers goes through the intercepted chain
	if rr := serve("GET", "/vx", "", "X-Id", "1"); rr.Code != 401 || rr.Body.String() != "nokey" {
		t.Errorf("without a key: %d %q, want the invalid response", rr.Code, rr.Body.String())
	}
	if rr := serve("GET", "/vx", "", "X-Id", "2", "X-Key", "k"); rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "nokey") {
		t.Errorf("with a key: %d %q, want the request to be served", rr.Code, rr.Body.String())
	}
	if got := contexts(); got != 2 {
		t.Errorf("contexts = %d, want one for each of the 2 requests", got)
	}

	// a payload for the URI is answered by a route that comes before the intercepted chain
	if rr := serve("POST", "/response/payload/set?uri=/vx", "payload-vx"); rr.Code != http.StatusOK {
		t.Fatalf("set payload = %d %q", rr.Code, rr.Body.String())
	}
	if rr := serve("GET", "/vx", "", "X-Id", "3"); rr.Code != 401 || rr.Body.String() != "nokey" {
		t.Errorf("with a payload, without a key: %d %q, want the invalid response and not the payload", rr.Code, rr.Body.String())
	}
	if rr := serve("GET", "/vx", "", "X-Id", "4", "X-Key", "k"); rr.Code != http.StatusOK || rr.Body.String() != "payload-vx" {
		t.Errorf("with a payload, with a key: %d %q, want the payload", rr.Code, rr.Body.String())
	}
	if got := contexts(); got != 4 {
		t.Errorf("contexts = %d, want one for each of the 4 requests, and none twice", got)
	}

	// the requests that were not valid (1 and 3) have what they sent and why they failed, and the others (2 and 4) do not
	for _, mem := range memory.GetMemoryManager(port).GetContexts() {
		id := mem.Items["id"]
		_, hasReason := mem.Items[validation.MemoryKeyInvalidReason]
		_, hasPayload := mem.Items[validation.MemoryKeyInvalidPayload]
		switch id {
		case "1", "3":
			if !hasPayload || !strings.Contains(mem.Items[validation.MemoryKeyInvalidReason], "header [X-Key] is not present") ||
				mem.Items[validation.MemoryKeyInvalidRequest] != "GET /vx" {
				t.Errorf("context of request %s = %v, want the payload and the reason of the failure", id, mem.Items)
			}
		case "2", "4":
			if hasReason || hasPayload {
				t.Errorf("context of request %s = %v, want no failure of a request that is valid", id, mem.Items)
			}
		default:
			t.Errorf("context %q has the id [%s], want 1 to 4", mem.Context, id)
		}
	}
}
