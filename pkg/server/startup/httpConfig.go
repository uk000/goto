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

package startup

import (
	"goto/ctl"
	"goto/pkg/server/request/validation"
	"goto/pkg/server/response/payload"
	"log"
)

// clearHTTP removes what an HTTP config set on its server ports: the request validations that it added (and not the ones
// that the port got in another way), and the response payloads of the port.
func clearHTTP(h *ctl.HTTP) {
	if h == nil {
		return
	}
	for _, s := range h.Servers {
		if s != nil {
			if s.Request != nil {
				validation.RemoveValidations(s.Port, s.Request.Validations)
			}
			payload.PayloadManager.ClearRPCResponsePayloads(s.Port)
		}
	}
}

// loadHTTP applies the configured HTTP request validations and response of each server port of an HTTP config. The
// validations are loaded first: a request that they let through is served by the payloads.
func loadHTTP(h *ctl.HTTP) {
	if h == nil {
		return
	}
	for _, s := range h.Servers {
		if s != nil {
			processHTTPRequest(s.Port, s.Request)
			processHTTPResponse(s.Port, s.Response)
		}
	}
}

// processHTTPRequest adds the request validations of an HTTP request config to the port. None is added unless all of them are valid.
func processHTTPRequest(port int, hr *ctl.HTTPRequest) {
	if hr == nil || len(hr.Validations) == 0 {
		log.Println("No HTTP request validations")
		return
	}
	if err := validation.AddValidations(port, hr.Validations); err != nil {
		log.Printf("[*** ERROR ***] Error processing HTTP request validations: %s\n", err.Error())
		return
	}
	log.Println("------------------------------------")
	log.Printf("[%d] HTTP Request Validations loaded successfully for port [%d]", len(hr.Validations), port)
	log.Println("------------------------------------")
}

// processHTTPResponse sets the URI response payloads of an HTTP response config on the port.
func processHTTPResponse(port int, hr *ctl.HTTPResponse) {
	if hr == nil {
		log.Println("No HTTP response")
		return
	}
	for _, rp := range hr.Payloads {
		if rp == nil {
			continue
		}
		err := payload.PayloadManager.SetURIResponsePayloadWithMatches(port, rp, false)
		if err != nil {
			log.Printf("[*** ERROR ***] Error processing HTTP response: %s\n", err.Error())
		}
	}
	log.Println("------------------------------------")
	log.Printf("[%d] HTTP Response Payloads loaded successfully", len(hr.Payloads))
	log.Println("------------------------------------")
}
