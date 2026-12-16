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

package payload

import (
	"goto/pkg/util"
	payloadutil "goto/pkg/util/payload"
	"io"
	"regexp"
	"strings"
)

// getPayloadForBodyMatch reads the body and finds the payload that matches it. The reader that is returned gives the
// body again, whether or not a payload was found.
func getPayloadForBodyMatch(bodyReader io.ReadCloser, bodyMatchResponses map[string]*ResponsePayload) (newBodyReader io.ReadCloser, matchedResponsePayload *ResponsePayload, captures map[string]string, matched bool) {
	if len(bodyMatchResponses) == 0 || bodyReader == nil {
		return nil, nil, nil, false
	}
	body := util.Read(bodyReader)
	matchedResponsePayload, captures, matched = matchBody(body, bodyMatchResponses)
	return io.NopCloser(strings.NewReader(body)), matchedResponsePayload, captures, matched
}

// matchBody finds the payload that matches the body: a payload that is matched with keywords is preferred over one that
// is matched with JSON paths, and the payloads of a kind are tried in the order of their keys, so that the same body
// always gets the same payload. The body is not required to be JSON, unless a payload is matched with JSON paths.
func matchBody(body string, bodyMatchResponses map[string]*ResponsePayload) (*ResponsePayload, map[string]string, bool) {
	return payloadutil.MatchBody(body, bodyMatchResponses, func(rp *ResponsePayload) (*regexp.Regexp, *util.JSONPath) {
		if rp == nil {
			return nil, nil
		}
		return rp.bodyMatchRegexp, rp.bodyJsonPath
	})
}

// getPayloadForKV finds the payload for the first key (in sorted order) whose value matches a configured payload, falling back to that key's any-value payload.
func getPayloadForKV(kvMap map[string][]string, payloadMap map[string]map[string]*ResponsePayload) (*ResponsePayload, bool) {
	return payloadutil.FindByKV(kvMap, payloadMap)
}
