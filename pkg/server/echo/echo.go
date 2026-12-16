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

package echo

import (
	"bufio"
	"fmt"
	"io"
	"net/http"

	"goto/pkg/constants"
	. "goto/pkg/constants"
	"goto/pkg/global"
	"goto/pkg/metrics"
	"goto/pkg/server/intercept"
	"goto/pkg/server/middleware"
	"goto/pkg/util"
	"goto/pkg/util/payload"

	"github.com/gorilla/mux"
	"golang.org/x/net/websocket"
)

var (
	Middleware = middleware.NewMiddleware("echo", setRoutes, nil)
)

// setRoutes registers the /echo routes: headers, body, ws, stream and the root echo. The routes are registered on the
// router of the routes-only middlewares, which doesn't run the core middlewares, so the echo router runs them itself: that's
// what sends the goto headers (Via-Goto and the Trailer declaration for it, so the Via-Goto values that are merged in the end
// reach the caller as a trailer too) with the response of /echo, like those of any other URI have.
func setRoutes(r *mux.Router) {
	echoRouter := r.PathPrefix("/echo").Subrouter()
	middleware.UseCore(echoRouter)
	util.AddRoute(echoRouter, "/headers", EchoHeaders)
	util.AddRoute(echoRouter, "/body", echoBody)
	util.AddRoute(echoRouter, "/ws", wsEchoHandler)
	util.AddRoute(echoRouter, "/stream", echoStream)
	util.AddRoute(echoRouter, "", echo)
}

// EchoHeaders responds with the request headers along with the goto echo info.
func EchoHeaders(w http.ResponseWriter, r *http.Request) {
	metrics.UpdateRequestCount("echo")
	util.AddLogMessage("Echoing headers", r)
	payload.WriteJsonPayload(w, map[string]interface{}{
		"RequestHeaders": r.Header,
		"Goto-Info":      GetEchoResponseFromRS(util.GetRequestStore(r)),
	})
}

// echoBody copies the request body back as the response.
func echoBody(w http.ResponseWriter, r *http.Request) {
	metrics.UpdateRequestCount("echo")
	util.AddLogMessage("Echoing Body", r)
	io.Copy(w, r.Body)
}

// echo responds with the echo response of the request.
func echo(w http.ResponseWriter, r *http.Request) {
	metrics.UpdateRequestCount("echo")
	util.AddLogMessage("Echoing", r)
	Echo(w, r)
}

// echoStream streams the request body back line by line, flushing after each line.
func echoStream(w http.ResponseWriter, r *http.Request) {
	metrics.UpdateRequestCount("echo")
	util.AddLogMessage("Streaming Echo", r)
	fw := intercept.NewFlushWriter(w)
	if fw == nil {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprintln(w, "Cannot stream")
		return
	}
	// the core middlewares send the goto headers, which have the request headers echoed, before the handler is called
	if !util.IsHeadersSent(r) {
		util.CopyHeaders("Request", r, w, r.Header, true, true, false)
		util.SetHeadersSent(r, true)
	}
	fw.Flush()
	reader := bufio.NewReader(r.Body)
	for {
		line, err := reader.ReadBytes('\n')
		if line != nil {
			if _, err := fw.Write(line); err != nil {
				fmt.Println(err.Error())
				break
			}
		}
		if err != nil {
			if err != io.EOF {
				fmt.Println(err.Error())
			}
			break
		}
		fw.Flush()
	}

	// if _, err := io.Copy(writer, r.Body); err != nil {
	// 	fmt.Println(err.Error())
	// }
}

// wsEchoHandler upgrades to a websocket, sends the request headers, and echoes back whatever the client sends.
func wsEchoHandler(w http.ResponseWriter, r *http.Request) {
	metrics.UpdateRequestCount("wsecho")
	headers := util.GetHeadersLog(r.Header)
	s := websocket.Server{Handler: websocket.Handler(func(ws *websocket.Conn) {
		ws.Write([]byte(headers))
		io.Copy(ws, ws)
	})}
	s.ServeHTTP(w, r)
}

// Echo writes the echo response of the request as JSON.
func Echo(w http.ResponseWriter, r *http.Request) {
	payload.WriteJsonPayload(w, GetEchoResponseForRequest(w, r))
}

// GetEchoResponseForRequest builds the echo response from the request's store.
func GetEchoResponseForRequest(w http.ResponseWriter, r *http.Request) map[string]interface{} {
	return GetEchoResponseFromRS(util.GetRequestStore(r))
}

// GetEchoResponseFromRS builds the echo response from a request store, adding the tunnel headers for tunnel requests.
func GetEchoResponseFromRS(rs *util.RequestStore) map[string]interface{} {
	if rs.ListenerLabel == "" {
		rs.ListenerLabel = global.Funcs.GetListenerLabelForPort(rs.RequestPortNum)
	}
	response := GetEchoResponse(rs.ListenerLabel, rs.DownstreamAddr, rs.RequestHost, rs.RequestURI, rs.RequestMethod, rs.RequestProtocol,
		rs.RequestQuery, rs.ServerName, rs.RequestPortNum, rs.RequestPayloadSize, 0, rs.RequestHeaders, rs.IsTLS, rs.IsMTLS, rs.ServerCert, rs.ClientCert)

	if rs.IsTunnelRequest {
		response[HeaderGotoTargetURL] = rs.RequestHeaders[HeaderGotoTargetURL]
		response[HeaderGotoTunnelHost] = rs.RequestHeaders[HeaderGotoTunnelHost]
		response[HeaderViaGotoTunnel] = rs.RequestHeaders[HeaderViaGotoTunnel]
	}
	return response
}

// GetEchoResponseWithAddendum returns the echo response of a request store merged with the addendum entries.
func GetEchoResponseWithAddendum(rs *util.RequestStore, addendum map[string]any) map[string]interface{} {
	response := GetEchoResponseFromRS(rs)
	for k, v := range addendum {
		response[k] = v
	}
	return response
}

// GetEchoResponse builds the echo response map from the request and connection details, with prefixed request headers and TLS/cert info.
func GetEchoResponse(listenerLabel, downstreamAddr, requestHost, requestURI, requestMethod, requestProto, requestQuery, requestSNI string,
	requestPortNum, requestPayloadSize, responsePayloadSize int, requestHeaders map[string][]string, isTLS, isMTLS bool, ss, cs string) map[string]interface{} {
	outputHeaders := map[string][]string{}
	for h, values := range requestHeaders {
		for _, v := range values {
			util.AddHeaderWithPrefix("Request-", h, v, outputHeaders)
		}
	}
	response := map[string]interface{}{
		"Request-Host":          requestHost,
		"Request-URI":           requestURI,
		"Request-Method":        requestMethod,
		"Request-Protocol":      requestProto,
		"Request-Query":         requestQuery,
		"Request-PayloadSize":   requestPayloadSize,
		"Response-PayloadSize":  responsePayloadSize,
		HeaderGotoRemoteAddress: downstreamAddr,
		HeaderGotoHost:          global.Self.HostLabel,
		HeaderGotoListener:      listenerLabel,
		HeaderGotoPort:          requestPortNum,
		HeaderGotoTLS:           isTLS,
		HeaderGotoMTLS:          isMTLS,
		HeaderViaGoto:           util.GetViaGotoValue(requestPortNum),
		"headers":               outputHeaders,
		HeaderGotoClientCert:    cs,
		HeaderGotoServerCert:    ss,
	}
	if requestSNI != "" || isTLS {
		response[constants.HeaderGotoSNI] = requestSNI
	}
	return response
}
