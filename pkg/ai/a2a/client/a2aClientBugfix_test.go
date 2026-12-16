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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"goto/pkg/util"

	a2aproto "trpc.group/trpc-go/trpc-a2a-go/protocol"
	"trpc.group/trpc-go/trpc-a2a-go/taskmanager"
)

// A payload that has no call in it (null) used to leave the call nil, and the API crashed with it. It is a bad request,
// as every other payload that can't be used is.
func TestAPICallAgentWithoutACallInThePayload(t *testing.T) {
	for _, target := range []string{"/a2a/client/call", "/a2a/client/call/result", "/a2a/client/call/stream", "/a2a/client/agent/x/call"} {
		for _, body := range []string{"null", " null\n", "~"} {
			t.Run(target+" "+strings.TrimSpace(body), func(t *testing.T) {
				rr := serveAPI(t, "POST", target, body)
				if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "Failed to parse payload") {
					t.Errorf("response = %d %q, want a bad request", rr.Code, rr.Body.String())
				}
			})
		}
	}
}

// A payload that is empty doesn't crash the API either: the call it makes has nothing to call, which is not found.
func TestAPICallAgentWithAnEmptyPayload(t *testing.T) {
	for _, target := range []string{"/a2a/client/call", "/a2a/client/call/stream"} {
		t.Run(target, func(t *testing.T) {
			rr := serveAPI(t, "POST", target, "")
			if rr.Code != http.StatusBadRequest && rr.Code != http.StatusBadGateway {
				t.Errorf("response = %d %q, want a bad request or a call without a response", rr.Code, rr.Body.String())
			}
		})
	}
}

// The messages that the API collects are the ones of the request that they came in, not the ones of all the requests
// so far: with several requests, the entry of the latter ones used to list the messages of the former ones.
func TestStreamAgentResponseKeepsMessagesOfEachRequest(t *testing.T) {
	setup(t)
	output := map[string]map[string]any{}
	req := httptest.NewRequest("POST", "/x", nil)
	_, req, _ = util.WithRequestStore(req, nil)
	cb := streamAgentResponse("agent", false, output, httptest.NewRecorder(), req)
	cb("r1", "a1", nil)
	cb("r2", "b1", nil)
	cb("r1", "a2", nil)
	cb("r3", "c1", nil)
	cb("r2", "b2", nil)
	want := map[string][]string{"r1": {"a1", "a2"}, "r2": {"b1", "b2"}, "r3": {"c1"}}
	for id, messages := range want {
		got, _ := output[id]["messages"].([]string)
		if strings.Join(got, ",") != strings.Join(messages, ",") {
			t.Errorf("messages of %s = %v, want %v", id, got, messages)
		}
	}
}

// With a count of requests, each of the entries of the API has what its own request got.
func TestAPICallAgentWithSeveralRequests(t *testing.T) {
	u := newUpstream(t, "api-many", false, echoProcessor)
	body := callBody(map[string]any{"name": "api-many", "cardURL": u.URL, "message": "hi", "requestCount": 3, "concurrent": 1})
	rr := serveAPI(t, "POST", "/a2a/client/call", body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	out := decodeObject(t, rr)
	entries := 0
	for id, v := range out {
		entry, ok := v.(map[string]any)
		if !ok || id == "headers" {
			continue
		}
		entries++
		if messages, _ := entry["messages"].([]any); len(messages) != 1 {
			t.Errorf("entry %s has %d messages, want 1: %v", id, len(messages), entry)
		}
	}
	if entries != 3 {
		t.Errorf("the output has %d entries, want one for each of the 3 requests: %s", entries, rr.Body.String())
	}
}

// stallingStreamProcessor sends the update, and then leaves the stream open without sending anything, until the client
// goes away.
func stallingStreamProcessor(update string) processorFunc {
	return func(ctx context.Context, msg a2aproto.Message, opts taskmanager.ProcessOptions, h taskmanager.TaskHandler) (*taskmanager.MessageProcessingResult, error) {
		taskID, err := h.BuildTask(nil, nil)
		if err != nil {
			return nil, err
		}
		sub, err := h.SubscribeTask(&taskID)
		if err != nil {
			return nil, err
		}
		go func() {
			m := a2aproto.NewMessage(a2aproto.MessageRoleAgent, []a2aproto.Part{a2aproto.NewTextPart(update)})
			_ = h.UpdateTaskState(&taskID, a2aproto.TaskStateWorking, &m)
			<-ctx.Done()
			sub.Close()
			_ = h.CleanTask(&taskID)
		}()
		return &taskmanager.MessageProcessingResult{StreamingEvents: sub}, nil
	}
}

// A stream that is cut short by the timeout of the request is a failed call that has what was received so far, and not
// one that went fine: the client library only logs the error of reading the stream, and ends the stream of events as it
// does when it is done.
func TestCallOfAStreamThatTimesOutFails(t *testing.T) {
	u := newUpstream(t, "stall", true, stallingStreamProcessor("first update"))
	call := u.call("stall", "go")
	call.RequestTimeout = "500ms"
	call.Prepare()
	var c collector
	started := time.Now()
	result, err := CallAgent(ctxWithTimeout(t), 1, call, c.callback(), nil)
	if err == nil {
		t.Fatalf("CallAgent of a stream that timed out succeeded: %+v", result)
	}
	if !strings.Contains(err.Error(), "Stream ended before it was completed") {
		t.Errorf("error = %q, want it to tell that the stream was cut short", err.Error())
	}
	if time.Since(started) > 10*time.Second {
		t.Errorf("the call took %s, it is not bound by the timeout", time.Since(started))
	}
	if !c.hasText("first update") {
		t.Errorf("texts = %q, want what was received before the timeout", c.texts())
	}
}

// A stream that completes is not cut short, nor is one that the client ends by its context.
func TestCallOfAStreamThatCompletesHasNoError(t *testing.T) {
	u := newUpstream(t, "complete", true, streamProcessor("one", "two"))
	call := u.call("complete", "go")
	call.RequestTimeout = "30s"
	call.Prepare()
	if _, err := CallAgent(ctxWithTimeout(t), 1, call, nil, nil); err != nil {
		t.Errorf("CallAgent failed: %v", err)
	}
}

// The API tells that a stream failed: with a status when no chunk was sent yet, and always in the last object of the
// stream (the status of the response is sent with the first chunk).
func TestAPICallAgentStreamThatTimesOut(t *testing.T) {
	u := newUpstream(t, "api-stall", true, stallingStreamProcessor("first update"))
	body := callBody(map[string]any{"name": "api-stall", "cardURL": u.URL, "message": "go", "requestTimeout": "500ms"})
	rr := serveAPI(t, "POST", "/a2a/client/call/stream", body)
	out := rr.Body.String()
	if !strings.Contains(out, "first update") {
		t.Errorf("response = %s, want what was streamed before the timeout", out)
	}
	if !strings.Contains(out, `"error"`) || !strings.Contains(out, "Stream ended before it was completed") {
		t.Errorf("response = %s, want the last object to tell that the stream failed", out)
	}

	// The call that collects the output is answered with a failure, as any call without an answer is.
	rr = serveAPI(t, "POST", "/a2a/client/call", body)
	if rr.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502 for a stream that was cut short: %s", rr.Code, rr.Body.String())
	}
}
