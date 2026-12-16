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

package grpcproxy

import (
	"fmt"
	"goto/pkg/rpc"
	"goto/pkg/rpc/grpc"
	"goto/pkg/server/middleware"
	"goto/pkg/util"
	"goto/pkg/util/payload"
	"net/http"

	"github.com/gorilla/mux"
)

var (
	Middleware = middleware.NewMiddleware("grpc", setRoutes, nil)
)

// setRoutes registers the REST routes that show and clear the gRPC proxies and set up the proxy of a service, with optional tee and delay.
func setRoutes(r *mux.Router) {
	proxyRouter := middleware.RootPath("/proxy")
	grpcRouter := util.PathPrefix(proxyRouter, "/grpc")
	util.AddRoute(grpcRouter, "/status", getGRPCProxyDetails, "GET")
	util.AddRoute(grpcRouter, "/clear", clearGRPCProxies, "POST")
	util.AddRoute(grpcRouter, "/{service}/{upstream}/tee/{teeport}", proxyGRPCService, "POST")
	util.AddRoute(grpcRouter, "/{service}/{upstream}/{targetService}/tee/{teeport}", proxyGRPCService, "POST")
	util.AddRoute(grpcRouter, "/{service}/{upstream}/{targetService}", proxyGRPCService, "POST")
	util.AddRoute(grpcRouter, "/{service}/{upstream}", proxyGRPCService, "POST")
	util.AddRoute(grpcRouter, "/{service}/{upstream}/{targetService}/delay/{delay}", proxyGRPCService, "POST")
	util.AddRoute(grpcRouter, "/{service}/{upstream}/delay/{delay}", proxyGRPCService, "POST")
}

// proxyGRPCService sets up the proxy of the service on the port to the upstream, for a target service, tee port and delay if given.
func proxyGRPCService(w http.ResponseWriter, r *http.Request) {
	rs, _, _, msg, ok := rpc.CheckService(w, r, grpc.ServiceRegistry)
	upstream := util.GetStringParamValue(r, "upstream")
	if ok {
		targetService := util.GetStringParamValue(r, "targetService")
		if targetService == "" {
			targetService = rs.GetName()
		}
		teeport := util.GetIntParamValue(r, "teeport")
		delayMin, delayMax, delayCount, ok := util.GetDurationParam(r, "delay")
		if !ok {
			delayMin = 0
			delayMax = 0
			delayCount = 0
		}
		port := util.GetRequestOrListenerPortNum(r)
		proxy := GetPortProxy(port)
		if err := proxy.SetupGRPCServiceProxy(rs.GetName(), targetService, nil, upstream, "", teeport, delayMin, delayMax, delayCount, nil); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			msg = fmt.Sprintf("Failed to setup gRPC proxy for Service [%s]on port [%d] to upstream [%s] target service [%s] with error: %s", rs.GetName(), port, upstream, targetService, err.Error())
		} else {
			msg = fmt.Sprintf("Service [%s] will be proxied on port [%d] to upstream [%s] target service [%s]", rs.GetName(), port, upstream, targetService)
		}
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// getGRPCProxyDetails returns the gRPC proxy of the port as JSON.
func getGRPCProxyDetails(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	proxy := GetPortProxy(port)
	payload.WriteJsonPayload(w, proxy)
	util.AddLogMessage("GRPC Proxy Details Returned", r)
}

// clearGRPCProxies removes all the service proxies of the port and resets its tracker.
func clearGRPCProxies(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	proxy := GetPortProxy(port)
	proxy.Clear()
	util.AddLogMessage("GRPC Proxy cleared", r)
}

// removeGRPCProxy removes the proxy of the service from the proxy of the port.
func removeGRPCProxy(w http.ResponseWriter, r *http.Request) {
	service := util.GetStringParamValue(r, "service")
	port := util.GetRequestOrListenerPortNum(r)
	proxy := GetPortProxy(port)
	proxy.RemoveServiceProxy(service)
	util.AddLogMessage(fmt.Sprintf("GRPC Proxy [%s] removed", service), r)
}
