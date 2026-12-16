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
	"encoding/json"
	"errors"
	"fmt"
	aicommon "goto/pkg/ai/common"
	"goto/pkg/constants"
	"goto/pkg/util"
	"goto/pkg/util/timeline"
	"log"
	"net/http"
	"strings"
	"sync/atomic"

	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type ToolContext struct {
	*MCPTool
	sessionID string
	listener  string
	rs        *util.RequestStore
	ms        *util.MCPRequestStore
	sse       bool
	// ctx is the context of the HTTP request that the call came with.
	ctx context.Context
	// notifyCtx is the context that the progress notifications of the call are sent in. A stateless server has no session to
	// send them over, so it sends them in the context that the SDK gave to the handler of the call, the only one that ties
	// them to the request of the call, and the response to it is what carries them. A server that has sessions sends them
	// in the context of the HTTP request, as it always did: the response to a request is not sent before the call ends (see
	// Serve), and the client is to be notified while the call is on.
	notifyCtx      context.Context
	requestHeaders http.Header
	req            *gomcp.CallToolRequest
	args           *aicommon.ToolCallArgs
	timeline       *timeline.Timeline
	progress       atomic.Int32
	log            []string
}

// NewToolContext creates the context of a tool call, with its timeline that notifies the client of the events. It is for
// a call that has no request of its own to answer, so it notifies the client in the context of the HTTP request.
func NewToolContext(ms *util.MCPRequestStore, t *MCPTool, req *gomcp.CallToolRequest, args *aicommon.ToolCallArgs, isSSE bool) *ToolContext {
	return NewToolContextFor(ms.Ctx, ms, t, req, args, isSSE)
}

// NewToolContextFor creates the context of a tool call that the SDK handles in the given context, with its timeline that
// notifies the client of the events.
func NewToolContextFor(rpcCtx context.Context, ms *util.MCPRequestStore, t *MCPTool, req *gomcp.CallToolRequest, args *aicommon.ToolCallArgs, isSSE bool) *ToolContext {
	notifyCtx := ms.Ctx
	if rpcCtx != nil && t.Server != nil && t.Server.Stateless {
		notifyCtx = rpcCtx
	}
	requestHeaders := getRequestHeaders(ms.Ctx, req, ms.RS)
	if args == nil {
		args = aicommon.NewCallArgs()
	}
	if args.RemoteArgs == nil {
		args.RemoteArgs = aicommon.NewCallArgs()
	}
	sessionID := ""
	if req.Session != nil {
		sessionID = req.Session.ID()
	}
	tctx := &ToolContext{
		MCPTool:        t,
		sessionID:      sessionID,
		listener:       ms.RS.ListenerLabel,
		rs:             ms.RS,
		ms:             ms,
		sse:            isSSE,
		ctx:            ms.Ctx,
		notifyCtx:      notifyCtx,
		requestHeaders: requestHeaders,
		req:            req,
		args:           args,
		progress:       atomic.Int32{},
	}
	tctx.timeline = timeline.NewTimeline(t.Server.Port, t.Label, map[string]any{
		constants.HeaderGotoMCPServer: t.Server.ID,
		constants.HeaderGotoMCPTool:   t.Name,
	}, args, requestHeaders, nil, tctx.notifyClientWithError, tctx.notifyClient)
	tctx.timeline.ResultOnly = args.ResultOnly
	tctx.timeline.NoEvents = args.NoEvents
	tctx.timeline.AddEvent(t.Label, fmt.Sprintf("%s: Received Tool Call [%s]", t.Server.Name, t.Label))
	return tctx
}

// notifyClientWithError is notifyClient in the form that the timeline calls, and it never fails.
func (tctx *ToolContext) notifyClientWithError(msg string, data any, json bool) error {
	tctx.notifyClient(msg, data, json)
	return nil
}

// notifyClient sends the message (or the data as JSON) to the client as a progress notification.
func (tctx *ToolContext) notifyClient(msg string, data any, json bool) {
	if json {
		// if msg != "" {
		// 	notifyClient(tctx.ctx, msg, tctx.req.Session, nil)
		// }
		msg = util.ToJSONText(data)
		notifyClient(tctx.notifyCtx, tctx.req.Params, msg, tctx.req.Session, gomcp.Meta{"json": true})
	} else {
		if msg != "" && data != nil {
			msg = fmt.Sprintf("%s: %s", msg, util.ToJSONText(data))
		}
		notifyClient(tctx.notifyCtx, tctx.req.Params, msg, tctx.req.Session, nil)
	}
}

// inputResponse gives the answer of the client to the input request of the given key, if the call is the retry that the
// client made after it was asked for that input (multi round-trip requests), and nil if it is not.
func (tctx *ToolContext) inputResponse(key string) gomcp.InputResponse {
	if tctx.req == nil || tctx.req.Params == nil {
		return nil
	}
	return tctx.req.Params.InputResponses[key]
}

// needsInput is the result of a call that can't be completed before the client has answered the input request. It is for a
// session that speaks protocol 2026-07-28 or later, where a call can't send a request to the client: the client answers it,
// and repeats the call with the answer (multi round-trip requests). A call of a session that speaks an older protocol sends
// the request to the client as it makes it.
func (tctx *ToolContext) needsInput(key string, request gomcp.InputRequest) *gomcp.CallToolResult {
	return &gomcp.CallToolResult{InputRequests: gomcp.InputRequestMap{key: request}}
}

// isInputRequired tells whether the result of a call asks the client for input, instead of completing the call.
func isInputRequired(result *gomcp.CallToolResult) bool {
	return result != nil && (len(result.InputRequests) > 0 || result.RequestState != "")
}

// protocolVersionMRTR is the first protocol version where the server can't send requests to the client, but asks for what it
// needs from the client in the result that it gives to a request of it (multi round-trip requests), and where there is
// no ping.
const protocolVersionMRTR = "2026-07-28"

// requireClientFeature fails unless the client of the session declared the feature (elicitation, sampling or roots) among
// its capabilities, as the SDK does before it sends a request to a client that speaks an older protocol. A client that
// speaks protocol 2026-07-28 declares them in every request, and the result of a call may only ask for what it declared.
func requireClientFeature(session *gomcp.ServerSession, feature string) error {
	var caps *gomcp.ClientCapabilities
	if params := session.InitializeParams(); params != nil {
		caps = params.Capabilities
	}
	supported := false
	if caps != nil {
		switch feature {
		case "elicitation":
			supported = caps.Elicitation != nil
		case "sampling":
			supported = caps.Sampling != nil
		case "roots":
			supported = caps.RootsV2 != nil
		}
	}
	if !supported {
		return fmt.Errorf("client does not support %s", feature)
	}
	return nil
}

// usesNewProtocol tells whether the session speaks protocol 2026-07-28 or later.
func usesNewProtocol(session *gomcp.ServerSession) bool {
	if session == nil {
		return false
	}
	params := session.InitializeParams()
	return params != nil && params.ProtocolVersion >= protocolVersionMRTR
}

// AddEvent adds the message to the timeline of the call, if it has any.
func (tctx *ToolContext) AddEvent(msg string) {
	if msg != "" {
		tctx.timeline.AddEvent(tctx.Label, msg)
	}
}

// AddRemoteEvent adds the message and the data that came from a remote to the timeline of the call.
func (tctx *ToolContext) AddRemoteEvent(msg string, remoteText string, remoteData any, json bool) {
	if msg != "" || remoteData != nil {
		tctx.timeline.AddEventWithRemote(tctx.Label, msg, remoteText, nil, nil, remoteData, json)
	}
}

// AddData adds the data to the timeline of the call, if there is any.
func (tctx *ToolContext) AddData(data any, json bool) {
	if data != nil {
		tctx.timeline.AddData(tctx.Label, data, json)
	}
}

// Log keeps the message of the call. A message that has no args is not a format, so a "%" in it stays as it is.
func (tctx *ToolContext) Log(msg string, args ...any) string {
	if len(args) > 0 {
		msg = fmt.Sprintf(msg, args...)
	}
	tctx.log = append(tctx.log, msg)
	return msg
}

// Flush returns the messages that the call kept as one text, and optionally logs them and clears them.
func (tctx *ToolContext) Flush(print, clear bool) string {
	msg := strings.Join(tctx.log, " --> ")
	if clear {
		tctx.log = []string{}
	}
	if print {
		log.Println(msg)
	}
	return msg
}

// applyDelay logs and applies the delay of the call, if it has one.
func (tctx *ToolContext) applyDelay() {
	if tctx.args.Delay != nil {
		d := tctx.args.Delay.Compute()
		tctx.Log("Server %s Tool %s: \U0001F634\U0001F4A4 sleeping for [%s]", tctx.Label, tctx.Tool.Name, d)
		tctx.args.Delay.Apply()
	}
}

// getRequestHeaders gives the headers of the request that the call came with, which it also saves in the request store.
func getRequestHeaders(ctx context.Context, req *gomcp.CallToolRequest, rs *util.RequestStore) http.Header {
	var headers http.Header
	if req.Extra != nil && req.Extra.Header != nil {
		// A copy, since the request is served while the headers are read, and the ones that are added below are not the
		// ones of the client.
		headers = req.Extra.Header.Clone()
		headers.Del(headerRequestKey)
	}
	if rs != nil {
		if headers != nil {
			rs.RequestHeaders = headers
		} else {
			headers = rs.RequestHeaders
		}
	}
	if headers == nil {
		headers = util.GetRequestHeaders(ctx)
	}
	if headers != nil && rs != nil {
		headers["RequestURI"] = []string{rs.RequestURI}
		headers["RequestHost"] = []string{rs.RequestHost}
	}
	return headers
}

// parseArgs reads the args of a call. A call with no args has the default ones.
func parseArgs(raw json.RawMessage) (*aicommon.ToolCallArgs, error) {
	args := aicommon.NewCallArgs()
	if len(raw) == 0 {
		return args, nil
	}
	if err := json.Unmarshal(raw, args); err != nil {
		return nil, err
	}
	args.ToolDef = map[string]any{}
	if err := json.Unmarshal(raw, &args.ToolDef); err != nil {
		return nil, err
	}
	return args, nil
}

var errNoSession = errors.New("the call has no client session")

// session gives the session of the client that the call came from. A call that didn't come from a client, like the
// one of the admin API, has none.
func (tctx *ToolContext) session() (*gomcp.ServerSession, error) {
	if tctx.req == nil || tctx.req.Session == nil {
		return nil, errNoSession
	}
	return tctx.req.Session, nil
}

// notifyClient sends the message to the client of the session as a progress notification, with the progress token of the request, and does nothing if there is no session.
func notifyClient(ctx context.Context, params gomcp.Params, msg string, session *gomcp.ServerSession, meta gomcp.Meta) {
	if session == nil {
		return
	}
	np := &gomcp.ProgressNotificationParams{
		Meta:    meta,
		Message: msg,
	}
	if params != nil {
		np.ProgressToken = params.GetMeta()["progressToken"]
	}
	session.NotifyProgress(ctx, np)
}
