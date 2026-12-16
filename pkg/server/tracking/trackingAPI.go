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

package tracking

import (
	"fmt"
	"goto/pkg/server/hooks"
	"goto/pkg/server/middleware"
	"goto/pkg/util"
	"goto/pkg/util/payload"
	"net/http"
	"strings"

	"github.com/gorilla/mux"
)

var (
	Middleware = middleware.NewMiddleware("tracking", setRoutes, nil)
)

// setRoutes registers the tracking routes for requests and responses under /server.
func setRoutes(r *mux.Router) {
	serverRouter := middleware.RootPath("/server")
	configureRoutes(util.PathRouter(serverRouter, "/request"))
	configureRoutes(util.PathRouter(serverRouter, "/response"))
}

// configureRoutes registers the tracking routes for both the downstream and the upstream messages.
func configureRoutes(r *mux.Router) {
	configureTrackingRoutes(util.PathRouter(r, "/track"))
	configureTrackingRoutes(util.PathRouter(r, "/upstream/track"))
}

// configureTrackingRoutes registers the routes to add URI and header tracking, clear it, and get its counts.
func configureTrackingRoutes(r *mux.Router) {
	router := util.PathRouter(r, "/uri")
	util.AddRouteWithMultiQ(router, "", trackURIAndHeaders, [][]string{{"key", "uri"}}, "POST")
	// Must be registered before the {headers} route below, which matches everything that this one does, and would
	// leave this route unreachable.
	util.AddRouteWithMultiQ(router, "/headers/{header}={value}", trackURIAndHeaderValue, [][]string{{"key", "uri"}}, "POST")
	util.AddRouteWithMultiQ(router, "/headers/{headers}", trackURIAndHeaders, [][]string{{"key", "uri"}}, "POST")
	hrouter := util.PathRouter(r, "/headers")
	util.AddRouteQ(hrouter, "/add/{headers}", trackURIAndHeaders, "key", "POST")
	util.AddRouteQ(r, "/clear", clear, "key", "POST")
	util.AddRouteQ(r, "/clear/counts", clearCounts, "key", "POST")
	util.AddRouteQ(router, "/counts", getCounts, "key", "GET")
}

// trackURIAndHeaders starts tracking the request (or upstream request) URI and headers, and registers the tracking in the port's hooks.
func trackURIAndHeaders(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	key := util.GetStringParamValue(r, "key")
	uri := util.GetStringParamValue(r, "uri")
	headers, present := util.GetListParam(r, "headers")
	isRequest := strings.Contains(r.RequestURI, "/request")
	isUpstream := strings.Contains(r.RequestURI, "/upstream")
	msg := ""
	if (isRequest || isUpstream) && (uri != "" || present) {
		if isRequest {
			AddRequestTracking(port, key, uri, headers)
		} else {
			AddUpstreamRequestTracking(port, key, uri, headers)
		}
		hooks.GetPortHooks(port).AddHTTPTracking(key, uri, util.ConvertHeadersArrayToMultiArray(headers), false)
		msg = fmt.Sprintf("Port [%d] will track URI [%s] and Headers [%+v]", port, uri, headers)
	} else {
		msg = "Invalid URI/Headers"
		w.WriteHeader(http.StatusBadRequest)
	}
	util.AddLogMessage(msg, r)
}

// trackURIAndHeaderValue starts tracking a URI with a specific header value, and registers the tracking in the port's hooks.
func trackURIAndHeaderValue(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	key := util.GetStringParamValue(r, "key")
	uri := util.GetStringParamValue(r, "uri")
	header := util.GetStringParamValue(r, "header")
	value := util.GetStringParamValue(r, "value")
	isRequest := strings.Contains(r.RequestURI, "/request")
	isUpstream := strings.Contains(r.RequestURI, "/upstream")
	msg := ""
	if (isRequest || isUpstream) && uri != "" && header != "" && value != "" {
		if isRequest {
			AddRequestTracking(port, key, uri, []string{header})
		} else {
			AddUpstreamRequestTracking(port, key, uri, []string{header})
		}
		hooks.GetPortHooks(port).AddHTTPTracking(key, uri, hooks.Headers{[2]string{header, value}}, false)
		msg = fmt.Sprintf("Port [%d] will track URI [%s] with Header:Value [%s:%s]", port, uri, header, value)
	} else {
		msg = "Invalid URI/Header/Value"
		w.WriteHeader(http.StatusBadRequest)
	}
	util.AddLogMessage(msg, r)
}

// clear drops the tracking of the port and key.
func clear(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	key := util.GetStringParamValue(r, "key")
	Tracker.clear(port, key)
	msg := fmt.Sprintf("Port [%d] Key [%s] tracking cleared", port, key)
	util.AddLogMessage(msg, r)
	w.WriteHeader(http.StatusOK)
	fmt.Fprintln(w, msg)
}

// clearCounts zeroes the tracking counts of the port and key.
func clearCounts(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	key := util.GetStringParamValue(r, "key")
	Tracker.clearCounts(port, key)
	msg := fmt.Sprintf("Port [%d] Key [%s] tracking counts cleared", port, key)
	util.AddLogMessage(msg, r)
	fmt.Fprintln(w, msg)
}

// getCounts reports the tracking data as JSON.
func getCounts(w http.ResponseWriter, r *http.Request) {
	util.AddLogMessage(fmt.Sprintf("Port [%s] reporting tracking data", util.GetRequestOrListenerPort(r)), r)
	payload.WriteJsonPayload(w, Tracker)
}
