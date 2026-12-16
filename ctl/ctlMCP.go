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
	"bytes"
	"fmt"
	mcpserver "goto/pkg/ai/mcp/server"
	"goto/pkg/util"
	"goto/pkg/util/payload"
	"log"
	"net/http"
	"reflect"
)

type MCPCompletions struct {
	List  []string `yaml:"list,omitempty"`
	Delay string   `yaml:"delay,omitempty"`
}

type MCPToolPayload struct {
	Name    string         `yaml:"name,omitempty"`
	Payload map[string]any `yaml:"payload,omitempty"`
}

type StreamPayload struct {
	Data  []map[string]any `yaml:"data,omitempty"`
	Count int              `yaml:"count,omitempty"`
	Delay string           `yaml:"delay,omitempty"`
}

type MCPStreamPayload struct {
	Name    string         `yaml:"name,omitempty"`
	Payload *StreamPayload `yaml:"payload,omitempty"`
}

type MCPServerPayloads struct {
	Completions    *MCPCompletions     `yaml:"completions,omitempty"`
	ToolPayloads   []*MCPToolPayload   `yaml:"toolPayloads,omitempty"`
	StreamPayloads []*MCPStreamPayload `yaml:"streamPayloads,omitempty"`
}

type MCPClientPayloads struct {
	Sample map[string]any   `yaml:"sample,omitempty"`
	Elicit map[string]any   `yaml:"elicit,omitempty"`
	Roots  []map[string]any `yaml:"roots,omitempty"`
}

type MCPPayloads struct {
	Server *MCPServerPayloads `yaml:"server,omitempty"`
	Client *MCPClientPayloads `yaml:"client,omitempty"`
}

type MCPServer struct {
	name      string
	Server    *mcpserver.MCPServerPayload `yaml:"server"`
	Tools     []map[string]any            `yaml:"tools,omitempty"`
	Prompts   []map[string]any            `yaml:"prompts,omitempty"`
	Resources []map[string]any            `yaml:"resources,omitempty"`
	Templates []map[string]any            `yaml:"templates,omitempty"`
	Payloads  *MCPPayloads                `yaml:"payloads,omitempty"`
}

type MCP struct {
	ToolSchemas      []map[string]any `yaml:"toolSchemas,omitempty"`
	Servers          []*MCPServer     `yaml:"servers,omitempty"`
	toolInputSchemas map[string]map[string]any
}

var (
	defaultInputSchema = map[string]any{
		"type":     "object",
		"required": []any{},
	}
)

func processMCP(config *GotoConfig) {
	if config.MCP == nil || len(config.MCP.Servers) == 0 {
		log.Println("No MCP servers to configure")
		return
	}
	config.MCP.ProcessToolSchemas()
	servers := []any{}
	valid := []*MCPServer{}
	for _, s := range config.MCP.Servers {
		if s == nil || s.Server == nil {
			log.Println("Skipping an MCP server that has no server config")
			continue
		}
		config.MCP.ProcessMCPServer(s)
		servers = append(servers, s.Server)
		valid = append(valid, s)
	}
	config.MCP.sendMCPServers(servers)
	for _, s := range valid {
		config.MCP.sendMCPConfigs(s)
	}
}

func (m *MCP) ProcessToolSchemas() {
	m.toolInputSchemas = map[string]map[string]any{}
	for _, s := range m.ToolSchemas {
		name, hasName := s["name"].(string)
		schema, hasSchema := s["inputSchema"].(map[string]any)
		if hasName && hasSchema {
			m.toolInputSchemas[name] = schema
		} else if s["name"] != nil || s["inputSchema"] != nil {
			log.Printf("Invalid tool schema [%v]: it needs a name and an input schema that is an object", s["name"])
		}
	}

}

func (m *MCP) ProcessMCPServer(server *MCPServer) {
	if server == nil || server.Server == nil {
		return
	}
	server.name = server.Server.Name
	if server.Tools != nil {
		// A tool that refers to a schema that is not defined is left out, as the log says, and not left in without an
		// input schema: the server refuses a tool without one, and it stops adding the tools that come after it.
		tools := make([]map[string]any, 0, len(server.Tools))
		for _, t := range server.Tools {
			tool, ok := t["tool"].(map[string]any)
			if !ok {
				tools = append(tools, t)
				continue
			}
			if t["schema"] != nil {
				schemaName, _ := t["schema"].(string)
				if m.toolInputSchemas[schemaName] == nil {
					log.Printf("Invalid tool schema reference: %v. Skipping tool [%v]", t["schema"], tool["name"])
					continue
				}
				tool["inputSchema"] = m.toolInputSchemas[schemaName]
			} else if tool["inputSchema"] == nil {
				tool["inputSchema"] = defaultInputSchema
			}
			tools = append(tools, t)
		}
		server.Tools = tools
	}
}

func (m *MCP) sendMCPServers(servers []any) {
	if len(servers) == 0 {
		return
	}
	url := fmt.Sprintf("%s/mcpapi/servers/add", currentContext.RemoteGotoURL)
	json := payload.ToJSONBytes(servers)
	if json == nil {
		log.Printf("error marshalling Server JSON: %+v", servers)
		return
	}
	log.Printf("Sending MCP servers to [%s]\n", url)
	resp, err := http.Post(url, "application/json", bytes.NewReader(json))
	if err != nil {
		log.Printf("Failed to send MCP servers. Error [%s], Content:: %v\n", err, servers)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		log.Printf("Server returned non-OK status: %s\n", resp.Status)
	} else {
		log.Printf("MCP Servers sent successfully. Response: [%s]\n", util.Read(resp.Body))
	}
}

func (m *MCP) sendMCPConfigs(server *MCPServer) {
	if server == nil {
		return
	}
	serverURL := func(serverName, uri string) string {
		return fmt.Sprintf("%s/mcpapi/server/%s/%s", currentContext.RemoteGotoURL, serverName, uri)
	}
	clientURL := func(serverName, uri string) string {
		return fmt.Sprintf("%s/mcpapi/client/%s/%s", currentContext.RemoteGotoURL, serverName, uri)
	}
	sendData := func(serverName, kind, url string, data any) {
		if data == nil || reflect.ValueOf(data).IsNil() {
			return
		}
		json := payload.ToJSONBytes(data)
		if json == nil {
			log.Printf("JSON marshalling error. Server [%s] JSON: %+v", server.name, data)
			return
		}
		log.Printf("Sending %s for MCP Server [%s] to URL [%s]\n", kind, serverName, url)
		resp, err := http.Post(url, "application/json", bytes.NewReader(json))
		if err != nil {
			log.Printf("Failed to send %s for MCP Server [%s]. Error [%s]n", kind, serverName, err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			log.Printf("Non-OK status for %s for MCP Server [%s]: %s\n", kind, serverName, resp.Status)
		} else {
			log.Printf("%s sent successfully for MCP Server [%s]. Response: [%s]\n", kind, serverName, util.Read(resp.Body))
		}
	}
	sendData(server.name, "tools", serverURL(server.name, "tools/add"), server.Tools)
	sendData(server.name, "prompts", serverURL(server.name, "prompts/add"), server.Prompts)
	sendData(server.name, "resources", serverURL(server.name, "resources/add"), server.Resources)
	sendData(server.name, "templates", serverURL(server.name, "templates/add"), server.Templates)
	if server.Payloads != nil {
		sps := server.Payloads.Server
		if sps != nil {
			if sps.Completions != nil {
				sendData(server.name, "completions", serverURL(server.name, fmt.Sprintf("payload/completion/delay=%s?type=ref/prompt", sps.Completions.Delay)), sps.Completions.List)
			}
			for _, tp := range sps.ToolPayloads {
				if tp == nil {
					continue
				}
				sendData(server.name, tp.Name+" payload", serverURL(server.name, fmt.Sprintf("payload/tools/%s", tp.Name)), tp.Payload)
			}
			for _, sp := range sps.StreamPayloads {
				if sp == nil || sp.Payload == nil || sp.Payload.Data == nil {
					continue
				}
				url := ""
				if sp.Payload.Delay != "" {
					url = serverURL(server.name, fmt.Sprintf("payload/tools/%s/stream/count=%d/delay=%s", sp.Name, sp.Payload.Count, sp.Payload.Delay))
				} else {
					url = serverURL(server.name, fmt.Sprintf("payload/tools/%s/stream/count=%d", sp.Name, sp.Payload.Count))
				}
				sendData(server.name, sp.Name+" payload", url, sp.Payload.Data)
			}
		}
		spc := server.Payloads.Client
		if spc != nil {
			sendData(server.name, "client sample payload", clientURL(server.name, "payload/sample"), spc.Sample)
			sendData(server.name, "client elicit payload", clientURL(server.name, "payload/elicit"), spc.Elicit)
			sendData(server.name, "client roots payload", clientURL(server.name, "payload/roots"), spc.Roots)
		}
	}
}
