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
	"goto/pkg/server/response/payload"
	"goto/pkg/util"
	payloadutil "goto/pkg/util/payload"
	"log"
	"net/http"
)

type HTTPResponse struct {
	Payloads []*payload.ResponsePayload `yaml:"payloads"`
}

// HTTPRequest is what is configured for the requests of a server port: the validations of the requests, with the
// captures and the responses that they have, as given by the request validation API. A request that is valid goes on to
// the rest of the server, such as the response payloads of the port, unless its validation has a response of its own.
type HTTPRequest struct {
	Validations []*payloadutil.Validation `yaml:"validations" json:"validations"`
}

type HTTPServerConfig struct {
	Port     int           `yaml:"port"`
	Request  *HTTPRequest  `yaml:"request" json:"request"`
	Response *HTTPResponse `yaml:"response"`
}

type HTTP struct {
	Servers []*HTTPServerConfig `yaml:"servers"`
}

func processHTTP(config *GotoConfig) {
	if config.HTTP != nil {
		for _, server := range config.HTTP.Servers {
			if server == nil {
				continue
			}
			processHTTPRequest(server.Port, server.Request)
			processHTTPResponse(server.Port, server.Response)
		}
	}
}

// processHTTPRequest sends the request validations of a server port in one call, which adds all of them or none.
func processHTTPRequest(port int, r *HTTPRequest) {
	if r == nil || len(r.Validations) == 0 {
		log.Printf("no HTTP request validations for port [%d]", port)
		return
	}
	url := fmt.Sprintf("%s/port=%d/request/validation/add", currentContext.RemoteGotoURL, port)
	json := payloadutil.ToJSONBytes(r.Validations)
	if json == nil {
		log.Printf("JSON marshalling failed for Request Validations: %+v\n", r.Validations)
		return
	}
	log.Printf("Sending Request Validations to URL [%s]\n", url)
	resp, err := http.Post(url, "application/json", bytes.NewReader(json))
	if err != nil {
		log.Printf("Failed to send Request Validations to URL [%s]: %s\n", url, err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		log.Printf("Non-OK status for Request Validations: %s. Response: [%s]\n", resp.Status, util.Read(resp.Body))
		log.Println(string(json))
	} else {
		log.Printf("Request Validations sent successfully. Response: [%s]\n", util.Read(resp.Body))
	}
}

func processHTTPResponse(port int, r *HTTPResponse) {
	if r == nil {
		log.Printf("no HTTP response")
		return
	}
	for _, rp := range r.Payloads {
		//TBD: send payload over API
		url := fmt.Sprintf("%s/port=%d/server/response/payload/set/matches", currentContext.RemoteGotoURL, port)
		json := payloadutil.ToJSONBytes(rp)
		if json == nil {
			log.Printf("JSON marshalling failed for Response Payload: %+v\n", rp)
			return
		}
		log.Printf("Sending Response Payload to URL [%s]\n", url)
		resp, err := http.Post(url, "application/json", bytes.NewReader(json))
		if err != nil {
			log.Printf("JSON marshalling failed for Response Payload: %+v\n", rp)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			log.Printf("Non-OK status for  Response Payload: %s\n", resp.Status)
			log.Println(string(json))
		} else {
			log.Printf(" Response Payload sent successfully. Response: [%s]\n", util.Read(resp.Body))
		}
	}
}
