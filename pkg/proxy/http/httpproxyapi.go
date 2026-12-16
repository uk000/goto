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

package httpproxy

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"goto/pkg/server/middleware"
	"goto/pkg/util"
	"goto/pkg/util/payload"

	"github.com/gorilla/mux"
)

var (
	Middleware = middleware.NewMiddleware("proxy", setRoutes, nil)
)

// setRoutes registers the REST routes that enable the HTTP proxy, manage its targets, headers and responses, and report or clear its trackers.
func setRoutes(r *mux.Router) {
	proxyRouter := middleware.RootPath("/proxy")
	httpProxyRouter := util.PathPrefix(proxyRouter, "/http")
	util.AddRoute(httpProxyRouter, "/{o:enable|disable}", enableProxy, "POST", "PUT")
	util.AddRoute(httpProxyRouter, "/responses/set", setProxyResponses, "POST", "PUT")
	util.AddRoute(httpProxyRouter, "/responses", getProxyResponses, "GET")
	util.AddRoute(httpProxyRouter, "", getProxy, "GET")
	util.AddRoute(httpProxyRouter, "/all", getProxy, "GET")

	httpTargetsRouter := util.PathPrefix(httpProxyRouter, "/targets")
	util.AddRoute(httpTargetsRouter, "/add", addHTTPTarget, "POST", "PUT")
	util.AddRoute(httpTargetsRouter, "/clear", clearHTTPTarget, "POST", "PUT")
	util.AddRoute(httpTargetsRouter, "/{target}/remove", removeHTTPTarget, "POST", "PUT")
	util.AddRoute(httpTargetsRouter, "/{target}/{o:enable|disable}", enableHTTPTarget, "POST", "PUT")
	util.AddRoute(httpTargetsRouter, "/{target}/{trigger}?/headers/add/{header}={value}", addHeader, "POST", "PUT")
	util.AddRoute(httpTargetsRouter, "/{target}/{trigger}?/headers/remove/{header}", removeHeader, "POST", "PUT")
	util.AddRoute(httpTargetsRouter, "/{target}/{trigger}?/headers/clear/{header}?", clearHeaders, "POST", "PUT")
	util.AddRoute(httpTargetsRouter, "", getProxyTargets, "GET")
	util.AddRoute(httpTargetsRouter, "/all", getProxyTargets, "GET")
	util.AddRoute(httpTargetsRouter, "/{target}/tracker", getProxyTargetTracker, "GET")
	util.AddRoute(httpProxyRouter, "/trackers/{all}?", getProxyTrackers, "GET")
	util.AddRoute(proxyRouter, "/trackers/{all}?/clear", clearProxyTrackers, "POST")
}

// enableProxy enables or disables the HTTP proxy of the port.
func enableProxy(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	o := util.GetStringParamValue(r, "o")
	enable := strings.EqualFold(o, "enable")
	GetPortProxy(port).enable(enable)
	msg := fmt.Sprintf("Proxy [%d] %sd", port, o)
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// setProxyResponses reads the proxy responses from the request body and sets them on the proxy of the port.
func setProxyResponses(w http.ResponseWriter, r *http.Request) {
	proxyResponses := []*ProxyResponse{}
	port := util.GetRequestOrListenerPortNum(r)
	msg := ""
	if err := payload.ReadJsonPayload(r, &proxyResponses); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		msg = fmt.Sprintf("Proxy [%d] failed to parse responses: %s", port, err.Error())
	} else {
		GetPortProxy(port).setProxyResponses(proxyResponses)
		msg = fmt.Sprintf("Proxy [%d] will use responses [%s]", port, util.ToJSONText(proxyResponses))
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// getProxyResponses reports the proxy responses of the port.
func getProxyResponses(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	proxy := GetPortProxy(port)
	payload.WriteJsonPayload(w, proxy.getProxyResponses())
	util.AddLogMessage("Reported proxy responses", r)
}

// addHTTPTarget parses a target from the request body and adds it to the proxy of its port, or of the request port if it has none.
func addHTTPTarget(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	msg := ""
	if target, err := parseTarget(r.Body); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		msg = fmt.Sprintf("Failed to parse proxy target with error: %s", err.Error())
		fmt.Fprintln(w, msg)
	} else {
		if target.Port > 0 {
			port = target.Port
		}
		proxy := GetPortProxy(port)
		if err := proxy.AddTarget(target); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			msg = fmt.Sprintf("Failed to process target with error: %s", err.Error())
			fmt.Fprintln(w, msg)
		} else {
			payload.WriteJsonOrYAMLPayload(w, target, true)
			msg = fmt.Sprintf("Proxy [%d] added target [%s]", port, target.Name)
		}
	}
	util.AddLogMessage(msg, r)
}

// addHeader and removeHeader are separate handlers, as the route is what tells them apart: the URI can have "remove" in
// the name of a target, a trigger or a header.
func addHeader(w http.ResponseWriter, r *http.Request) {
	addRemoveHeader(w, r, false)
}

// removeHeader makes the proxy remove the header from the upstream call of the target and trigger.
func removeHeader(w http.ResponseWriter, r *http.Request) {
	addRemoveHeader(w, r, true)
}

// addRemoveHeader adds a header to, or removes it from, the upstream call of the target and trigger named in the request.
func addRemoveHeader(w http.ResponseWriter, r *http.Request, remove bool) {
	port := util.GetRequestOrListenerPortNum(r)
	target := util.GetStringParamValue(r, "target")
	trigger := util.GetStringParamValue(r, "trigger")
	header := util.GetStringParamValue(r, "header")
	value := util.GetStringParamValue(r, "value")
	msg := ""
	if ok := GetPortProxy(port).addRemoveHeader(target, trigger, header, value, remove); ok {
		if remove {
			msg = fmt.Sprintf("Header [%s] will be removed from the upstream call for Target [%s] Trigger [%s]", header, target, trigger)
		} else {
			msg = fmt.Sprintf("Header [%s] Value [%s] will be added to the upstream call for Target [%s] Trigger [%s]", header, value, target, trigger)
		}
	} else {
		msg = fmt.Sprintf("Failed to configure headers. Target [%s] or Trigger [%s] doesn't exist.", target, trigger)
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// clearHeaders clears a header, or all the headers if none is named, of the upstream call of the target and trigger.
func clearHeaders(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	target := util.GetStringParamValue(r, "target")
	trigger := util.GetStringParamValue(r, "trigger")
	header := util.GetStringParamValue(r, "header")
	msg := ""
	if ok := GetPortProxy(port).clearHeaders(target, trigger, header); ok {
		if header != "" {
			msg = fmt.Sprintf("Header [%s] cleared for upstream call to Target [%s] Trigger [%s]", header, target, trigger)
		} else {
			msg = fmt.Sprintf("All headers cleared for upstream call to Target [%s] Trigger [%s]", target, trigger)
		}
	} else {
		msg = fmt.Sprintf("Failed to configure headers. Target [%s] or Trigger [%s] doesn't exist.", target, trigger)
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// clearHTTPTarget removes all the targets of the proxy of the port.
func clearHTTPTarget(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	GetPortProxy(port).clearTargets()
	msg := fmt.Sprintf("Proxy [%d] targets cleared", port)
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// removeHTTPTarget removes the named target from the proxy of the port.
func removeHTTPTarget(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	target := util.GetStringParamValue(r, "target")
	msg := ""
	if GetPortProxy(port).removeTarget(target) {
		msg = fmt.Sprintf("Proxy [%d] target [%s] removed", port, target)
	} else {
		msg = fmt.Sprintf("Proxy [%d] target [%s] doesn't exist", port, target)
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// enableHTTPTarget enables or disables the named target of the proxy of the port.
func enableHTTPTarget(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	target := util.GetStringParamValue(r, "target")
	o := util.GetStringParamValue(r, "o")
	enable := strings.EqualFold(o, "enable")
	msg := ""
	if GetPortProxy(port).enableTarget(target, enable) {
		msg = fmt.Sprintf("Proxy [%d] target [%s] %sd", port, target, o)
	} else {
		msg = fmt.Sprintf("Proxy [%d] target [%s] doesn't exist", port, target)
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// getProxy reports the HTTP proxy of the port, or of all the ports if the URI has "all".
func getProxy(w http.ResponseWriter, r *http.Request) {
	all := strings.Contains(r.RequestURI, "all")
	result := map[string]any{}
	if all {
		for port, proxy := range snapshotProxies() {
			result[strconv.Itoa(port)] = proxy
		}
	} else {
		port := util.GetRequestOrListenerPortNum(r)
		proxy := GetPortProxy(port)
		result["port"] = port
		result["http"] = proxy
	}
	payload.WriteJsonPayload(w, result)
	util.AddLogMessage("Reported proxy targets", r)
}

// getProxyTargets reports the targets of the proxy of the port, or of all the ports if the URI has "all".
func getProxyTargets(w http.ResponseWriter, r *http.Request) {
	all := strings.Contains(r.RequestURI, "all")
	result := map[string]any{}
	if all {
		for port, proxy := range snapshotProxies() {
			result[strconv.Itoa(port)] = proxy.getTargets()
		}
	} else {
		port := util.GetRequestOrListenerPortNum(r)
		proxy := GetPortProxy(port)
		result["port"] = port
		result["http"] = proxy.getTargets()
	}
	payload.WriteJsonPayload(w, result)
	util.AddLogMessage("Reported proxy targets", r)
}

// checkAndGetTarget returns the target named in the request, or answers with a bad request and returns nil if there is none.
func checkAndGetTarget(proxy *Proxy, w http.ResponseWriter, r *http.Request) *Target {
	name := util.GetStringParamValue(r, "target")
	target := proxy.getTarget(name)
	if target == nil {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, "Invalid target: %s\n", name)
	}
	return target
}

// getProxyTargetTracker reports a snapshot of the total counts and of the counts of the named target.
func getProxyTargetTracker(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	proxy := GetPortProxy(port)
	target := checkAndGetTarget(proxy, w, r)
	if target == nil {
		return
	}
	tracker := proxy.getTracker().snapshot()
	result := map[string]any{}
	result["port"] = port
	result["total"] = tracker.HTTPCounts
	if t := tracker.TargetTrackers[target.Name]; t != nil {
		result[target.Name] = t
	} else {
		result[target.Name] = nil
	}
	w.WriteHeader(http.StatusOK)
	fmt.Fprintln(w, util.ToJSONText(result))
	util.AddLogMessage(fmt.Sprintf("Proxy[%d]: HTTP Target [%s] Reported", port, target.Name), r)
}

// getProxyTrackers reports a snapshot of the tracker of the proxy of the port, or of all the ports if the URI has "all".
func getProxyTrackers(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	all := strings.Contains(r.RequestURI, "all")
	result := map[string]any{}
	if all {
		for port, proxy := range snapshotProxies() {
			result[strconv.Itoa(port)] = map[string]any{
				"enabled": proxy.isEnabled(),
				"http":    proxy.getTracker().snapshot(),
			}
		}
	} else {
		proxy := GetPortProxy(port)
		result["port"] = port
		result["enabled"] = proxy.isEnabled()
		result["http"] = proxy.getTracker().snapshot()
	}
	w.WriteHeader(http.StatusOK)
	fmt.Fprintln(w, util.ToJSONText(result))
	util.AddLogMessage(fmt.Sprintf("Proxy[%d]: HTTP Tracking Data Reported", port), r)
}

// clearProxyTrackers resets the tracker of the proxy of the port, or of all the ports if the URI has "all".
func clearProxyTrackers(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	all := strings.Contains(r.RequestURI, "all")
	if all {
		for _, proxy := range snapshotProxies() {
			proxy.initTracker()
		}
	} else {
		proxy := GetPortProxy(port)
		proxy.initTracker()
	}
	w.WriteHeader(http.StatusOK)
	msg := fmt.Sprintf("Proxy[%d]: HTTP Proxy Tracking Info Cleared", port)
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}
