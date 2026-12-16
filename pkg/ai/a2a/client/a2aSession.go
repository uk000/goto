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

package a2aclient

import (
	"context"
	"errors"
	"fmt"
	"goto/pkg/constants"
	"goto/pkg/types"
	"goto/pkg/util"
	"goto/pkg/util/timeline"
	"io"
	"log"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	goa2aclient "trpc.group/trpc-go/trpc-a2a-go/client"
	a2aproto "trpc.group/trpc-go/trpc-a2a-go/protocol"
	goa2aserver "trpc.group/trpc-go/trpc-a2a-go/server"
)

type A2ASession struct {
	ctx              context.Context
	port             int
	callerId         string
	client           *A2AClient
	clientInfo       *timeline.GotoClientInfo
	Card             *goa2aserver.AgentCard
	url              string
	authority        string
	call             *AgentCall
	inInput          string
	outInput         string
	inHeaders        http.Header
	outHeaders       *types.Headers
	Result           *A2AResult
	callback         AgentResultsCallback
	localProgress    chan *types.Pair[string, any]
	upstreamProgress chan *types.Pair[string, any]
	inputParts       []a2aproto.Part
	timeline         *timeline.Timeline
	err              error
	// mu serializes what the concurrent requests of the session report (to the callback and to the progress channels),
	// since the callbacks and the consumers of the channels are not written for being called concurrently.
	mu sync.Mutex
	// readErrs has the error that ended the reading of the response body of a request (by request ID), if it wasn't the
	// end of the body. The client library only logs it, and then closes the stream of events as it does at the end.
	readErrs   map[string]error
	readErrsMu sync.Mutex
}

// bodyErrRecorder reports the error that ends the reading of a response body, when that isn't its end or a cancellation.
type bodyErrRecorder struct {
	io.ReadCloser
	record func(error)
}

// Read reads from the body, and reports the error that isn't the end of it.
func (b *bodyErrRecorder) Read(p []byte) (n int, err error) {
	n, err = b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		if !errors.Is(err, context.Canceled) {
			b.record(err)
		}
		// A read that fails is the last one. The response is completed here (its headers are stored, as they are at the
		// end of the body), and not later by the client library that closes the body after it has ended the stream of
		// events, when the caller has the call that is done reading what the response stored.
		b.ReadCloser.Close()
	}
	return
}

// recordReadErr remembers the error of reading the response of the request.
func (acs *A2ASession) recordReadErr(requestID string, err error) {
	acs.readErrsMu.Lock()
	defer acs.readErrsMu.Unlock()
	if acs.readErrs == nil {
		acs.readErrs = map[string]error{}
	}
	acs.readErrs[requestID] = err
}

// readErr gives the error of reading the response of the request, if there was one.
func (acs *A2ASession) readErr(requestID string) error {
	acs.readErrsMu.Lock()
	defer acs.readErrsMu.Unlock()
	return acs.readErrs[requestID]
}

// errCollector collects the errors of the requests that run concurrently, by request ID.
type errCollector struct {
	mu   sync.Mutex
	errs map[string]error
}

// add records the error of the request with the ID.
func (e *errCollector) add(id string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.errs == nil {
		e.errs = map[string]error{}
	}
	e.errs[id] = err
}

// all returns a copy of the collected errors by request ID, or nil if there are none.
func (e *errCollector) all() map[string]error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.errs) == 0 {
		return nil
	}
	return maps.Clone(e.errs)
}

// rsLock serializes the updates of the upstream statuses of request stores. A request store is shared by all the
// calls that are made on behalf of a request, and these run concurrently when the delegates of an agent are parallel.
var rsLock sync.Mutex

// requestPlan tells how many requests are made, how many of them run at the same time, and in how many rounds.
// A call without a count is a single request, and there are never more concurrent requests than requests.
func (acs *A2ASession) requestPlan() (requestCount, concurrent, rounds int) {
	requestCount = acs.call.RequestCount
	if requestCount <= 0 {
		requestCount = 1
	}
	concurrent = acs.call.Concurrent
	if concurrent <= 0 {
		concurrent = 1
	}
	if concurrent > requestCount {
		concurrent = requestCount
	}
	rounds = (requestCount + concurrent - 1) / concurrent
	return
}

// requestsInRound tells how many requests are made in the round (1 based). The last round has the rest.
func requestsInRound(round, requestCount, concurrent int) int {
	return min(concurrent, requestCount-(round-1)*concurrent)
}

var (
	re = regexp.MustCompile(`(?i)http status\s+(\d+)`)
)

// NewA2ASession creates a session for the call with a new client and timeline.
func NewA2ASession(ctx context.Context, port int, card *goa2aserver.AgentCard, call *AgentCall, inHeaders http.Header) *A2ASession {
	client := NewA2AClient(port, call.Name, call.H2, call.TLS, call.Authority, call.RequestTimeoutD)
	return newSession(client, ctx, client.port, client.ID, call.Authority, card, call, inHeaders, timeline.NewTimeline(port, call.Name, nil, nil, inHeaders, nil, nil, nil))
}

// NewA2ASessionWithTimeline creates a session for the call with a new client, that reports to the given timeline.
func NewA2ASessionWithTimeline(ctx context.Context, port int, card *goa2aserver.AgentCard, call *AgentCall, inHeaders http.Header, timeline *timeline.Timeline) *A2ASession {
	client := NewA2AClient(port, card.Name, call.H2, call.TLS, call.Authority, call.RequestTimeoutD)
	return newSession(client, ctx, client.port, client.ID, call.Authority, card, call, inHeaders, timeline)
}

// newSession creates a session of the client for the call, with a result that tracks it.
func newSession(ac *A2AClient, ctx context.Context, port int, callerId, authority string, card *goa2aserver.AgentCard, call *AgentCall, inHeaders http.Header, timeline *timeline.Timeline) *A2ASession {
	call.NonNil()
	return &A2ASession{
		client:     ac,
		ctx:        ctx,
		port:       port,
		callerId:   callerId,
		authority:  authority,
		Card:       card,
		call:       call,
		inHeaders:  inHeaders,
		outHeaders: call.Headers,
		timeline:   timeline,
		Result:     NewA2AResult(call.AgentURL, call, timeline),
	}
}

// Connect creates the underlying A2A client for the URL of the agent (of the call, else of the card), routing its HTTP requests through the session's Handle.
func (acs *A2ASession) Connect() error {
	acs.url = acs.call.AgentURL
	if acs.url == "" {
		acs.url = acs.Card.URL
	}
	acs.url = util.FixURL(acs.url, "/", false)
	c, err := goa2aclient.NewA2AClient(acs.url, goa2aclient.WithHTTPClient(acs.client.httpClient),
		goa2aclient.WithHTTPReqHandler(acs), goa2aclient.WithUserAgent(acs.callerId))
	if !util.IsNil(err) {
		return err
	}
	acs.client.client = c
	return nil
}

// CallAgent sends the input and data to the agent, streaming or not as its card says, and returns an AgentError of the failed requests with the HTTP status found in it.
func (acs *A2ASession) CallAgent(input string, inputData map[string]any, callback AgentResultsCallback, localProgress, upstreamProgress chan *types.Pair[string, any]) (err *AgentError) {
	if input == "" {
		input = acs.call.Message
	}
	if len(inputData) == 0 {
		inputData = acs.call.Args
	}
	// The input data is the one of the caller, which may be used by calls that run concurrently, so it is not changed.
	inputData = maps.Clone(inputData)
	if inputData == nil {
		inputData = map[string]any{}
	}
	inputData["resultOnly"] = acs.call.ResultOnly
	if input == "" {
		input = acs.call.Message
	}
	inputParts := buildInputParts(input, inputData)
	acs.configure(callback, localProgress, upstreamProgress, inputParts)
	var errs map[string]error
	if acs.Card.Capabilities.Streaming != nil && *acs.Card.Capabilities.Streaming {
		errs = acs.InvokeStream()
	} else {
		errs = acs.InvokeUnary()
	}
	if len(errs) > 0 {
		if len(errs) == 1 {
			for _, e := range errs {
				err = &AgentError{error: e}
			}
		} else {
			err = &AgentError{error: errors.New(util.ToJSONText(errs))}
		}
		match := re.FindStringSubmatch(err.Error())
		if len(match) > 1 {
			if s, e := strconv.Atoi(match[1]); e == nil {
				err.StatusCode = s
			}
		}
	}
	acs.Result.markRemoteGotos()
	return
}

// configure sets what the requests of the session report to: the callback, the progress channels and the input parts.
func (acs *A2ASession) configure(callback AgentResultsCallback, localProgress, upstreamProgress chan *types.Pair[string, any], inputParts []a2aproto.Part) {
	acs.callback = callback
	acs.localProgress = localProgress
	acs.upstreamProgress = upstreamProgress
	acs.inputParts = inputParts
	UpdateTimeline(acs.timeline, func() { acs.timeline.SetStreamPreferred(localProgress) })
}

// InvokeUnary sends the planned requests in rounds of concurrent unary calls, and returns the errors by request ID.
func (acs *A2ASession) InvokeUnary() map[string]error {
	requestCount, concurrent, rounds := acs.requestPlan()
	acs.sendLocalProgress(acs.callerId, fmt.Sprintf("[%s] Will send %d requests in %d rounds with concurrency %d to agent %s\n", acs.callerId, requestCount, rounds, concurrent, acs.call.AgentURL))
	errs := &errCollector{}
	acs.reportInitiateCall()
	callAgent := func(requestID string, wg *sync.WaitGroup) {
		defer wg.Done()
		cr := acs.Result.getOrAddCall(requestID)
		cr.ClientInfo = acs.clientInfo
		ctx := context.WithValue(acs.ctx, constants.HeaderGotoA2ARequestID, requestID)
		result, err := acs.client.client.SendMessage(ctx, a2aproto.SendMessageParams{
			Message: a2aproto.NewMessage(a2aproto.MessageRoleUser, acs.inputParts),
		})
		if !util.IsNil(err) {
			errs.add(requestID, err)
		} else {
			acs.processResponse(requestID, result, cr)
		}
	}
	for i := 1; i <= rounds; i++ {
		wg := &sync.WaitGroup{}
		for j := 1; j <= requestsInRound(i, requestCount, concurrent); j++ {
			wg.Add(1)
			requestID := fmt.Sprintf("[%s @ %s] [Request# %d.%d]", acs.call.Name, acs.url, i, j)
			go callAgent(requestID, wg)
		}
		wg.Wait()
	}
	if acs.upstreamProgress != nil {
		close(acs.upstreamProgress)
	}
	return errs.all()
}

// InvokeStream sends the planned requests in rounds as streaming calls, applying the initial and the per-round delays, and returns the errors by request ID.
func (acs *A2ASession) InvokeStream() map[string]error {
	requestCount, concurrent, rounds := acs.requestPlan()
	acs.sendLocalProgress(acs.callerId, fmt.Sprintf("A2A Client [%s]: Will send %d requests in %d rounds with concurrency %d to agent %s\n", acs.callerId, requestCount, rounds, concurrent, acs.call.AgentURL))
	acs.reportInitiateCall()
	initialDelay := types.ParseDelay(acs.call.InitialDelay)
	delay := types.ParseDelay(acs.call.RequestDelay)
	if initialDelay != nil && initialDelay.IsNonZero() {
		initialDelay.ComputeAndApply(func(d time.Duration) {
			log.Printf("A2A Client [%s]: Applying initial delay of %s before proceesing with A2A requests", acs.callerId, d)
		})
	}
	errs := &errCollector{}
	for i := 1; i <= rounds; i++ {
		wg := &sync.WaitGroup{}
		for j := 1; j <= requestsInRound(i, requestCount, concurrent); j++ {
			wg.Add(1)
			requestID := fmt.Sprintf("[%s @ %s] [Request# %d.%d]", acs.call.Name, acs.url, i, j)
			cr := acs.Result.getOrAddCall(requestID)
			cr.ClientInfo = acs.clientInfo
			ctx := context.WithValue(acs.ctx, constants.HeaderGotoA2ARequestID, requestID)
			eventChan, err := acs.client.client.StreamMessage(ctx, a2aproto.SendMessageParams{
				Message: a2aproto.NewMessage(a2aproto.MessageRoleUser, acs.inputParts),
			})
			if !util.IsNil(err) {
				errs.add(requestID, err)
				wg.Done()
				continue
			}
			go acs.processStreamResponse(requestID, eventChan, cr, errs, wg)
		}
		wg.Wait()
		if (rounds-i) > 0 && delay != nil && delay.IsNonZero() {
			delay.ComputeAndApply(func(d time.Duration) {
				log.Printf("A2A Client [%s]: Delaying by %s before proceesing with next round of A2A requests", acs.callerId, d)
			})
		}
	}
	if acs.upstreamProgress != nil {
		close(acs.upstreamProgress)
	}
	return errs.all()
}

// Handle sends the HTTP request of the A2A client, tagged with the goto request headers, and records the request and response headers and statuses on the result.
func (acs *A2ASession) Handle(ctx context.Context, client *http.Client, req *http.Request) (*http.Response, error) {
	var err error
	var resp *http.Response
	defer func() {
		if !util.IsNil(err) && resp != nil {
			resp.Body.Close()
		}
	}()
	if client == nil {
		return nil, fmt.Errorf("a2aClient.httpRequestHandler: http client is nil")
	}
	requestID := ""
	agent := ""
	if v := req.Context().Value(constants.HeaderGotoA2ARequestID); v != nil {
		if s, ok := v.(string); ok {
			requestID = s
			req.Header.Add(constants.HeaderGotoA2ARequestID, requestID)
			req.Header.Add(constants.HeaderGotoA2AServer, acs.url)
			req.Header.Add(constants.HeaderGotoA2AAgent, acs.Card.Name)
			agent = acs.Card.Name
		}
	}
	acs.updateRequestHeaders(req, agent)
	acs.Result.storeHeaders(requestID, req.Header, nil, 0)
	// The client info is reported with the timeline that it is in, which is shared with the results of other calls.
	UpdateTimeline(acs.timeline, func() { acs.clientInfo.StoreHeaders(req.Header) })
	resp, err = client.Do(req)
	if resp != nil {
		rs := util.GetRequestStore(req)
		resp.Body = util.NewResponseTracker(resp, func(h http.Header) {
			upstreamStatuses := util.GetUpstreamStatuses(h)
			acs.updateResponseHeaders(h, agent)
			acs.Result.storeHeaders(requestID, req.Header, resp.Header, resp.StatusCode)
			acs.Result.recordUpstreamStatuses(rs, upstreamStatuses)
		})
		// What reads the body is the client library, which doesn't tell how a stream of events that it reads ended.
		resp.Body = &bodyErrRecorder{ReadCloser: resp.Body, record: func(err error) { acs.recordReadErr(requestID, err) }}
	}
	if !util.IsNil(err) {
		return nil, fmt.Errorf("a2aClient.httpRequestHandler: http request failed: %w", err)
	}

	return resp, nil
}

// updateRequestHeaders applies the configured and the forwarded headers to the outbound request.
func (acs *A2ASession) updateRequestHeaders(r *http.Request, agent string) {
	if acs.outHeaders.Request != nil {
		acs.outHeaders.Request.UpdateHeaders(r.Header)
		types.ForwardHeaders(acs.inHeaders, r.Header, slices.Values(acs.outHeaders.Request.Forward))
	}
	if len(r.Header["Host"]) > 0 {
		r.Host = r.Header["Host"][0]
	}
	log.Printf("---------- Outbound request headers from A2A client [%s] for Agent Call to Agent [%s] at URL [%s] ------------\n", acs.callerId, agent, acs.url)
	log.Println(util.ToJSONText(r.Header))
}

// updateResponseHeaders applies the configured headers to the response, and records the gotos that it was routed through.
func (acs *A2ASession) updateResponseHeaders(headers http.Header, agent string) {
	if headers != nil {
		if acs.outHeaders.Response != nil {
			acs.outHeaders.Response.UpdateHeaders(headers)
		}
		acs.Result.addRemoteGotos(headers[constants.HeaderViaGoto]...)
		log.Printf("---------- Response headers received by A2A client [%s] for Agent Call to Agent [%s] from URL [%s] ------------\n", acs.callerId, agent, acs.url)
		log.Println(util.ToJSONText(headers))
	}
}

// buildInputParts builds the parts of the input message from the text and the data.
func buildInputParts(text string, data any) []a2aproto.Part {
	parts := []a2aproto.Part{}
	if text != "" {
		parts = append(parts, a2aproto.NewTextPart(text))
	}
	if data != nil {
		parts = append(parts, a2aproto.NewDataPart(data))
	}
	return parts
}

// setPushConfig sets the URL that the agent pushes the notifications of the task to.
func (acs *A2ASession) setPushConfig(taskID, url string) error {
	pushConfig := a2aproto.PushNotificationConfig{
		URL: url,
	}
	taskPushConfig := a2aproto.TaskPushNotificationConfig{
		TaskID:                 taskID,
		PushNotificationConfig: pushConfig,
	}
	result, err := acs.client.client.SetPushNotification(acs.ctx, taskPushConfig)
	if !util.IsNil(err) {
		return err
	}
	log.Printf("Push notification config set successfully: %+v\n", result)
	return nil
}

// processStreamResponse processes the events of a stream until it closes or the context ends, recording the error of the latter.
func (acs *A2ASession) processStreamResponse(id string, eventChan <-chan a2aproto.StreamingMessageEvent, cr *A2ACallResult, e *errCollector, wg *sync.WaitGroup) {
	defer wg.Done()
	for {
		select {
		case <-acs.ctx.Done():
			msg := fmt.Sprintf("ERROR: Context timeout or cancellation while waiting for stream events: %v", acs.ctx.Err())
			e.add(id, errors.New(msg))
			log.Println(msg)
			return
		case event, ok := <-eventChan:
			if !ok {
				log.Println("Stream channel closed.")
				if acs.ctx.Err() != nil {
					msg := fmt.Sprintf("Context error after stream close: %v", acs.ctx.Err())
					e.add(id, errors.New(msg))
				} else if err := acs.readErr(id); err != nil {
					// The stream was cut short (by the timeout of the request, or a failing connection), which is not
					// the end of it that the agent sent.
					msg := fmt.Sprintf("ERROR: Stream ended before it was completed: %v", err)
					e.add(id, errors.New(msg))
					log.Println(msg)
				}
				return
			}
			acs.processEventResult(id, &event, cr)
		}
	}
}

// processResponse processes the message or task that a unary call returned.
func (acs *A2ASession) processResponse(id string, result *a2aproto.MessageResult, cr *A2ACallResult) {
	switch r := result.Result.(type) {
	case *a2aproto.Message:
		acs.processParts(id, r.Parts, cr)
	case *a2aproto.Task:
		acs.sendResponse(id, fmt.Sprintf("Task %s State: %s @ %s\n", r.ID, r.Status.State, r.Status.Timestamp), nil, cr)
		if r.Status.Message != nil {
			acs.processParts(id, r.Status.Message.Parts, cr)
		}
	default:
		acs.sendResponse(id, fmt.Sprintf("Task %s Received unknown message type: %T\n", r.GetKind(), r), r, cr)
	}
}

// processEventResult processes an event of a stream (message, task, status or artifact), reporting its progress and recording a failed task and the remote timeline.
func (acs *A2ASession) processEventResult(id string, event *a2aproto.StreamingMessageEvent, cr *A2ACallResult) {
	switch e := event.Result.(type) {
	case *a2aproto.Message:
		acs.processParts(id, e.Parts, cr)
	case *a2aproto.Task:
		acs.sendResponse(id, fmt.Sprintf("Task %s State: %s @ %s\n", e.ID, e.Status.State, e.Status.Timestamp), nil, cr)
		if e.Status.Message != nil {
			acs.processParts(id, e.Status.Message.Parts, cr)
		}
	case *a2aproto.TaskStatusUpdateEvent:
		if e.Status.Message != nil {
			acs.processParts(id, e.Status.Message.Parts, cr)
		}
		msg := fmt.Sprintf("Agent: %s, Timestamp: %s\n", acs.callerId, e.Status.Timestamp)
		msg2 := ""
		if e.Status.State == a2aproto.TaskStateInputRequired {
			msg2 = ", [Additional input required]"
		} else if e.Final {
			msg2 = fmt.Sprintf(", Final status received: %s", e.Status.State)
			switch e.Status.State {
			case a2aproto.TaskStateCompleted:
				msg2 = " [Task completed successfully] \U0001F4AF"
			case a2aproto.TaskStateFailed:
				msg2 = " [Task failed] \u274C"
				acs.err = errors.New(msg + msg2)
			case a2aproto.TaskStateCanceled:
				msg2 = " [Task was canceled] \u2716"
			}
		}
		if msg2 != "" {
			acs.sendResponse(id, msg+msg2, nil, cr)
		}
	case *a2aproto.TaskArtifactUpdateEvent:
		if e.Artifact.Name != nil && strings.EqualFold(*e.Artifact.Name, "Timeline") && len(e.Artifact.Parts) > 0 {
			if dp, ok := e.Artifact.Parts[0].(*a2aproto.DataPart); ok {
				cr.storeRemoteTimeline(dp.Data)
			}
		}
		acs.processParts(id, e.Artifact.Parts, cr)
	default:
		acs.sendResponse(id, fmt.Sprintf("Task %s Received unknown event type: %T\n", e.GetKind(), event.Result), event.Result, cr)
	}
}

// processParts reports each part of a message by its type, as text or as data.
func (acs *A2ASession) processParts(id string, parts []a2aproto.Part, cr *A2ACallResult) {
	for _, p := range parts {
		var part any = p
		switch p := part.(type) {
		case *a2aproto.TextPart:
			acs.sendResponse(id, p.Text, nil, cr)
		case a2aproto.TextPart:
			acs.sendResponse(id, p.Text, nil, cr)
		case *a2aproto.DataPart:
			acs.sendResponse(id, "", p.Data, cr)
		case map[string]interface{}:
			textHandled := false
			if typeStr, ok := p["type"].(string); ok && typeStr == "text" {
				if text, ok := p["text"].(string); ok {
					acs.sendResponse(id, text, nil, cr)
					textHandled = true
				}
			}
			if !textHandled {
				acs.sendResponse(id, "", p, cr)
			}
		default:
			acs.sendResponse(id, "", p, cr)
		}
	}
}

// sendLocalProgress sends the text to the local progress channel, if there is one.
func (acs *A2ASession) sendLocalProgress(id, text string) {
	if text != "" && acs.localProgress != nil {
		acs.localProgress <- types.NewPair[string, any](id, text)
	}
}

// sendResponse records a response on the call result as content, data, headers, result or timeline, and reports it to the callback and the upstream progress channel.
func (acs *A2ASession) sendResponse(id, text string, data any, cr *A2ACallResult) {
	dataKey := text
	if dataKey == "" {
		if m, ok := data.(map[string]any); ok {
			for k := range m {
				dataKey = fmt.Sprintf("%s: %s", id, k)
				break
			}
		}
	}
	if data != nil {
		result, headers := timeline.CheckAndGetResultOrHeaders(data)
		if strings.Contains(dataKey, "Result") || result != nil {
			cr.RemoteResult = result
			data = result
		} else if strings.Contains(dataKey, "headers") || strings.Contains(dataKey, "Headers") || headers != nil {
			cr.RemoteHeaders = headers
			cr.parent.setLastRemoteHeaders(headers)
			data = headers
			// dataKey = "UpstreamHeaders"
			acs.Result.addRemoteGotosFromUpstreamHeaders(headers)
		} else {
			t := timeline.CheckAndGetTimeline(data)
			if strings.Contains(dataKey, "Timeline") || t != nil {
				cr.RemoteTimeline = t
				data = t
			}
		}
		cr.Data[dataKey] = data
	} else if text != "" {
		cr.Content = append(cr.Content, text)
	}
	// The requests of a session run concurrently, and report to the same callback and channel.
	acs.mu.Lock()
	defer acs.mu.Unlock()
	if acs.callback != nil {
		if data != nil {
			acs.callback(id, dataKey, data)
		} else {
			acs.callback(id, text, nil)
		}
	}
	if acs.upstreamProgress != nil {
		if text != "" {
			acs.upstreamProgress <- types.NewPair[string, any](fmt.Sprintf("%s[%s]", id, text), data)
		} else if data != nil {
			acs.upstreamProgress <- types.NewPair(dataKey, data)
		}
	}
}

// reportInitiateCall builds the client info of the call and adds the event of initiating it to the timeline.
func (as *A2ASession) reportInitiateCall() {
	msg := fmt.Sprintf("%s [%s] Initiating Agent Call [%s] on URL [%s], Request Count [%d], Concurrent [%d]",
		as.callerId, as.client.ID, as.call.Name, as.call.AgentURL, as.call.RequestCount, as.call.Concurrent)
	as.clientInfo = timeline.BuildGotoClientInfo(as.port, as.callerId, as.call.Name, as.call.AgentURL, as.call.CardURL, as.inHeaders, nil,
		nil, nil, as.call.RequestCount, as.call.Concurrent, map[string]any{
			"Agent-Call": as.call,
		})
	UpdateTimeline(as.timeline, func() { as.timeline.AddEventWithClient(as.callerId, msg, as.clientInfo) })
}
