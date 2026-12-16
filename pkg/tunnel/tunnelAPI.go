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

package tunnel

import (
	"encoding/json"
	"fmt"
	"goto/pkg/server/middleware"
	"goto/pkg/util"
	"goto/pkg/util/payload"
	"net/http"
	"strings"

	"github.com/gorilla/mux"
)

var (
	Middleware = middleware.NewMiddleware("tunnel", setRoutes, middlewareFunc)
)

// setRoutes registers the /tunnel={address} passthrough route and the /tunnels APIs to add, remove, track, capture and report tunnels.
func setRoutes(r *mux.Router) {
	r.PathPrefix("/tunnel={address}").Subrouter().MatcherFunc(func(*http.Request, *mux.RouteMatch) bool { return true }).HandlerFunc(tunnel)
	tunnelRouter := middleware.RootPath("/tunnels")
	util.AddRouteQO(tunnelRouter, "/add/{endpoint}/header/{header}={value}", addTunnel, "uri", "POST", "PUT")
	util.AddRouteQO(tunnelRouter, "/add/{endpoint}/header/{header}", addTunnel, "uri", "POST", "PUT")
	util.AddRouteQO(tunnelRouter, "/add/{endpoint}", addTunnel, "uri", "POST", "PUT")
	util.AddRoute(tunnelRouter, "/add/{endpoint}/transparent", addTunnel, "POST", "PUT")
	util.AddRouteQO(tunnelRouter, "/remove/{endpoint}/header/{header}={value}", clearTunnel, "uri", "POST", "PUT")
	util.AddRouteQO(tunnelRouter, "/remove/{endpoint}/header/{header}", clearTunnel, "uri", "POST", "PUT")
	util.AddRouteQO(tunnelRouter, "/remove/{endpoint}", clearTunnel, "uri", "POST", "PUT")
	util.AddRoute(tunnelRouter, "/clear", clearTunnel, "POST", "PUT")

	util.AddRoute(tunnelRouter, "/track/header/{headers}", addTunnelTracking, "POST", "PUT")
	util.AddRoute(tunnelRouter, "/track/query/{params}", addTunnelTracking, "POST", "PUT")
	util.AddRoute(tunnelRouter, "/track/clear", clearTunnelTracking, "POST", "PUT")
	util.AddRoute(tunnelRouter, "/track", getTunnelTracking, "GET")

	util.AddRoute(tunnelRouter, "/traffic/capture={yn}", captureTunnelTraffic, "POST", "PUT")
	util.AddRoute(tunnelRouter, "/traffic", getTunnelTrafficLog, "GET")

	util.AddRoute(tunnelRouter, "/active", getActiveTunnels, "GET")
	util.AddRoute(tunnelRouter, "", getTunnels, "GET")
}

// addTunnel adds a tunnel on the port to the endpoint, optionally limited to a URI and header (or transparent).
func addTunnel(w http.ResponseWriter, r *http.Request) {
	endpoint := util.GetStringParamValue(r, "endpoint")
	uri := util.GetStringParamValue(r, "uri")
	header := util.GetStringParamValue(r, "header")
	value := util.GetStringParamValue(r, "value")
	transparent := strings.HasSuffix(r.RequestURI, "transparent")
	port := util.GetRequestOrListenerPortNum(r)
	GetOrCreatePortTunnel(port).addTunnel(endpoint, r.TLS != nil, transparent, uri, header, value)
	msg := fmt.Sprintf("Tunnel added on port [%d] to endpoint [%s] for URI [%s], Header [%s:%s]", port, endpoint, uri, header, value)
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// clearTunnel removes the tunnel to the endpoint (or all tunnels) on the port, optionally for a URI and header.
func clearTunnel(w http.ResponseWriter, r *http.Request) {
	endpoint := util.GetStringParamValue(r, "endpoint")
	uri := util.GetStringParamValue(r, "uri")
	header := util.GetStringParamValue(r, "header")
	value := util.GetStringParamValue(r, "value")
	port := util.GetRequestOrListenerPortNum(r)
	pt := GetOrCreatePortTunnel(port)
	msg := ""
	if exists := pt.removeTunnel(endpoint, uri, header, value); exists {
		msg = fmt.Sprintf("Tunnel removed on port [%d] to endpoint [%s] for URI [%s], Header [%s:%s]", port, endpoint, uri, header, value)
	} else {
		msg = fmt.Sprintf("No tunnel to remove on port [%d] to endpoint [%s] for URI [%s], Header [%s:%s]", port, endpoint, uri, header, value)
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// addTunnelTracking adds headers and query params to track in the tunnel traffic of the port.
func addTunnelTracking(w http.ResponseWriter, r *http.Request) {
	headers, _ := util.GetListParam(r, "headers")
	queryParams, _ := util.GetListParam(r, "params")
	port := util.GetRequestOrListenerPortNum(r)
	pt := GetOrCreatePortTunnel(port)
	pt.addTracking(headers, queryParams)
	msg := fmt.Sprintf("Tracking headers %+v and query params %+v added for tunnels on port [%d]", headers, queryParams, port)
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// clearTunnelTracking clears the tracking config and the traffic counts of the tunnels on the port.
func clearTunnelTracking(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	pt := GetOrCreatePortTunnel(port)
	pt.initTracking()
	msg := fmt.Sprintf("Tracking cleared for tunnels on port [%d]", port)
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// snapshotTunnels returns the tunnels as they are now, as copies that can be sent while the tunnels change.
func snapshotTunnels() map[int]*PortTunnel {
	tunnelLock.RLock()
	all := make(map[int]*PortTunnel, len(tunnels))
	for port, pt := range tunnels {
		all[port] = pt
	}
	tunnelLock.RUnlock()
	copies := make(map[int]*PortTunnel, len(all))
	for port, pt := range all {
		pt.lock.RLock()
		data, err := json.Marshal(pt)
		pt.lock.RUnlock()
		if err != nil {
			continue
		}
		c := &PortTunnel{}
		if json.Unmarshal(data, c) == nil {
			copies[port] = c
		}
	}
	return copies
}

// getTunnelTracking reports the tunnel traffic counts of every port.
func getTunnelTracking(w http.ResponseWriter, r *http.Request) {
	counts := map[int]*TunnelTraffic{}
	for port, pt := range snapshotTunnels() {
		counts[port] = pt.Traffic
	}
	payload.WriteJsonPayload(w, counts)
	util.AddLogMessage("Reported Tunnel Tracking", r)
}

// captureTunnelTraffic enables or disables capture of the tunnel traffic log on the port.
func captureTunnelTraffic(w http.ResponseWriter, r *http.Request) {
	yn := util.GetBoolParamValue(r, "yn")
	port := util.GetRequestOrListenerPortNum(r)
	GetOrCreatePortTunnel(port).captureTunnelTraffic(yn)
	msg := ""
	if yn {
		msg = fmt.Sprintf("Traffic capture enabled for tunnels on port [%d]", port)
	} else {
		msg = fmt.Sprintf("Traffic capture disabled for tunnels on port [%d]", port)
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// getTunnelTrafficLog reports the tunnel traffic, including any captured logs, of the port.
func getTunnelTrafficLog(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	pt := GetOrCreatePortTunnel(port)
	pt.lock.RLock()
	defer pt.lock.RUnlock()
	payload.WriteJsonPayload(w, pt.Traffic)
	util.AddLogMessage("Reported Tunnel Tracking", r)
}

// getActiveTunnels reports the proxy-connect tunnels that are currently open on the port.
func getActiveTunnels(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	pt := GetOrCreatePortTunnel(port)
	pt.lock.RLock()
	defer pt.lock.RUnlock()
	payload.WriteJsonPayload(w, pt.ProxyTunnels)
	util.AddLogMessage("Reported Active Tunnels", r)
}

// getTunnels reports the configured tunnels of every port.
func getTunnels(w http.ResponseWriter, r *http.Request) {
	payload.WriteJsonPayload(w, snapshotTunnels())
	util.AddLogMessage("Reported Tunnels", r)
}
