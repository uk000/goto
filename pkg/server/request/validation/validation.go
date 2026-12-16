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

package validation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"goto/pkg/memory"
	"goto/pkg/server/middleware"
	"goto/pkg/util"
	"goto/pkg/util/payload"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gorilla/mux"
)

var (
	Middleware = middleware.NewMiddleware("validation", setRoutes, middlewareFunc)
	// validationsByPort has the validations of each port in the order that they were added in. The list of a port is
	// never changed once it is set, it is replaced, so that a request can go through it without holding the lock.
	validationsByPort = map[int][]*payload.Validation{}
	validationsLock   sync.RWMutex
	contextCounter    atomic.Uint64
)

// setRoutes registers the /validation routes for configuring the validations and the captures of requests.
func setRoutes(r *mux.Router) {
	validateRouter := util.PathRouter(r, "/validation")
	util.AddRoute(validateRouter, "/add", addValidation, "POST", "PUT")
	util.AddRoute(validateRouter, "/clear", clearValidations, "POST", "PUT")
	util.AddRoute(validateRouter, "", getValidations, "GET")
}

// readValidations reads the body of the request as one validation, or as a list of them, in JSON or YAML.
func readValidations(body []byte) ([]*payload.Validation, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, fmt.Errorf("missing validation")
	}
	var list []*payload.Validation
	if err := payload.ReadJsonOrYamlPayloadFromBytes(body, &list); err == nil && len(list) > 0 {
		return list, nil
	}
	v := &payload.Validation{}
	if err := payload.ReadJsonOrYamlPayloadFromBytes(body, v); err != nil {
		return nil, err
	}
	return []*payload.Validation{v}, nil
}

// addValidation adds the validations of the body (a validation, or a list of them, in JSON or YAML) to the ones of the
// request's port. None is added unless all of them are valid.
func addValidation(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	msg := ""
	body, err := io.ReadAll(r.Body)
	var list []*payload.Validation
	if err == nil {
		list, err = readValidations(body)
	}
	if err == nil {
		err = AddValidations(port, list)
	}
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		msg = "Invalid validation: " + err.Error()
	} else {
		msg = fmt.Sprintf("Added [%d] validations to port [%d]", len(list), port)
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// AddValidations prepares the validations and adds them, after the ones that the port has. None is added unless all of
// them are valid, and an error tells which one is not. It is what the API and the startup configs add validations with.
func AddValidations(port int, list []*payload.Validation) error {
	for i, v := range list {
		if v == nil {
			return fmt.Errorf("validation %d is null", i+1)
		}
		if err := initValidation(v); err != nil {
			return fmt.Errorf("validation %d: %s", i+1, err.Error())
		}
	}
	validationsLock.Lock()
	defer validationsLock.Unlock()
	validationsByPort[port] = append(append([]*payload.Validation{}, validationsByPort[port]...), list...)
	return nil
}

// RemoveValidations removes the given validations (the ones that were added, and not equal ones) from the port, and leaves
// the others, such as those that were added in another way.
func RemoveValidations(port int, list []*payload.Validation) {
	if len(list) == 0 {
		return
	}
	remove := make(map[*payload.Validation]bool, len(list))
	for _, v := range list {
		remove[v] = true
	}
	validationsLock.Lock()
	defer validationsLock.Unlock()
	kept := make([]*payload.Validation, 0, len(validationsByPort[port]))
	for _, v := range validationsByPort[port] {
		if !remove[v] {
			kept = append(kept, v)
		}
	}
	if len(kept) == 0 {
		delete(validationsByPort, port)
	} else {
		validationsByPort[port] = kept
	}
}

// ClearAllValidations removes all the validations of the port.
func ClearAllValidations(port int) {
	validationsLock.Lock()
	defer validationsLock.Unlock()
	delete(validationsByPort, port)
}

// initValidation prepares the validation. Its URI is matched without registering a route for it, as a route would answer
// the requests for the URI before the traffic middlewares get to them.
func initValidation(v *payload.Validation) error {
	if v.Validate == nil && v.Capture == nil && v.ValidResponse == nil && v.InvalidResponse == nil {
		return fmt.Errorf("nothing to validate, capture or respond with")
	}
	return v.Init(nil)
}

// clearValidations removes all the validations of the request's port.
func clearValidations(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	ClearAllValidations(port)
	msg := fmt.Sprintf("Cleared validations of port [%d]", port)
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// getValidations reports the validations of the request's port.
func getValidations(w http.ResponseWriter, r *http.Request) {
	list := GetPortValidations(util.GetRequestOrListenerPortNum(r))
	if list == nil {
		list = []*payload.Validation{}
	}
	payload.WriteJsonPayload(w, list)
}

// GetPortValidations returns the validations of the port, in the order that they are applied. The list must not be changed.
func GetPortValidations(port int) []*payload.Validation {
	validationsLock.RLock()
	defer validationsLock.RUnlock()
	return validationsByPort[port]
}

// middlewareFunc applies the validations of the port to the requests that are traffic. The request goes on to next unless
// a validation that matches it responds to it.
func middlewareFunc(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !util.GetRequestStore(r).IsKnownNonTraffic {
			if validations := GetPortValidations(util.GetRequestOrListenerPortNum(r)); len(validations) > 0 {
				if applyValidations(w, r, validations) {
					return
				}
			}
		}
		if next != nil {
			next.ServeHTTP(w, r)
		}
	})
}

// applyValidations goes through the validations in order, for those that match the request: it captures the values of
// the request that they want, and validates it. A validation that has a response for the outcome responds with it
// and ends the validations, and a request that is not valid gets a response even if the validation has none for it (status
// 400). It tells if a response was sent.
func applyValidations(w http.ResponseWriter, r *http.Request, validations []*payload.Validation) bool {
	query := r.URL.Query()
	body, bodyRead := "", false
	// The body is read when a validation looks at it, and no more than once. It is given back to be read from the start by
	// the handlers that come after.
	bodyOf := func() string {
		if !bodyRead {
			body, bodyRead = readBody(r), true
		}
		return body
	}
	for i, v := range validations {
		if !v.Matches(r.RequestURI, r.Header, query, bodyOf) {
			continue
		}
		valid, failures := v.Check(r.Header, bodyOf)
		if v.Capture != nil || !valid {
			storeToMemory(r, v, i+1, query, bodyOf, failures)
		}
		if valid {
			if v.ValidResponse != nil {
				util.AddLogMessage(fmt.Sprintf("Request [%s] is valid, responding with the configured valid response", r.RequestURI), r)
				v.ValidResponse.Send(w, http.StatusOK)
				return true
			}
			continue
		}
		reason := payload.ValidationFailureReasons(failures)
		if v.InvalidResponse != nil {
			util.AddLogMessage(fmt.Sprintf("Request [%s] is not valid: %s. Responding with the configured invalid response", r.RequestURI, reason), r)
			v.InvalidResponse.Send(w, http.StatusBadRequest)
		} else {
			util.AddLogMessage(fmt.Sprintf("Request [%s] is not valid: %s", r.RequestURI, reason), r)
			payload.SendValidationFailures(w, http.StatusBadRequest, i+1, failures)
		}
		return true
	}
	return false
}

// The items that the context of a request that is not valid has, besides the values that were captured from it.
const (
	// MemoryKeyInvalidPayload is the payload (body) of the request, cut at MaxStoredPayloadSize.
	MemoryKeyInvalidPayload = "invalid.payload"
	// MemoryKeyInvalidReason is why the request is not valid: the reasons of all the conditions that it failed.
	MemoryKeyInvalidReason = "invalid.reason"
	// MemoryKeyInvalidFailures is the conditions that the request failed, as a JSON list with the details of each.
	MemoryKeyInvalidFailures = "invalid.failures"
	// MemoryKeyInvalidRequest is the method and the URI of the request.
	MemoryKeyInvalidRequest = "invalid.request"
	// MemoryKeyInvalidValidation is the position (from 1) of the validation among those of the port that failed it.
	MemoryKeyInvalidValidation = "invalid.validation"

	// MaxStoredPayloadSize is the most that is kept of the payload of a request that is not valid: what is more is cut, so
	// that a request that is large doesn't take as much of the memory.
	MaxStoredPayloadSize = 64 * 1024
)

// storeToMemory stores in a context of the memory of the port what the validation captures from the request, and, if the
// request is not valid, its payload and why it is not valid, so that they can be looked at afterwards. The context is
// new for each request, and named by the number of it and the time. Nothing is stored (and no context is created) if
// the request is valid and nothing was captured from it.
func storeToMemory(r *http.Request, v *payload.Validation, position int, query url.Values, bodyOf func() string, failures []*payload.ValidationFailure) {
	items := map[string]string{}
	captured := 0
	if v.Capture != nil {
		for k, val := range v.Capture.Capture(v.Match, r.RequestURI, r.Header, query, bodyOf) {
			items[k] = val
			captured++
		}
	}
	if len(failures) > 0 {
		items[MemoryKeyInvalidPayload] = storedPayload(bodyOf())
		items[MemoryKeyInvalidReason] = payload.ValidationFailureReasons(failures)
		if failuresJSON, err := json.Marshal(failures); err == nil {
			items[MemoryKeyInvalidFailures] = string(failuresJSON)
		}
		items[MemoryKeyInvalidRequest] = r.Method + " " + r.RequestURI
		items[MemoryKeyInvalidValidation] = strconv.Itoa(position)
	}
	if len(items) == 0 {
		return
	}
	port := util.GetRequestOrListenerPortNum(r)
	ctx := newContextName()
	mem := memory.GetMemoryManager(port).AddContext(ctx)
	for k, val := range items {
		mem.Add(k, val)
	}
	what := fmt.Sprintf("Captured [%d] values", captured)
	if len(failures) > 0 {
		what += " and the payload and the reasons that the request is not valid"
	}
	util.AddLogMessage(fmt.Sprintf("%s from request [%s] into memory context [%s] of port [%d]", what, r.RequestURI, ctx, port), r)
}

// storedPayload is the payload as it is kept in the memory: cut at MaxStoredPayloadSize (not in the middle of a character),
// with a note at the end of what is cut, of how much of it is kept.
func storedPayload(body string) string {
	if len(body) <= MaxStoredPayloadSize {
		return body
	}
	cut := MaxStoredPayloadSize
	for cut > 0 && !utf8.RuneStart(body[cut]) {
		cut--
	}
	return fmt.Sprintf("%s... [cut: %d of %d bytes are kept]", body[:cut], cut, len(body))
}

// newContextName makes the name of a memory context: the number of the context (which counts from 1 in the process), and
// the time that it was made.
func newContextName() string {
	return fmt.Sprintf("%d-%s", contextCounter.Add(1), time.Now().UTC().Format("20060102T150405.000Z"))
}

// readBody reads the body of the request, and leaves it to be read from the start by whoever handles the request after
// that. The body of a request is kept as a re-reader, which the handlers that come after this one look for, so it stays one.
func readBody(r *http.Request) string {
	if r.Body == nil {
		return ""
	}
	rr := util.AsReReader(r.Body)
	rr.Rewind()
	r.Body = rr
	return string(rr.Content)
}
