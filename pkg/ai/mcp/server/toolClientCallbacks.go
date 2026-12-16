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
	"errors"
	"fmt"
	"goto/pkg/util"

	"github.com/google/jsonschema-go/jsonschema"
	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// The keys of the input requests that the tools make of the client. A call is answered under the key that it asked with.
const (
	inputKeyElicit = "elicit"
	inputKeySample = "sample"
	inputKeyRoots  = "roots"
)

// elicit asks the client for input as described by the response payload of the tool, and reports the reply. A session that
// speaks protocol 2026-07-28 or later is asked in the result of the call, which the client repeats with the reply (multi
// round-trip requests), and any other is sent the request.
func (t *MCPTool) elicit(tctx *ToolContext) (*gomcp.CallToolResult, error) {
	if response := tctx.inputResponse(inputKeyElicit); response != nil {
		res, ok := response.(*gomcp.ElicitResult)
		if !ok || res == nil {
			return nil, fmt.Errorf("Server [%s] got an unexpected elicit response from client of type [%T]", tctx.Server.GetName(), response)
		}
		return t.elicitReply(tctx, res), nil
	}
	tctx.AddEvent(fmt.Sprintf("Server [%s] sent elicit request to client", tctx.Server.GetName()))
	params := &gomcp.ElicitParams{}
	if tctx.Response != nil && tctx.Response.JSON != nil {
		params.Message = tctx.Response.JSON.GetText("message")
		schema := tctx.Response.JSON.Get("requestedSchema")
		properties := map[string]*jsonschema.Schema{}
		for k, v := range schema.Get("properties").JSON().Object() {
			vj := util.JSONFromJSON(v)
			properties[k] = &jsonschema.Schema{Type: vj.GetText("type")}
		}
		params.RequestedSchema = &jsonschema.Schema{
			Type:       schema.GetText("type"),
			Properties: properties,
		}
	}
	session, err := tctx.session()
	if err != nil {
		return nil, fmt.Errorf("Server [%s] failed to get elicit response from client with error [%s]", tctx.Server.GetName(), err.Error())
	}
	if usesNewProtocol(session) {
		if err := requireClientFeature(session, "elicitation"); err != nil {
			return nil, fmt.Errorf("Server [%s] failed to get elicit response from client with error [%s]", tctx.Server.GetName(), err.Error())
		}
		return tctx.needsInput(inputKeyElicit, params), nil
	}
	res, err := session.Elicit(tctx.ctx, params)
	if err != nil {
		msg := fmt.Sprintf("Server [%s] failed to get elicit response from client with error [%s]", tctx.Server.GetName(), err.Error())
		tctx.Log(msg)
		return nil, errors.New(msg)
	}
	return t.elicitReply(tctx, res), nil
}

// elicitReply reports what the client replied to the elicit request.
func (t *MCPTool) elicitReply(tctx *ToolContext, res *gomcp.ElicitResult) *gomcp.CallToolResult {
	var msg string
	if res.Action == "decline" {
		tctx.Log("%s Client declined Elicitation", tctx.Label)
	}
	var data map[string]any
	if res.Content == nil {
		msg = tctx.Log("Server [%s] Empty elicit response from client", tctx.Server.GetName())
	} else {
		msg = fmt.Sprintf("Server [%s] Received elicit response from client", tctx.Server.GetName())
		data = extractClientData(res.Content)
		tctx.AddRemoteEvent(msg, "", data, false)
	}
	tctx.applyDelay()
	return &gomcp.CallToolResult{
		Content: []gomcp.Content{
			&gomcp.TextContent{Text: msg},
		},
	}
}

// sample asks the client to create a message from the response payload of the tool, and reports the sample that it got. A
// session that speaks protocol 2026-07-28 or later is asked in the result of the call, which the client repeats with the
// sample (multi round-trip requests), and any other is sent the request.
func (t *MCPTool) sample(tctx *ToolContext) (*gomcp.CallToolResult, error) {
	if response := tctx.inputResponse(inputKeySample); response != nil {
		return t.sampleReply(tctx, response)
	}
	session, err := tctx.session()
	if err != nil {
		return nil, fmt.Errorf("sampling failed: %s", err.Error())
	}
	params := &gomcp.CreateMessageParams{
		Messages: []*gomcp.SamplingMessage{{
			Role:    "user",
			Content: &gomcp.TextContent{Text: util.ToJSONText(tctx.Response)},
		}},
		IncludeContext: "allServers",
		SystemPrompt:   tctx.Tool.Description,
		MaxTokens:      10,
	}
	if usesNewProtocol(session) {
		if err := requireClientFeature(session, "sampling"); err != nil {
			return nil, fmt.Errorf("sampling failed: %s", err.Error())
		}
		return tctx.needsInput(inputKeySample, params), nil
	}
	res, err := session.CreateMessage(tctx.ctx, params)
	if err != nil || res == nil {
		tctx.Log("Server [%s] failed to get sample from client", tctx.Server.GetName())
		if err == nil {
			err = errors.New("no response from the client")
		}
		return nil, fmt.Errorf("sampling failed: %v", err)
	}
	return t.sampleReply(tctx, res)
}

// sampleReply reports the sample that the client replied with. A reply to a request that was made of the session is of
// either of the types of results of the sampling, depending on how it got to the server.
func (t *MCPTool) sampleReply(tctx *ToolContext, response gomcp.InputResponse) (*gomcp.CallToolResult, error) {
	var model, stopReason string
	var role gomcp.Role
	var contents []gomcp.Content
	switch res := response.(type) {
	case *gomcp.CreateMessageResult:
		if res != nil {
			model, role, stopReason, contents = res.Model, res.Role, res.StopReason, []gomcp.Content{res.Content}
		}
	case *gomcp.CreateMessageWithToolsResult:
		if res != nil {
			model, role, stopReason, contents = res.Model, res.Role, res.StopReason, res.Content
		}
	default:
		return nil, fmt.Errorf("sampling failed: unexpected response from the client of type [%T]", response)
	}
	if len(contents) == 0 {
		tctx.Log("Server [%s] failed to get sample from client", tctx.Server.GetName())
		return nil, errors.New("sampling failed: no response from the client")
	}
	msg := fmt.Sprintf("Server [%s] got sample from client", tctx.Server.GetName())
	tctx.AddRemoteEvent(msg, "", extractClientData(contents[0]), false)
	tctx.applyDelay()
	result := &gomcp.CallToolResult{}
	result.Content = []gomcp.Content{
		&gomcp.TextContent{Text: "Sampling successful"},
		&gomcp.TextContent{Text: "Model: " + model},
		&gomcp.TextContent{Text: "Role: " + string(role)},
		&gomcp.TextContent{Text: "StopReason: " + stopReason},
	}
	result.Content = append(result.Content, contents...)
	return result, nil
}

// extractClientData turns the content that the client sent into a map, parsing it as JSON if it is text.
func extractClientData(content any) map[string]any {
	if m, ok := content.(map[string]any); ok {
		return m
	}
	if text, ok := content.(gomcp.TextContent); ok {
		json, ok := util.JSONFromJSONText(text.Text)
		if ok && !json.IsEmpty() {
			return json.Object()
		}
		return map[string]any{"content": text.Text}
	}
	if text, ok := content.(*gomcp.TextContent); ok {
		json, ok := util.JSONFromJSONText(text.Text)
		if ok && !json.IsEmpty() {
			return json.Object()
		}
		return map[string]any{"content": text.Text}
	}
	return nil
}
