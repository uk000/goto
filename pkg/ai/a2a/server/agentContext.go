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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	a2aclient "goto/pkg/ai/a2a/client"
	"goto/pkg/ai/a2a/model"
	mcpclient "goto/pkg/ai/mcp/client"
	"goto/pkg/constants"
	"goto/pkg/server/intercept"
	"goto/pkg/types"
	"goto/pkg/util"
	"goto/pkg/util/payload"
	"goto/pkg/util/timeline"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	a2aproto "trpc.group/trpc-go/trpc-a2a-go/protocol"
	"trpc.group/trpc-go/trpc-a2a-go/taskmanager"
)

type AgentTask struct {
	agent      *model.Agent
	behavior   model.IAgentBehavior
	taskID     string
	input      *a2aproto.Message
	options    *taskmanager.ProcessOptions
	handler    taskmanager.TaskHandler
	subscriber taskmanager.TaskSubscriber
}

type AgentContext struct {
	port             int
	label            string
	serverID         string
	listener         string
	agent            *model.Agent
	behavior         model.IAgentBehavior
	ctx              context.Context
	rs               *util.RequestStore
	requestHeaders   http.Header
	delay            *types.Delay
	triggers         DelegateTriggers
	tools            map[string]map[string]*model.DelegateToolCall
	agents           map[string]map[string]*model.DelegateAgentCall
	input            *a2aproto.Message
	inputData        map[string]any
	inputText        string
	options          *taskmanager.ProcessOptions
	handler          taskmanager.TaskHandler
	task             *AgentTask
	logs             []string
	localProgress    chan *types.Pair[string, any]
	toolResults      map[string]any
	agentResults     map[string]any
	forcedStatus     int
	overrideDelay    time.Duration
	timeline         *timeline.Timeline
	surfaceData      bool
	reportTimeline   bool
	err              error
	upstreamHeaders  map[string]any
	upstreamStatuses map[string]any
	remoteGotos      map[string]bool
	irw              *intercept.InterceptResponseWriter

	// lock guards err, forcedStatus, remoteGotos, upstreamHeaders, upstreamStatuses and agentResults, which the
	// delegates of an agent update from their own goroutines when they run in parallel.
	lock sync.Mutex
	// handlerLock serializes the calls to the handler of the task. The task manager does not take updates of a task
	// from several goroutines at once, which is what the delegates, what reads their progress and the timeline make.
	handlerLock sync.Mutex
}

type DelegateCallContext struct {
	agentCall        *a2aclient.AgentCall
	toolCall         *mcpclient.ToolCall
	httpCall         *model.HTTPCall
	name             string
	url              string
	upstreamProgress chan *types.Pair[string, any]
	tracker          *model.DelegateTracker
}

type agentOverrides struct {
	tool        string
	agent       string
	url         string
	remoteInput string
	count       int
	delay       time.Duration
	args        map[string]any
}

// newAgentContext creates the context of a call to the agent, which surfaces data by default.
func newAgentContext(port int, serverID, listenerLabel string, agent *model.Agent, headers http.Header, rs *util.RequestStore) *AgentContext {
	ac := &AgentContext{
		port:             port,
		label:            agent.ID,
		serverID:         serverID,
		listener:         listenerLabel,
		agent:            agent,
		requestHeaders:   headers,
		rs:               rs,
		surfaceData:      true,
		upstreamHeaders:  map[string]any{},
		upstreamStatuses: map[string]any{},
		remoteGotos:      map[string]bool{},
	}
	return ac
}

// newDelegateCallContext creates the context of a call to a delegate tool or agent.
func newDelegateCallContext(tc *mcpclient.ToolCall, ac *a2aclient.AgentCall, tracker *model.DelegateTracker) *DelegateCallContext {
	dc := &DelegateCallContext{
		toolCall:  tc,
		agentCall: ac,
		tracker:   tracker,
	}
	if tc != nil {
		dc.name = tc.Tool
		dc.url = tc.URL
	} else if ac != nil {
		dc.name = ac.Name
		dc.url = ac.AgentURL
		dc.upstreamProgress = make(chan *types.Pair[string, any], 10)
	}
	return dc
}

// setContext binds the task, input and handler of the call to the context, and creates its timeline.
func (ac *AgentContext) setContext(ctx context.Context, b *AgentBehaviorImpl, task *AgentTask, input *a2aproto.Message, options *taskmanager.ProcessOptions, handler taskmanager.TaskHandler) {
	ac.ctx = ctx
	ac.behavior = b
	ac.task = task
	ac.input = input
	ac.options = options
	ac.handler = handler
	ac.delay = b.delay
	if abd, ok := ac.behavior.(*AgentBehaviorFederate); ok {
		ac.triggers = abd.triggers
	}
	ac.timeline = timeline.NewTimeline(ac.port, ac.label, map[string]any{
		constants.HeaderGotoA2AServer: ac.serverID,
		constants.HeaderGotoA2AAgent:  ac.agent.Card.Name,
	}, nil, ac.requestHeaders, nil, ac.notifyUpdate, ac.notifyEndSession)
	ac.loadInputs(input)
	ac.timeline.AddEvent(ac.agent.ID, fmt.Sprintf("Received Agent Call [%s]", ac.agent.Card.Name))
}

// detectAndConfigureFeature turns a feature key and value in the input into settings of the timeline and context.
func (ac *AgentContext) detectAndConfigureFeature(k string, v any) {
	k = strings.ToLower(k)
	if strings.Contains(k, "content") || strings.Contains(k, "message") {
		ac.timeline.ResultOnly = !util.AnyToBool(v)
	} else if strings.Contains(k, "timeline") {
		ac.reportTimeline = util.AnyToBool(v)
	} else if strings.Contains(k, "events") {
		if strings.Contains(k, "no") {
			ac.timeline.NoEvents = util.AnyToBool(v)
		} else {
			ac.timeline.NoEvents = !util.AnyToBool(v)
		}
	} else if strings.Contains(k, "result") {
		if strings.Contains(k, "only") {
			ac.timeline.ResultOnly = util.AnyToBool(v)
		} else {
			ac.timeline.ResultOnly = !util.AnyToBool(v)
		}
	} else if strings.Contains(k, "show") || strings.Contains(k, "data") {
		ac.surfaceData = util.AnyToBool(v)
	}
}

// loadInputs reads the text and data parts of the input message, and detects the hints in the text.
func (ac *AgentContext) loadInputs(input *a2aproto.Message) {
	s := strings.Builder{}
	ac.inputData = map[string]any{}
	for _, part := range input.Parts {
		if p, ok := part.(*a2aproto.TextPart); ok {
			s.WriteString(p.Text)
		} else if dp, ok := part.(*a2aproto.DataPart); ok {
			if dp.Data != nil {
				if m, ok := dp.Data.(map[string]any); ok {
					for k, v := range m {
						ac.inputData[k] = v
						if vm, ok := v.(map[string]any); ok {
							for k2, v2 := range vm {
								ac.detectAndConfigureFeature(k2, v2)
							}
						} else {
							ac.detectAndConfigureFeature(k, v)
						}
					}
				}
			}
		}
	}
	ac.inputText = s.String()
	ac.detectHints()
}

// detectHints extracts the status, delay, input and feature hints from the input text, and applies them.
func (ac *AgentContext) detectHints() {
	inputText := ac.inputText
	inputText, ac.forcedStatus = util.ExtractStatusHint(inputText)
	inputText, ac.overrideDelay = util.ExtractDurationHint(inputText)
	inputText, inputs := util.ExtractInputHint(inputText)
	for k, v := range inputs {
		ac.detectAndConfigureFeature(k, v)
	}
	inputText, feature, flag := util.ExtractFeatureHint(inputText)
	for {
		if feature == "" {
			break
		}
		ac.detectAndConfigureFeature(feature, flag)
		inputText, feature, flag = util.ExtractFeatureHint(inputText)
	}
	// count, inputText := util.ExtractNumberHint(inputText)
}

// detectRemoteCalls extracts hints and JSONs from the input text, and matches the delegates that it triggers.
func (ac *AgentContext) detectRemoteCalls() {
	inputText := ac.inputText
	inputText, jsons := util.ExtractEmbeddedJSONs(inputText)
	inputText, targetHint := util.ExtractTargetHint(inputText)
	inputText, inputs := util.ExtractInputHint(inputText)
	inputText, portHint := util.ExtractPortHint(inputText)
	inputText, forcedStatus := util.ExtractStatusHint(inputText)
	ac.matchDelegates(inputText, portHint, targetHint, inputs)
	ac.sendDelegatesMatchUpdate()
	// count, inputText := util.ExtractNumberHint(inputText)
	// overrideDelay, inputText := util.ExtractDurationHint(inputText)
	ac.setOverrideParamsFromInput(jsons, inputs, forcedStatus)
	ac.inputText = inputText
}

// sendDelegatesMatchUpdate tells the client which tools and agents were matched.
func (ac *AgentContext) sendDelegatesMatchUpdate() {
	toolNames := []string{}
	agentNames := []string{}
	for name, tservers := range ac.tools {
		for server := range tservers {
			toolNames = append(toolNames, fmt.Sprintf("%s@%s", name, server))
		}
	}
	for name, aservers := range ac.agents {
		for server, _ := range aservers {
			agentNames = append(agentNames, fmt.Sprintf("%s@%s", name, server))
		}
	}
	msg := fmt.Sprintf("Matched Tools: %+v, Agents: %+v", toolNames, agentNames)
	log.Println(msg)
	ac.sendTaskStatusUpdate(a2aproto.TaskStateWorking, msg)
}

// matchDelegates picks the tools and agents to call by the inputs and triggers that match, up to MaxCalls.
func (ac *AgentContext) matchDelegates(input string, portHint, delegateHint string, inputs map[string]string) {
	ac.tools = map[string]map[string]*model.DelegateToolCall{}
	ac.agents = map[string]map[string]*model.DelegateAgentCall{}
	if ac.agent.Config == nil || ac.agent.Config.Delegates == nil {
		return
	}
	addTool := func(d *model.DelegateToolCall) bool {
		tool := *d
		toolCall := *d.ToolCall
		tool.ToolCall = &toolCall
		add := false
		if portHint != "" {
			if strings.Contains(tool.ToolCall.URL, portHint) {
				add = true
			}
		} else {
			add = true
		}
		if delegateHint != "" && !strings.EqualFold(delegateHint, tool.ToolCall.Tool) {
			altDelegate := tool.Substitutes[delegateHint]
			if altDelegate != nil {
				msg := fmt.Sprintf("Using alternate server [%s] with URL [%s] Authority [%s] instead of default Server [%s] URL [%s]",
					delegateHint, altDelegate.URL, altDelegate.Authority, tool.ToolCall.Server, tool.ToolCall.URL)
				ac.sendTaskStatusUpdate(a2aproto.TaskStateWorking, msg)
				tool.ToolCall.URL = altDelegate.URL
				tool.ToolCall.Authority = altDelegate.Authority
			} else {
				delegate := ac.agent.Config.Delegates.Tools[delegateHint]
				if delegate != nil && !delegate.Disabled {
					toolCall = *delegate.ToolCall
					tool.ToolCall = &toolCall
				}
			}
		}
		if add {
			if ac.tools[d.GivenName] == nil {
				ac.tools[d.GivenName] = map[string]*model.DelegateToolCall{}
			}
			ac.tools[d.GivenName][tool.ToolCall.URL] = &tool
		}
		return add
	}
	addAgent := func(d *model.DelegateAgentCall) bool {
		agent := *d
		agentCall := *d.AgentCall
		agent.AgentCall = &agentCall
		add := false
		if portHint != "" {
			if strings.Contains(agent.AgentCall.AgentURL, portHint) {
				add = true
			}
		} else {
			add = true
		}
		if delegateHint != "" {
			altDelegate := agent.Substitutes[delegateHint]
			if altDelegate != nil {
				agent.AgentCall.AgentURL = altDelegate.URL
				agent.AgentCall.Authority = altDelegate.Authority
			} else {
				delegate := ac.agent.Config.Delegates.Agents[delegateHint]
				if delegate != nil && !delegate.Disabled {
					agentCall = *delegate.AgentCall
					agent.AgentCall = &agentCall
				}
			}
		}
		if add {
			if ac.agents[d.GivenName] == nil {
				ac.agents[d.GivenName] = map[string]*model.DelegateAgentCall{}
			}
			ac.agents[d.GivenName][agent.AgentCall.AgentURL] = &agent
		}
		return add
	}
	haveExactMatches := false
	for name := range inputs {
		if ac.agent.Config.Delegates.Agents != nil {
			d := ac.agent.Config.Delegates.Agents[name]
			if d != nil && !d.Disabled {
				if addAgent(ac.agent.Config.Delegates.Agents[name]) {
					haveExactMatches = true
				}
			}
		}
		if ac.agent.Config.Delegates.Tools != nil {
			d := ac.agent.Config.Delegates.Tools[name]
			if d != nil && !d.Disabled {
				if addTool(ac.agent.Config.Delegates.Tools[name]) {
					haveExactMatches = true
				}
			}
		}
		if len(ac.tools)+len(ac.agents) >= ac.agent.Config.Delegates.MaxCalls {
			break
		}
	}
	for _, dInfos := range ac.triggers {
		for _, delegateTriple := range dInfos {
			if len(ac.tools)+len(ac.agents) >= ac.agent.Config.Delegates.MaxCalls {
				break
			}
			triggerPair := delegateTriple.First
			if strings.EqualFold(triggerPair.Left, input) {
				if delegateTriple.Second != nil && !delegateTriple.Second.Disabled {
					if addTool(delegateTriple.Second) {
						haveExactMatches = true
					}
				}
				if delegateTriple.Third != nil && !delegateTriple.Third.Disabled {
					if addAgent(delegateTriple.Third) {
						haveExactMatches = true
					}
				}
			}
		}
	}
	if !haveExactMatches {
		for _, dInfos := range ac.triggers {
			for _, delegateTriple := range dInfos {
				if len(ac.tools)+len(ac.agents) >= ac.agent.Config.Delegates.MaxCalls {
					break
				}
				triggerPair := delegateTriple.First
				if triggerPair.Right.MatchString(input) || strings.Contains(triggerPair.Left, input) {
					if delegateTriple.Second != nil && !delegateTriple.Second.Disabled {
						addTool(delegateTriple.Second)
					}
					if delegateTriple.Third != nil && !delegateTriple.Third.Disabled {
						addAgent(delegateTriple.Third)
					}
				}
			}
		}
	}
}

// setOverrideParamsFromInput applies the overrides in the input to the matched delegates.
func (ac *AgentContext) setOverrideParamsFromInput(jsons []map[string]any, inputs map[string]string, forcedStatus int) {
	overrides := extractJSONValues(jsons)
	for name, override := range overrides {
		if tcalls := ac.tools[name]; tcalls != nil {
			for _, t := range tcalls {
				if override.url != "" {
					msg := fmt.Sprintf("Will use URL [%s] instead of [%s] for Tool [%s]", override.url, t.ToolCall.URL, t.ToolCall.Tool)
					log.Println(msg)
					ac.sendTaskStatusUpdate(a2aproto.TaskStateWorking, msg)
					t.ToolCall.URL = override.url
				}
				if override.args != nil {
					msg := fmt.Sprintf("Will use Args %+v instead of %+v for Tool [%s]", override.args, t.ToolCall.Args, t.ToolCall.Tool)
					log.Println(msg)
					ac.sendTaskStatusUpdate(a2aproto.TaskStateWorking, msg)
					t.ToolCall.Args.UpdateFromInputArgs(override.args)
				}
				if forcedStatus > 0 {
					t.ToolCall.ForcedStatus = forcedStatus
				}
			}
		} else if acalls := ac.agents[name]; acalls != nil {
			for _, a := range acalls {
				if override.url != "" {
					msg := fmt.Sprintf("Will use URL [%s] instead of [%s] for Agent [%s]", override.url, a.AgentCall.AgentURL, a.AgentCall.Name)
					log.Println(msg)
					ac.sendTaskStatusUpdate(a2aproto.TaskStateWorking, msg)
					a.AgentCall.AgentURL = override.url
				}
				if override.args != nil {
					msg := fmt.Sprintf("Will use Data %+v instead of %+v for Agent [%s]", override.args, a.AgentCall.Args, a.AgentCall.Name)
					log.Println(msg)
					ac.sendTaskStatusUpdate(a2aproto.TaskStateWorking, msg)
					a.AgentCall.Args = override.args
				}
				if override.remoteInput != "" {
					msg := fmt.Sprintf("Will use Message %s instead of %s for Agent [%s]", override.remoteInput, a.AgentCall.Message, a.AgentCall.Name)
					log.Println(msg)
					ac.sendTaskStatusUpdate(a2aproto.TaskStateWorking, msg)
					a.AgentCall.Message = override.remoteInput
				}
				if forcedStatus > 0 {
					a.AgentCall.ForcedStatus = forcedStatus
				}
			}
		}
	}
	if ac.agent.Config == nil || ac.agent.Config.Delegates == nil {
		return
	}
	for name, input := range inputs {
		agent := ac.agent.Config.Delegates.Agents[name]
		tool := ac.agent.Config.Delegates.Tools[name]
		if tool != nil {
			if tcalls := ac.tools[name]; tcalls != nil {
				for _, t := range tcalls {
					json, ok := util.JSONFromJSONText(input)
					if ok && !json.IsEmpty() {
						args := json.Object()
						msg := fmt.Sprintf("Will use Args %+v instead of %+v for Tool [%s]", args, t.ToolCall.Args, t.ToolCall.Tool)
						log.Println(msg)
						ac.sendTaskStatusUpdate(a2aproto.TaskStateWorking, msg)
						t.ToolCall.Args.UpdateFromInputArgs(args)
					}
				}
			}
		}
		if agent != nil {
			if acalls := ac.agents[name]; acalls != nil {
				for _, a := range acalls {
					msg := fmt.Sprintf("Will use Message %s instead of %s for Agent [%s]", input, a.AgentCall.Message, a.AgentCall.Name)
					log.Println(msg)
					ac.sendTaskStatusUpdate(a2aproto.TaskStateWorking, msg)
					a.AgentCall.Message = input
				}
			}
		}
	}
}

// extractJSONValues reads the overrides of delegates from the JSONs that the input has. The input is text that
// anybody can send, so the values are used only if they are of the type that they should be.
func extractJSONValues(jsons []map[string]any) map[string]*agentOverrides {
	overrides := map[string]*agentOverrides{}
	for _, json := range jsons {
		override := &agentOverrides{}
		if s, ok := json["tool"].(string); ok && s != "" {
			override.tool = s
			overrides[override.tool] = override
		}
		if s, ok := json["agent"].(string); ok && s != "" {
			override.agent = s
			overrides[override.agent] = override
		}
		if s, ok := json["url"].(string); ok {
			override.url = s
		}
		if s, ok := json["input"].(string); ok {
			override.remoteInput = s
		}
		if m, ok := json["args"].(map[string]any); ok {
			override.args = m
		}
	}
	return overrides
}

// detach copies the data to what has none of the objects that others go on to change. What is sent to the client is
// marshaled later, by the task manager, on the goroutine that serves the client, while the agent and its delegates keep
// changing the timeline and the maps that the data is made of.
func detach(data any) any {
	switch data.(type) {
	case nil, string, bool, int, int32, int64, float32, float64:
		return data
	}
	b, err := json.Marshal(data)
	if err != nil {
		return data
	}
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.UseNumber()
	var copied any
	if err := decoder.Decode(&copied); err != nil {
		return data
	}
	return copied
}

// sendData sends the data to the client under the key, as an artifact or as a task update.
func (ac *AgentContext) sendData(key string, data any) error {
	data = map[string]any{key: detach(data)}
	if ac.surfaceData {
		a := a2aproto.Artifact{
			ArtifactID:  uuid.New().String(),
			Name:        util.Ptr(key),
			Description: util.Ptr(""),
			Parts:       []a2aproto.Part{a2aproto.NewDataPart(data)},
		}
		if err := ac.addArtifact(a); err != nil {
			return err
		}
	} else {
		msg := fmt.Sprintf("'%s' Reported", key)
		m := a2aproto.NewMessage(a2aproto.MessageRoleAgent, []a2aproto.Part{a2aproto.NewTextPart(msg), a2aproto.NewDataPart(data)})
		if err := ac.updateTaskState(a2aproto.TaskStateWorking, &m); err != nil {
			log.Printf("Failed to notify client about [%s] with error: %s", msg, err.Error())
			return err
		}
	}
	return nil
}

// prepareAndSendUpdate sends the data if there is any, or else a text message as a task state update.
func (ac *AgentContext) prepareAndSendUpdate(msg string, data any, json bool, prefix, suffix string, finish bool) error {
	if data != nil {
		return ac.sendData(msg, data)
	} else {
		msg = fmt.Sprintf("%s[%s]: Agent [%s]: %s", prefix, time.Now().Format(time.RFC3339Nano), ac.agent.ID, msg)
		if suffix != "" {
			msg = fmt.Sprintf("%s%s", msg, suffix)
		}
		m := a2aproto.NewMessage(a2aproto.MessageRoleAgent, []a2aproto.Part{a2aproto.NewTextPart(msg)})
		state := a2aproto.TaskStateWorking
		if finish {
			state = a2aproto.TaskStateCompleted
		}
		if err := ac.updateTaskState(state, &m); err != nil {
			log.Printf("Failed to notify client about [%s] with error: %s", msg, err.Error())
			return err
		}
	}
	return nil
}

// notifyUpdate sends a progress update to the client, once the task is initialized.
func (ac *AgentContext) notifyUpdate(msg string, data any, json bool) error {
	if ac.task == nil || ac.task.handler == nil {
		return errors.New("Agent not initialized")
	}
	return ac.prepareAndSendUpdate(msg, data, json, "", "", false)
}

// notifyEndSession sends the final update with a success or failure marker, and the timeline if it is to be reported.
func (ac *AgentContext) notifyEndSession(msg string, data any, success bool) {
	if ac.task == nil || ac.task.handler == nil {
		return
	}
	prefix := "\u2705 "
	suffix := " \U0001F4AF "
	if !success {
		prefix = "\u274C "
		suffix = " \u274C "
	}
	if err := ac.prepareAndSendUpdate(msg, data, true, prefix, suffix, true); err != nil {
		log.Printf("Failed to notify client about [%s] with error: %s", msg, err.Error())
	}
	if ac.reportTimeline {
		ac.timeline.TYPE = ""
		if err := ac.sendData("Timeline", ac.timeline); err != nil {
			log.Printf("Failed to send timeline to client with error: %s", err.Error())
		}
	}
	if path, err := util.StoreFile(os.TempDir(), ac.agent.ID+".json", payload.ToJSONBytes(ac.timeline)); err == nil {
		log.Printf("Stored result at path: %s\n", path)
	}
}

// sendTaskStatusUpdate sends the message to the client as a timestamped task state update.
func (ac *AgentContext) sendTaskStatusUpdate(state a2aproto.TaskState, msg string) (err error) {
	if ac.task == nil || ac.task.handler == nil {
		return errors.New("Agent not initialized")
	}
	if msg != "" {
		msg = fmt.Sprintf("[%s]: Agent [%s]: %s", time.Now().Format(time.RFC3339Nano), ac.agent.ID, msg)
		m := a2aproto.NewMessage(a2aproto.MessageRoleAgent, []a2aproto.Part{a2aproto.NewTextPart(msg)})
		err = ac.updateTaskState(state, &m)
		if err != nil {
			return
		}
	}
	return
}

// endTask ends the timeline with the status, closes the subscriber and cleans up the task.
func (ac *AgentContext) endTask(success bool, msg string) {
	ac.lock.Lock()
	if len(ac.upstreamStatuses) > 0 {
		ac.rs.UpstreamStatuses = ac.upstreamStatuses
	}
	ac.lock.Unlock()
	a2aclient.UpdateTimeline(ac.timeline, func() {
		ac.timeline.EndTimeline(ac.label, msg, ac.forcedStatus, ac.upstreamStatuses, nil, success)
	})
	if ac.task.subscriber != nil {
		ac.task.subscriber.Close()
	}
	ac.cleanTask()
}

// waitBeforeNextStep waits for the delay, and cancels the task if its context is done first.
func (ac *AgentContext) waitBeforeNextStep() (time.Duration, error) {
	select {
	case <-ac.ctx.Done():
		log.Printf("Task %s cancelled during delay: %v", ac.task.taskID, ac.ctx.Err())
		ac.updateTaskState(a2aproto.TaskStateCanceled, nil)
		return 0, ac.ctx.Err()
	case delay := <-ac.delay.Block():
		return delay, nil
	}
}

// AddEvent adds an event to the timeline of the call.
func (ac *AgentContext) AddEvent(msg string) {
	if msg != "" {
		a2aclient.UpdateTimeline(ac.timeline, func() { ac.timeline.AddEvent(ac.label, msg) })
	}
}

// AddData adds the data under the label to the timeline of the call.
func (ac *AgentContext) AddData(label string, data any, json bool) {
	if data != nil {
		a2aclient.UpdateTimeline(ac.timeline, func() { ac.timeline.AddData(label, data, json) })
	}
}

// setErr records the error of the call.
func (ac *AgentContext) setErr(err error) {
	ac.lock.Lock()
	defer ac.lock.Unlock()
	ac.err = err
}

// getErr returns the error of the call.
func (ac *AgentContext) getErr() error {
	ac.lock.Lock()
	defer ac.lock.Unlock()
	return ac.err
}

// setAgentResults records the results of the called agent by its name.
func (ac *AgentContext) setAgentResults(name string, results map[string][]any) {
	ac.lock.Lock()
	defer ac.lock.Unlock()
	ac.agentResults[name] = results
}

// recordUpstream keeps what the call of a delegate found out about the upstream it called: the gotos that the call
// went through, the headers and the statuses that they responded with. The delegates can run in parallel, so what each
// reports is added to what the others did.
func (ac *AgentContext) recordUpstream(via, name string, remoteGotos map[string]bool, remoteHeaders map[string]any,
	requestHeaders, responseHeaders http.Header, statuses map[string]any, status int) {
	ac.lock.Lock()
	defer ac.lock.Unlock()
	for k, v := range remoteGotos {
		ac.remoteGotos[k] = v
	}
	for k, v := range remoteHeaders {
		ac.upstreamHeaders[k] = v
	}
	reported := map[string]any{}
	if existing, ok := ac.upstreamHeaders["UpstreamHeaders"].(map[string]any); ok {
		for k, v := range existing {
			reported[k] = v
		}
	}
	reported[fmt.Sprintf("%s (%s)", name, via)] = map[string]any{
		"RequestHeaders":  requestHeaders,
		"ResponseHeaders": responseHeaders,
	}
	ac.upstreamHeaders["UpstreamHeaders"] = reported
	if statuses != nil {
		for k, v := range statuses {
			ac.upstreamStatuses[k] = v
		}
	} else {
		ac.upstreamStatuses[name] = status
	}
	if status > 0 {
		// The request store and the timeline get the upstream statuses, and the timeline the status, when the task
		// ends. They are not written to from here: the delegates run in parallel, the calls that they make write to the
		// request store too, and the timeline is read by the events that they add.
		ac.forcedStatus = status
	}
}

// closeUpstreamProgress ends the progress of a call that was not made, as the call is what ends it.
func (dc *DelegateCallContext) closeUpstreamProgress() {
	if dc.upstreamProgress != nil {
		close(dc.upstreamProgress)
	}
}

// updateTaskState updates the state of the task, one caller at a time.
func (ac *AgentContext) updateTaskState(state a2aproto.TaskState, message *a2aproto.Message) error {
	ac.handlerLock.Lock()
	defer ac.handlerLock.Unlock()
	return ac.task.handler.UpdateTaskState(&ac.task.taskID, state, message)
}

// addArtifact adds the artifact to the task, one caller at a time.
func (ac *AgentContext) addArtifact(artifact a2aproto.Artifact) error {
	ac.handlerLock.Lock()
	defer ac.handlerLock.Unlock()
	return ac.task.handler.AddArtifact(&ac.task.taskID, artifact, false, false)
}

// cleanTask cleans up the task in the handler, one caller at a time.
func (ac *AgentContext) cleanTask() {
	ac.handlerLock.Lock()
	defer ac.handlerLock.Unlock()
	ac.task.handler.CleanTask(&ac.task.taskID)
}
