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

package a2aserver

import (
	"net/http"
	"strings"
	"testing"

	a2aclient "goto/pkg/ai/a2a/client"
	"goto/pkg/ai/a2a/model"
	"goto/pkg/ai/registry"
)

// federateConfig is the config of an agent that has an agent and a tool, which are triggered by the given triggers.
func federateConfig(agentTrigger, toolTrigger string) *model.AgentConfig {
	return &model.AgentConfig{Delegates: &model.DelegateConfig{
		Agents: map[string]*model.DelegateAgentCall{
			"a1": {AgentCall: &a2aclient.AgentCall{Name: "remote-1", CardURL: "localhost:1/"}, Triggers: []string{agentTrigger}},
		},
		Tools: map[string]*model.DelegateToolCall{
			"t1": {ToolCall: &mcpToolCall{Tool: "echo-tool", URL: "localhost:3/mcp"}, Triggers: []string{toolTrigger}},
		},
	}}
}

// A trigger is a regular expression that the user gives, and one that isn't valid used to panic when the agent was added.
func TestAgentWithAnInvalidTriggerIsNotAdded(t *testing.T) {
	ts := newTestServer(t)
	for _, tt := range []struct{ name, agentTrigger, toolTrigger, want string }{
		{"agent", "(unclosed", "ok", "Agent [a1] has an invalid trigger [(unclosed]"},
		{"tool", "ok", "[a-", "Tool [t1] has an invalid trigger [[a-]"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			name := uniqueName("bad-trigger-" + tt.name)
			agent := ts.newAgent(name, false, &model.AgentBehavior{Federate: true}, federateConfig(tt.agentTrigger, tt.toolTrigger))
			err := GetOrAddServer(ts.port).AddAgent(agent)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("AddAgent error = %v, want it to have %q", err, tt.want)
			}
			if GetAgent(ts.port, name) != nil {
				t.Errorf("agent [%s] with an invalid trigger is on the server", name)
			}
			// What is wrong with a delegate leaves all of them as they were given: nothing is indexed or tracked.
			for n, a := range agent.Config.Delegates.Agents {
				if a.Tracker != nil {
					t.Errorf("agent delegate [%s] was given a tracker by the failed preparation", n)
				}
			}
			for n, tl := range agent.Config.Delegates.Tools {
				if tl.Tracker != nil {
					t.Errorf("tool delegate [%s] was given a tracker by the failed preparation", n)
				}
			}
			if b, ok := agent.Behavior.Impl.(*AgentBehaviorFederate); !ok || len(b.triggers) != 0 {
				t.Errorf("behavior = %#v, want no triggers indexed by the failed preparation", agent.Behavior.Impl)
			}
		})
	}
}

// The API tells which agent has the trigger that is invalid, and still adds the others of the payload.
func TestAddAgentsAPIWithAnInvalidTrigger(t *testing.T) {
	ts := newTestServer(t)
	bad, good := uniqueName("api-bad-trigger"), uniqueName("api-good-trigger")
	t.Cleanup(func() {
		registry.TheAgentRegistry.RemoveAgent(bad)
		registry.TheAgentRegistry.RemoveAgent(good)
	})
	body := agentsBody(t,
		ts.newAgent(bad, false, &model.AgentBehavior{Federate: true}, federateConfig("a(", "ok")),
		ts.newAgent(good, false, &model.AgentBehavior{Federate: true}, federateConfig("a", "t")))
	resp := ts.request("POST", "/a2a/agents/add", body)
	if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body, "invalid trigger [a(]") {
		t.Errorf("add = %d: %s, want a bad request that tells the trigger", resp.Code, resp.Body)
	}
	if GetAgent(ts.port, bad) != nil {
		t.Errorf("agent [%s] with an invalid trigger is on the server", bad)
	}
	if GetAgent(ts.port, good) == nil {
		t.Errorf("agent [%s] is not on the server, but its trigger is valid", good)
	}
	if registry.TheAgentRegistry.GetAgents(bad)[ts.port] != nil {
		t.Errorf("agent [%s] with an invalid trigger is in the registry", bad)
	}
}

// completedCount is the number of times that the stream told that the task was completed.
func completedCount(r *reply) int {
	n := 0
	for _, text := range r.Texts {
		if strings.Contains(text, "[Task completed successfully]") {
			n++
		}
	}
	return n
}

// A stream that ends, by its count or by a stop, completes the task once. It used to complete it where the stream ended,
// and again where the session ended.
func TestStreamCompletesTheTaskOnce(t *testing.T) {
	ts := newTestServer(t)
	t.Run("by its count", func(t *testing.T) {
		name, _ := ts.addStreamAgent("stream-once", 3)
		r := ts.call(name, "go", nil)
		if r.Err != nil || countResults(r) != 3 {
			t.Fatalf("texts = %v, err = %v, want the 3 results", r.Texts, r.Err)
		}
		if n := completedCount(r); n != 1 {
			t.Errorf("the task was completed %d times, want once: %v", n, r.Texts)
		}
		if r.has("Stop requested") {
			t.Errorf("texts = %v, want a stream that wasn't stopped not to tell that a stop was requested", r.Texts)
		}
	})
	t.Run("by a stop", func(t *testing.T) {
		name, _ := ts.addStreamAgent("stream-stop-once", 60)
		r := runStreamAndStop(t, ts, name, "stop")
		if r.Err != nil || !r.has("Stop requested") {
			t.Fatalf("texts = %v, err = %v, want a stream that was stopped", r.Texts, r.Err)
		}
		if n := completedCount(r); n != 1 {
			t.Errorf("the task was completed %d times, want once: %v", n, r.Texts)
		}
	})
}

// The chunks of the payload of the agent are what the stream is made of: each message has the chunk that it is the turn of,
// with the text of the request.
func TestStreamMessagesHaveTheChunksOfThePayload(t *testing.T) {
	ts := newTestServer(t)
	name, agent := ts.add("stream-chunks", true, &model.AgentBehavior{Stream: true}, nil)
	if err := agent.SetPayload([]byte(`{"textStream":["alpha {current}/{total}","beta"],"streamCount":3,"delay":{"min":"1ms","max":"1ms"}}`)); err != nil {
		t.Fatalf("SetPayload failed: %v", err)
	}
	r := ts.call(name, "go {current}", nil)
	if r.Err != nil {
		t.Fatalf("call failed: %v", r.Err)
	}
	for _, want := range []string{
		"Result# 1 (of 3): go 1, payload: alpha 1/3",
		"Result# 2 (of 3): go 2, payload: beta",
		"Result# 3 (of 3): go 3, payload: alpha 3/3",
	} {
		if !r.has(want) {
			t.Errorf("texts = %v, want one with [%s]", r.Texts, want)
		}
	}
}

// A payload that isn't a stream has its text for the one message that it gives, when the request asks for a count.
func TestStreamMessageHasTheTextOfAPayloadThatIsNotAStream(t *testing.T) {
	ts := newTestServer(t)
	name, agent := ts.add("stream-text-payload", true, &model.AgentBehavior{Stream: true}, nil)
	if err := agent.SetPayload([]byte(`{"text":"static {total}"}`)); err != nil {
		t.Fatalf("SetPayload failed: %v", err)
	}
	r := ts.call(name, "go 2", nil)
	if r.Err != nil || !r.has("Result# 1 (of 2): go 2, payload: static 2") || countResults(r) != 1 {
		t.Errorf("texts = %v, err = %v, want the one message that has the text of the payload", r.Texts, r.Err)
	}
}
