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

package util

import (
	"context"
	"fmt"
	"goto/pkg/constants"
	"goto/pkg/global"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
)

type ContextKey struct{ Key string }

type RequestStore struct {
	startTime               time.Time
	endTime                 time.Time
	IsKnownNonTraffic       bool
	IsVersionRequest        bool
	IsFilteredRequest       bool
	IsLockerRequest         bool
	IsAdminRequest          bool
	IsMetricsRequest        bool
	IsReminderRequest       bool
	IsProbeRequest          bool
	IsHealthRequest         bool
	IsStatusRequest         bool
	IsDelayRequest          bool
	IsPayloadRequest        bool
	IsTunnelConnectRequest  bool
	IsTunnelRequest         bool
	IsTunnelConfigRequest   bool
	IsHeadersSent           bool
	IsTunnelResponseSent    bool
	IsH2                    bool
	IsH2C                   bool
	IsTLS                   bool
	IsMTLS                  bool
	IsClient                bool
	IsGRPC                  bool
	IsJSONRPC               bool
	IsMCP                   bool
	IsAI                    bool
	IsSSE                   bool
	IsProxy                 bool
	RequestPortChecked      bool
	RequestServed           bool
	StatusCode              int
	AppliedURIStatus        int
	UpstreamStatuses        map[string]any
	BodyLength              int
	RequestPayloadSize      int
	RequestPortNum          int
	HostLabel               string
	ListenerLabel           string
	RequestPort             string
	GotoProtocol            string
	RequestHost             string
	RequestURI              string
	RequestQuery            string
	RequestMethod           string
	RequestProtocol         string
	RequestedMCPTool        string
	DownstreamAddr          string
	UpstreamAddr            string
	ServerName              string
	RequestPayload          string
	TLSVersion              string
	TLSVersionNum           uint16
	RequestHeaders          map[string][]string
	RequestEcho             http.Header
	LogMessages             []string
	InterceptResponseWriter interface{}
	HeadersInterceptRW      interface{}
	TunnelCount             int
	RequestedTunnels        []string
	TunnelEndpoints         interface{}
	TunnelLock              sync.RWMutex
	ProxiedRequest          bool
	ProxyTargets            interface{}
	ProxyStreaming          bool
	ProxyRouter             bool
	InterceptChunked        bool
	ReReader                *ReReader
	Request                 *http.Request
	ResponseWriter          http.ResponseWriter
	CurrentRouter           *mux.Router
	ViaGotos                []string
	ClientCert              string
	ServerCert              string
	JSONResponse            bool
	YAMLResponse            bool
}

type MCPRequestStore struct {
	ForcedStatus int
	RS           *RequestStore
	Ctx          context.Context
}

var (
	RequestStoreKey     = &ContextKey{Key: "requestStore"}
	CurrentPortKey      = &ContextKey{Key: "currentPort"}
	RequestPortKey      = &ContextKey{Key: "requestPort"}
	IgnoredRequestKey   = &ContextKey{Key: "ignoredRequest"}
	ConnectionKey       = &ContextKey{Key: "connection"}
	RemoteAddrKey       = &ContextKey{Key: "remoteAddr"}
	ProtocolKey         = &ContextKey{Key: "protocol"}
	RequestHeadersKey   = &ContextKey{Key: "requestHeaders"}
	HeadersKey          = &ContextKey{Key: "headers"}
	AgentContextKey     = &ContextKey{Key: "agentContext"}
	DefaultRequestStore = &RequestStore{}
)

// GetRequestStore returns the request store of the request, creating one if it has none (the default store for a nil request).
func GetRequestStore(r *http.Request) *RequestStore {
	if r == nil {
		return DefaultRequestStore
	}
	if val := r.Context().Value(RequestStoreKey); val != nil {
		return val.(*RequestStore)
	}
	_, _, rs := WithRequestStore(r, nil)
	return rs
}

// GetRequestStoreFromContext returns the request store of the context along with the context, creating a store (and a context for it) if there is none.
func GetRequestStoreFromContext(ctx context.Context) (context.Context, *RequestStore) {
	if val := ctx.Value(RequestStoreKey); val != nil {
		return ctx, val.(*RequestStore)
	}
	return WithRequestStoreForContext(ctx)
}

// GetRequestStoreIfPresent returns the request store of the request, or nil if it has none.
func GetRequestStoreIfPresent(r *http.Request) *RequestStore {
	if val := r.Context().Value(RequestStoreKey); val != nil {
		return val.(*RequestStore)
	}
	return nil
}

// GetRequestStoreFromContextIfPresent returns the request store of the context, or nil if it has none.
func GetRequestStoreFromContextIfPresent(ctx context.Context) *RequestStore {
	if val := ctx.Value(RequestStoreKey); val != nil {
		return val.(*RequestStore)
	}
	return nil
}

// WithRequestStore creates and populates the request store of the request, and makes its body re-readable.
func WithRequestStore(r *http.Request, w http.ResponseWriter) (context.Context, *http.Request, *RequestStore) {
	rs := &RequestStore{}
	rs.ResponseWriter = w
	ctx := context.WithValue(r.Context(), RequestStoreKey, rs)
	r = r.WithContext(ctx)
	rs.IsTLS = r.TLS != nil
	rs.Request = r
	populateRequestStore(r)
	rs.Start()
	port := GetRequestOrListenerPortNum(r)
	r = r.WithContext(context.WithValue(ctx, CurrentPortKey, port))
	if !rs.IsGRPC {
		rs.ReReader = CreateOrGetReReader(r.Body)
		r.Body = rs.ReReader
		rs.BodyLength = rs.ReReader.Length()
	}
	return ctx, r, rs
}

// populateRequestStore classifies the request (admin, probe, tunnel, gRPC, MCP, AI and the like) and records its details in the request store.
func populateRequestStore(r *http.Request) (context.Context, *RequestStore) {
	ctx := r.Context()
	var rs *RequestStore
	if val := ctx.Value(RequestStoreKey); val != nil {
		rs = val.(*RequestStore)
	} else {
		return nil, nil
	}
	isAdminRequest := CheckAdminRequest(r)
	rs.IsGRPC = r.ProtoMajor == 2 && (strings.HasPrefix(r.Header.Get(constants.HeaderContentType), "application/grpc"))
	rs.IsAdminRequest = isAdminRequest
	rs.IsVersionRequest = strings.HasPrefix(r.RequestURI, "/version")
	rs.IsLockerRequest = strings.HasPrefix(r.RequestURI, "/registry") && strings.Contains(r.RequestURI, "/locker")
	rs.IsMetricsRequest = strings.HasPrefix(r.RequestURI, "/metrics") || strings.HasPrefix(r.RequestURI, "/stats")
	rs.IsReminderRequest = strings.Contains(r.RequestURI, "/remember")
	rs.IsProbeRequest = global.Funcs.IsReadinessProbe(r) || global.Funcs.IsLivenessProbe(r)
	rs.IsHealthRequest = !isAdminRequest && strings.HasPrefix(r.RequestURI, "/health")
	rs.IsStatusRequest = !isAdminRequest && strings.HasPrefix(r.RequestURI, "/status")
	rs.IsDelayRequest = !isAdminRequest && strings.Contains(r.RequestURI, "/delay")
	rs.IsPayloadRequest = !isAdminRequest && !rs.IsGRPC && (strings.Contains(r.RequestURI, "/stream") || strings.Contains(r.RequestURI, "/payload"))
	rs.IsTunnelRequest = strings.HasPrefix(r.RequestURI, "/tunnel=") || !isAdminRequest && WillTunnel(r, rs)
	rs.IsTunnelConfigRequest = strings.HasPrefix(r.RequestURI, "/tunnels")
	rs.IsKnownNonTraffic = rs.IsProbeRequest || rs.IsReminderRequest || rs.IsHealthRequest ||
		rs.IsMetricsRequest || rs.IsVersionRequest || rs.IsLockerRequest ||
		rs.IsAdminRequest || rs.IsTunnelConfigRequest
	rs.IsH2C = r.ProtoMajor == 2 && !rs.IsGRPC
	rs.DownstreamAddr = r.RemoteAddr
	rs.RequestHost = r.Host
	rs.RequestURI = r.RequestURI
	rs.RequestQuery = r.URL.Query().Encode()
	rs.RequestMethod = r.Method
	rs.RequestProtocol = r.Proto
	rs.RequestHeaders = r.Header
	rs.IsMCP = strings.Contains(r.RequestURI, "/mcp/") || strings.HasSuffix(r.RequestURI, "/mcp") || strings.Contains(r.RequestURI, "/sse")
	rs.IsAI = strings.Contains(r.RequestURI, "/agent/")
	rs.IsClient = strings.Contains(r.RequestURI, "/client/")
	return ctx, rs
}

// WithRequestStoreForContext attaches an empty request store to the context.
func WithRequestStoreForContext(ctx context.Context) (context.Context, *RequestStore) {
	rs := &RequestStore{}
	ctx = context.WithValue(ctx, RequestStoreKey, rs)
	return ctx, rs
}

// Start records the start time of the request, the first time that it is called.
func (rs *RequestStore) Start() {
	if rs.startTime.IsZero() {
		rs.startTime = time.Now()
	}
}

// StartTime is when the request started, which is the time of its first byte as far as the server can tell. It is zero if
// the request was not started.
func (rs *RequestStore) StartTime() time.Time {
	return rs.startTime
}

// ReportTime adds the in-at, out-at and took headers to the response, only once per request.
func (rs *RequestStore) ReportTime(w http.ResponseWriter) {
	if !rs.endTime.IsZero() {
		return
	}
	rs.endTime = time.Now()
	startTime := rs.startTime.UTC().String()
	endTime := rs.endTime.UTC().String()
	took := rs.endTime.Sub(rs.startTime).String()
	if rs.IsTunnelRequest {
		w.Header().Add(fmt.Sprintf("%s-%d", constants.HeaderGotoInAt, rs.TunnelCount), startTime)
		w.Header().Add(fmt.Sprintf("%s-%d", constants.HeaderGotoOutAt, rs.TunnelCount), endTime)
		w.Header().Add(fmt.Sprintf("%s-%d", constants.HeaderGotoTook, rs.TunnelCount), took)
	} else if rs.ProxiedRequest {
		// the time that the proxy took to send the head of the response, and not to send all of it (Goto-Proxy-Took tells that)
		w.Header().Add(constants.HeaderGotoProxyInAt, startTime)
		w.Header().Add(constants.HeaderGotoProxyOutAt, endTime)
		w.Header().Add(constants.HeaderGotoProxyHeadTook, took)
	} else {
		w.Header().Add(constants.HeaderGotoInAt, startTime)
		w.Header().Add(constants.HeaderGotoOutAt, endTime)
		w.Header().Add(constants.HeaderGotoTook, took)
	}
}

// WithPort returns a context with the current port set.
func WithPort(ctx context.Context, port int) context.Context {
	return context.WithValue(ctx, CurrentPortKey, port)
}

// WithConn returns a context that carries the connection, its remote address and its local port as the current port.
func WithConn(ctx context.Context, conn net.Conn) context.Context {
	ctx = context.WithValue(ctx, RemoteAddrKey, conn.RemoteAddr().String())
	ctx = context.WithValue(ctx, ConnectionKey, conn)
	if localAddr := conn.LocalAddr(); localAddr != nil {
		if IsUnixAddr(localAddr) {
			if port := GetUDSPort(localAddr); port > 0 {
				ctx = context.WithValue(ctx, CurrentPortKey, port)
			}
		} else if port := GetPortFromAddress(localAddr.String()); port > 0 {
			ctx = context.WithValue(ctx, CurrentPortKey, port)
		}
	}
	return ctx
}

// GetRemoteAddr returns the remote address that the context carries, or empty if there is none.
func GetRemoteAddr(ctx context.Context) string {
	if addr := ctx.Value(RemoteAddrKey); addr != nil {
		return addr.(string)
	}
	return ""
}

// GetConn returns the connection that the context of the request carries, or nil if there is none.
func GetConn(r *http.Request) net.Conn {
	if conn := r.Context().Value(ConnectionKey); conn != nil {
		return conn.(net.Conn)
	}
	return nil
}

// SetSSE returns a context that is marked with the SSE protocol.
func SetSSE(ctx context.Context) context.Context {
	return context.WithValue(ctx, ProtocolKey, "SSE")
}

// IsSSE tells if the context is marked with the SSE protocol.
func IsSSE(ctx context.Context) bool {
	if val := ctx.Value(ProtocolKey); val != nil {
		return strings.EqualFold(val.(string), "SSE")
	}
	return false
}

// SetFilteredRequest marks the request as filtered in its request store.
func SetFilteredRequest(r *http.Request) {
	GetRequestStore(r).IsFilteredRequest = true
}

// GetInterceptResponseWriter returns the intercepting response writer saved in the request store of the request.
func GetInterceptResponseWriter(r *http.Request) interface{} {
	return GetRequestStore(r).InterceptResponseWriter
}

// GetTunnelCount returns the tunnel count recorded in the request store of the request.
func GetTunnelCount(r *http.Request) int {
	return GetRequestStore(r).TunnelCount
}

// SetTunnelCount records the tunnel count in the request store of the request.
func SetTunnelCount(r *http.Request, count int) {
	GetRequestStore(r).TunnelCount = count
}

// SetTunnelRequest marks the request as a tunnel request.
func SetTunnelRequest(r *http.Request) {
	GetRequestStore(r).IsTunnelRequest = true
}

// UnsetTunnelRequest clears the tunnel request mark of the request.
func UnsetTunnelRequest(r *http.Request) {
	GetRequestStore(r).IsTunnelRequest = false
}
