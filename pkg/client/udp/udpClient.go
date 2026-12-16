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

// Package udpclient is the UDP client of the server, which sends a UDP packet to a destination that the API call asks for,
// and reports what comes back. The packet goes as it is (udp), or over DTLS or QUIC (udps). The destination can be another
// goto instance, whose UDP echo answers with its identity headers (see the UDP server).
package udpclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"goto/pkg/constants"
	"goto/pkg/global"
	"goto/pkg/server/middleware"
	gototls "goto/pkg/tls"
	"goto/pkg/types"
	"goto/pkg/util"
	"goto/pkg/util/payload"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"golang.org/x/net/http/httpguts"
)

const (
	// DefaultTimeout is how long a call waits for the response, unless the spec says otherwise.
	DefaultTimeout = 5 * time.Second
	// maxPayloadSize is the most that a UDP datagram carries over IPv4 (65535 less the headers of UDP and IP).
	maxPayloadSize = 65507
	// maxResponseSize is the size of the buffer that a response is read into.
	maxResponseSize = 65535

	// headEnd ends each line of the head of a packet, and the head itself when it is on a line of its own. A packet is made as
	// the UDP server makes its echo: the headers as lines of "Name: value", the blank line, and the payload as it is.
	headEnd = "\r\n"

	// The transports of a call. A destination with the scheme udps is called with DTLS unless the spec asks for QUIC.
	protocolUDP  = "UDP"
	protocolDTLS = "DTLS"
	protocolQUIC = "QUIC"

	// StatusNoResponse is the status of a call that got no response, which is a timeout, or a handshake that failed.
	StatusNoResponse = http.StatusBadGateway
	// StatusUnhealthy is the status of a call whose destination can't be reached or refused the packet (the port is closed).
	StatusUnhealthy = http.StatusServiceUnavailable
)

// Middleware has the routes of the UDP client, which are added to the router of the /client path (see the client package).
var Middleware = middleware.NewMiddleware("client-udp", setRoutes, nil)

// setRoutes registers the UDP invoke/call endpoint on the router of the /client path.
func setRoutes(clientRouter *mux.Router) {
	util.AddRoute(clientRouter, "/udp/{q:invoke|call}", invokeUDP, "GET", "POST", "PUT", "OPTIONS")
}

// CallSpec is what the API call asks the client to do: send the packet Count times to the destination, each time from a
// socket (and a connection, for udps) of its own, and wait for the response.
type CallSpec struct {
	// URL is the destination: a host name or an IP address, with the port (host:port, [::1]:port) unless the port is given
	// by Port. The scheme is udp:// for a packet that goes as it is, and udps:// for one that is encrypted. Without a scheme
	// the destination is a udp one, unless TLS is set.
	URL  string `json:"url" yaml:"url"`
	Port int    `json:"port" yaml:"port"`
	// Payload is what follows the headers in the packet. It is sent as text.
	Payload string `json:"payload" yaml:"payload"`
	Count   int    `json:"count" yaml:"count"`
	// RequestID adds a x-request-id header with an ID that is made for each call, and is reported in the results.
	RequestID bool `json:"requestID" yaml:"requestID"`
	// Timeout is how long a call waits for the response, as a duration (500ms, 2s). It is DefaultTimeout when it is not set.
	// It is for the whole call, which has the handshake of a udps one.
	Timeout string `json:"timeout" yaml:"timeout"`
	// Headers are the client headers that are added to the ones that the client sends (Add), copied from the request
	// of the API call (Forward), or taken away from the ones that it sends (Remove).
	Headers *types.HeadersConfig `json:"headers" yaml:"headers"`

	// TLS makes a call to a destination that has no scheme a udps one (the scheme udps:// does it on its own).
	TLS bool `json:"tls" yaml:"tls"`
	// Protocol is dtls (the default) or quic, for a udps destination. QUIC sends the packet as a datagram, or on a stream
	// if Stream is set: a datagram is no more than about a thousand bytes, and the UDP proxy of the destination only has
	// the datagrams.
	Protocol string `json:"protocol" yaml:"protocol"`
	Stream   bool   `json:"stream" yaml:"stream"`
	// VerifyTLS verifies the cert of the destination against the root CAs of the server, which is not done unless it is set.
	VerifyTLS bool `json:"verifyTLS" yaml:"verifyTLS"`
	// Authority is the name to ask the destination for, and to verify its cert for, if it is not the host of the URL.
	// NoSNI asks for none (not possible for a host name with VerifyTLS, which has no name to verify the cert for then).
	Authority string `json:"authority" yaml:"authority"`
	NoSNI     bool   `json:"noSNI" yaml:"noSNI"`
	// ClientCert is the name of a cert that was uploaded to the server, which is presented to the destination.
	ClientCert string `json:"clientCert" yaml:"clientCert"`
	// ALPN has the protocols to offer. Only Protos is used. A QUIC call offers echo and goto if there are none, as QUIC
	// can't do without any.
	ALPN *gototls.ALPN `json:"alpn" yaml:"alpn"`

	addr       *net.UDPAddr
	timeout    time.Duration
	protocol   string
	tlsConfig  *tls.Config
	clientCert string
}

// CallResult is what a call got: the response, or the reason that there was none.
type CallResult struct {
	Call int `json:"call"`
	// Status is 200 for a call that got a response, 503 (StatusUnhealthy) for one whose destination can't be reached or
	// refused the packet, which is what a port that nothing listens on does, and 502 (StatusNoResponse) for one that got no
	// response in time, or whose handshake failed.
	Status     int    `json:"status"`
	Protocol   string `json:"protocol"`
	RequestID  string `json:"requestID,omitempty"`
	LocalAddr  string `json:"localAddr,omitempty"`
	RemoteAddr string `json:"remoteAddr,omitempty"`
	// SentHeaders are the client headers that the packet had, and SentSize is the size of the packet, which is the size of
	// its headers and the payload.
	SentHeaders map[string][]string `json:"sentHeaders,omitempty"`
	SentSize    int                 `json:"sentSize"`
	// ServerCert is what the handshake of a udps call found out about the destination (its cert, and the name and the ALPN
	// protocol that were agreed on).
	ServerCert     string `json:"serverCert,omitempty"`
	NegotiatedALPN string `json:"negotiatedALPN,omitempty"`
	// Headers are the identity headers that the response has before its payload, if it has them, which is the case of the
	// echo of a goto instance. The response of any other server has none, and is all payload.
	Headers map[string][]string `json:"headers,omitempty"`
	// Payload is what the response has after its headers, as text, or as base64 if it is not text (Base64 is set then).
	Payload string `json:"payload"`
	Base64  bool   `json:"base64,omitempty"`
	// Size is the size of the whole response, and Echoed tells that its payload is the packet that was sent, which is what
	// the echo of a UDP server is.
	Size   int  `json:"size"`
	Echoed bool `json:"echoed"`
	// Took is the time between starting the call and receiving the response.
	Took string `json:"took"`
	// Error is why there is no response.
	Error string `json:"error,omitempty"`
}

// CallResults is what the calls of a spec got.
type CallResults struct {
	URL string `json:"url"`
	// Address is the destination, as the URL resolved to it.
	Address string `json:"address"`
	// ClientCert is the cert that the calls presented, if the spec has one.
	ClientCert string        `json:"clientCert,omitempty"`
	Results    []*CallResult `json:"results"`
}

// Statuses gives the status of each call.
func (r *CallResults) Statuses() []int {
	statuses := make([]int, len(r.Results))
	for i, result := range r.Results {
		statuses[i] = result.Status
	}
	return statuses
}

// Status is the status of the calls together: 200 if they all got a response, else the worse of the failures, which is
// 503 for a destination that can't be reached or refuses the packets, before 502 for a call that got no response.
func (r *CallResults) Status() int {
	status := http.StatusOK
	for _, result := range r.Results {
		switch {
		case result.Status == StatusUnhealthy:
			return StatusUnhealthy
		case result.Status != http.StatusOK:
			status = result.Status
		}
	}
	return status
}

// header is a header of the head of a packet.
type header struct {
	name  string
	value string
}

// head is the headers of a packet, in the order that they are sent. It is what the headers config adds to, and takes
// from, and the headers of the request of the API call are copied to.
type head []header

func (h *head) Add(name, value string) {
	*h = append(*h, header{name, value})
}

func (h *head) Del(name string) {
	*h = slices.DeleteFunc(*h, func(e header) bool { return strings.EqualFold(e.name, name) })
}

// validate checks that the headers can be told apart in the head of a packet: a name that has a character that a header
// can't have, or a value that has a line break, would end the line that it is on, and make a header of the rest.
func (h head) validate() error {
	for _, e := range h {
		if !httpguts.ValidHeaderFieldName(e.name) {
			return fmt.Errorf("invalid header name [%s]", e.name)
		}
		if !httpguts.ValidHeaderFieldValue(e.value) {
			return fmt.Errorf("invalid value for header [%s]", e.name)
		}
	}
	return nil
}

// bytes is the head as it goes before the payload.
func (h head) bytes() []byte {
	var b strings.Builder
	for _, e := range h {
		b.WriteString(e.name + ": " + e.value + headEnd)
	}
	b.WriteString(headEnd)
	return []byte(b.String())
}

// asMap gives the headers by name, as the results report them.
func (h head) asMap() map[string][]string {
	m := map[string][]string{}
	for _, e := range h {
		m[e.name] = append(m[e.name], e.value)
	}
	return m
}

// requestError is what stops the whole request, as what the spec asks for can't be sent. It is not the failure of a call,
// which is told by its result.
type requestError struct{ error }

func (e *requestError) Unwrap() error { return e.error }

// prepare checks the spec, resolves the destination, and makes the TLS settings of a udps call.
func (c *CallSpec) prepare() error {
	host, port, secure, err := c.destination()
	if err != nil {
		return err
	}
	c.addr, err = net.ResolveUDPAddr("udp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("failed to resolve [%s]: %w", host, err)
	}
	if c.Count < 0 {
		return fmt.Errorf("invalid count [%d]", c.Count)
	}
	if c.Count == 0 {
		c.Count = 1
	}
	c.timeout = DefaultTimeout
	if c.Timeout != "" {
		if c.timeout, err = time.ParseDuration(c.Timeout); err != nil || c.timeout <= 0 {
			return fmt.Errorf("invalid timeout [%s]", c.Timeout)
		}
	}
	c.protocol = protocolUDP
	protocol := strings.ToUpper(strings.TrimSpace(c.Protocol))
	switch {
	case !secure && protocol != "":
		return fmt.Errorf("protocol [%s] is for a udps destination, and [%s] is not one", c.Protocol, c.URL)
	case secure && (protocol == "" || protocol == protocolDTLS):
		c.protocol = protocolDTLS
	case secure && protocol == protocolQUIC:
		c.protocol = protocolQUIC
	case secure:
		return fmt.Errorf("invalid protocol [%s]: want dtls or quic", c.Protocol)
	}
	if c.Stream && c.protocol != protocolQUIC {
		return errors.New("stream is for the calls that use quic")
	}
	if secure {
		return c.prepareTLS(host)
	}
	return nil
}

// destination gives the host and the port of the URL, which has the port, or leaves it for the Port of the spec, and tells
// whether the destination is a udps one.
func (c *CallSpec) destination() (string, int, bool, error) {
	dest := strings.TrimSpace(c.URL)
	if dest == "" {
		return "", 0, false, errors.New("url is required")
	}
	secure := c.TLS
	if scheme, rest, found := strings.Cut(dest, "://"); found {
		switch strings.ToLower(scheme) {
		case "udp":
			if c.TLS {
				return "", 0, false, errors.New("tls is set for a udp destination: use udps")
			}
			secure = false
		case "udps":
			secure = true
		default:
			return "", 0, false, fmt.Errorf("unsupported scheme [%s]: use udp or udps", scheme)
		}
		dest = rest
	}
	u, err := url.Parse("udp://" + dest)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || (u.Path != "" && u.Path != "/") {
		return "", 0, false, fmt.Errorf("invalid destination [%s]: want host:port or ip:port", c.URL)
	}
	port := c.Port
	if p := u.Port(); p != "" {
		urlPort, err := strconv.Atoi(p)
		if err != nil {
			return "", 0, false, fmt.Errorf("invalid port [%s]", p)
		}
		if port != 0 && port != urlPort {
			return "", 0, false, fmt.Errorf("port [%d] is not the port of the url [%d]", port, urlPort)
		}
		port = urlPort
	}
	if port == 0 {
		return "", 0, false, fmt.Errorf("port is required for [%s]", c.URL)
	}
	if port < 1 || port > 65535 {
		return "", 0, false, fmt.Errorf("invalid port [%d]", port)
	}
	return u.Hostname(), port, secure, nil
}

// prepareTLS makes the TLS settings of the calls: the name to ask for, the verification of the cert of the destination, the
// cert to present, and the protocols to offer.
func (c *CallSpec) prepareTLS(host string) error {
	name := host
	if c.Authority != "" {
		name = c.Authority
		if h, _, err := net.SplitHostPort(c.Authority); err == nil {
			name = h
		}
	}
	if c.NoSNI && net.ParseIP(name) == nil {
		if c.VerifyTLS {
			return errors.New("noSNI can't be used with verifyTLS for a host name: there is no name left to verify the cert for")
		}
		name = ""
	}
	c.tlsConfig = &tls.Config{
		ServerName:         name,
		InsecureSkipVerify: !c.VerifyTLS,
		RootCAs:            gototls.RootCAs,
	}
	if c.ALPN != nil && len(c.ALPN.Protos) > 0 {
		c.tlsConfig.NextProtos = slices.Clone(c.ALPN.Protos)
	} else if c.protocol == protocolQUIC {
		c.tlsConfig.NextProtos = []string{"echo", "goto"}
	}
	if c.ClientCert != "" {
		certs, err := gototls.GetCerts(c.ClientCert)
		if err == nil && len(certs) == 0 {
			err = fmt.Errorf("client cert [%s] is not uploaded", c.ClientCert)
		}
		if err != nil {
			log.Printf("UDP Client: [ERROR] Client Certificate Name given but Certificate not uploaded")
			return err
		}
		for _, cert := range certs {
			if cert != nil {
				c.tlsConfig.Certificates = append(c.tlsConfig.Certificates, *cert)
			}
		}
		if len(c.tlsConfig.Certificates) > 0 {
			c.tlsConfig.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
				return &c.tlsConfig.Certificates[0], nil
			}
		}
		if leaf := gototls.IdentifyLeaf(certs); leaf != nil {
			c.clientCert = certSummary("", leaf, c.tlsConfig.ServerName, "")
		}
	}
	return nil
}

// certSummary is what the results tell of a cert: its subject, names and issuer, with the name that was asked for and the
// ALPN protocol that was agreed on, as the summaries of the certs of the HTTP client are.
func certSummary(remote string, cert *x509.Certificate, sni, alpn string) string {
	pci := gototls.NewPeerCertInfo(remote)
	pci.SNI = sni
	pci.NegotiatedALPN = alpn
	if cert != nil {
		pci.Subject = gototls.SubjectToString(cert)
		pci.Issuer = gototls.IssuerToString(cert)
		pci.DNSNames = cert.DNSNames
		for _, uri := range cert.URIs {
			pci.URIs = append(pci.URIs, uri.String())
		}
	}
	return pci.Summary()
}

// prepareHead makes the client headers of the packet of a call: the ones that every call of the client has, the ones that
// are copied from the request of the API call, and the ones that the spec adds, less the ones that it takes away. The ones
// the spec adds are in the order of their names, as they are given as a map.
func (c *CallSpec) prepareHead(r *http.Request) (head, string, error) {
	h := head{{"User-Agent", global.Self.HostLabel}}
	if c.tlsConfig != nil {
		h.Add(constants.HeaderGotoClientTLS, "true")
		h.Add(constants.HeaderGotoClientMTLS, strconv.FormatBool(c.ClientCert != ""))
	} else {
		h.Add(constants.HeaderGotoClientTLS, "false")
	}
	requestID := ""
	if c.RequestID {
		requestID = uuid.New().String()
		h.Add("x-request-id", requestID)
	}
	if c.Headers != nil {
		if r != nil {
			types.ForwardHeaders(r.Header, &h, slices.Values(c.Headers.Forward))
		}
		names := make([]string, 0, len(c.Headers.Add))
		for name := range c.Headers.Add {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			h.Add(name, c.Headers.Add[name])
		}
		for _, name := range c.Headers.Remove {
			h.Del(name)
		}
	}
	return h, requestID, h.validate()
}

// Invoke sends the packet Count times to the destination, each time from a socket of its own, and collects what comes back.
// What stops it is a spec that can't be used, a destination that can't be resolved, or a packet that can't be sent. A call
// that gets no response, or gets a refusal, is told by its result, which has its status.
func (c *CallSpec) Invoke(r *http.Request) (*CallResults, error) {
	if err := c.prepare(); err != nil {
		return nil, err
	}
	callResults := &CallResults{URL: c.URL, Address: c.addr.String(), ClientCert: c.clientCert}
	for i := 1; i <= c.Count; i++ {
		h, requestID, err := c.prepareHead(r)
		if err != nil {
			return nil, err
		}
		packet := append(h.bytes(), c.Payload...)
		if len(packet) > maxPayloadSize {
			return nil, fmt.Errorf("packet is too large: the headers and the payload are %d bytes, and a UDP packet has up to %d", len(packet), maxPayloadSize)
		}
		result := &CallResult{Call: i, Protocol: c.protocol, RequestID: requestID, RemoteAddr: c.addr.String(), SentHeaders: h.asMap(), SentSize: len(packet)}
		callResults.Results = append(callResults.Results, result)
		if err := c.call(packet, result); err != nil {
			return nil, err
		}
	}
	return callResults, nil
}

// call sends the packet, and waits for the response. It gives the error of what can't be sent, and has the result tell of
// what can't be received.
func (c *CallSpec) call(packet []byte, result *CallResult) error {
	start := time.Now()
	deadline := start.Add(c.timeout)
	var response []byte
	var err error
	switch c.protocol {
	case protocolDTLS:
		response, err = c.callDTLS(packet, result, deadline)
	case protocolQUIC:
		response, err = c.callQUIC(packet, result, deadline)
	default:
		response, err = c.callUDP(packet, result, deadline)
	}
	result.Took = time.Since(start).String()
	var reqErr *requestError
	if errors.As(err, &reqErr) {
		return reqErr.error
	}
	if err != nil {
		result.Status = failureStatus(err)
		if isTimeout(err) {
			result.Error = fmt.Sprintf("no response in %s", c.timeout)
		} else {
			result.Error = err.Error()
		}
		return nil
	}
	result.Status = http.StatusOK
	result.Size = len(response)
	headers, payload := splitHead(response)
	result.Headers = headers
	result.Echoed = string(payload) == string(packet)
	if utf8.Valid(payload) {
		result.Payload = string(payload)
	} else {
		result.Payload = base64.StdEncoding.EncodeToString(payload)
		result.Base64 = true
	}
	return nil
}

// callUDP sends the packet from a new socket as it is, and gives the response.
func (c *CallSpec) callUDP(packet []byte, result *CallResult, deadline time.Time) ([]byte, error) {
	conn, err := net.DialUDP("udp", nil, c.addr)
	if err != nil {
		return nil, &requestError{fmt.Errorf("failed to open a connection to [%s]: %w", c.addr, err)}
	}
	defer conn.Close()
	result.LocalAddr = conn.LocalAddr().String()
	conn.SetDeadline(deadline)
	if _, err := conn.Write(packet); err != nil {
		return nil, &requestError{fmt.Errorf("failed to send the packet to [%s]: %w", c.addr, err)}
	}
	buf := make([]byte, maxResponseSize)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

// isTimeout tells whether the error is that something took longer than the call has.
func isTimeout(err error) bool {
	var netErr net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout()
}

// failureStatus is the status of a call that failed with the error: 503 if the destination can't be reached, or refused
// the packet (which the system tells for a UDP socket that is connected to the destination), and 502 for the others,
// which is no response in time, or a handshake that failed.
func failureStatus(err error) int {
	for _, errno := range []syscall.Errno{syscall.ECONNREFUSED, syscall.EHOSTUNREACH, syscall.ENETUNREACH, syscall.EHOSTDOWN, syscall.ENETDOWN} {
		if errors.Is(err, errno) {
			return StatusUnhealthy
		}
	}
	return StatusNoResponse
}

// splitHead splits a response into the identity headers that a goto instance puts before the payload of its echo, and the
// payload. A response has them when it begins with a Via-Goto header and has a blank line after the headers, and it is all
// payload when it does not: that is what the response of any other server is.
func splitHead(response []byte) (map[string][]string, []byte) {
	text := string(response)
	if !strings.HasPrefix(strings.ToLower(text), strings.ToLower(constants.HeaderViaGoto)+": ") {
		return nil, response
	}
	end := strings.Index(text, headEnd+headEnd)
	if end < 0 {
		return nil, response
	}
	headers := map[string][]string{}
	for _, line := range strings.Split(text[:end], headEnd) {
		name, value, found := strings.Cut(line, ": ")
		if !found || !httpguts.ValidHeaderFieldName(name) {
			return nil, response
		}
		headers[name] = append(headers[name], value)
	}
	return headers, response[end+2*len(headEnd):]
}

// invokeUDP is the UDP client invoke API: it parses the call spec from the body, invokes it, and replies with the results as
// YAML, or as JSON if the request accepts it, as the HTTP client does. The status of the reply is 200 if all the calls got a
// response, and is 503 or 502 (see CallResult) if not, with the results in the body all the same. The Via-Goto headers of
// the responses are added to the ones of the reply.
func invokeUDP(w http.ResponseWriter, r *http.Request) {
	rs := util.GetRequestStore(r)
	call := &CallSpec{}
	err := payload.ReadJsonOrYamlPayloadFromBody(r.Body, call)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		msg := fmt.Sprintf("[UDP Client] Failed to parse call spec with error: %s", err.Error())
		fmt.Fprintln(w, msg)
		util.AddLogMessage(msg, r)
		return
	}
	log.Printf("UDP Client: Invoking [%s], Port: [%d], Count: [%d], TLS: [%t], Protocol: [%s]\n", call.URL, call.Port, call.Count, call.TLS, call.Protocol)
	callResults, err := call.Invoke(r)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		msg := fmt.Sprintf("[UDP Client] Failed to invoke URL [%s] with error: %s", call.URL, err.Error())
		fmt.Fprintln(w, msg)
		util.AddLogMessage(msg, r)
		return
	}
	for _, cr := range callResults.Results {
		if cr.Error != "" {
			util.AddLogMessage(fmt.Sprintf("Call [%d] to [%s] over %s failed with status [%d]: %s", cr.Call, callResults.Address, cr.Protocol, cr.Status, cr.Error), r)
			continue
		}
		util.AddLogMessage(fmt.Sprintf("Call [%d] to [%s] over %s succeeded with a response of [%d] bytes", cr.Call, callResults.Address, cr.Protocol, cr.Size), r)
		for _, v := range cr.Headers[constants.HeaderViaGoto] {
			if v != "" {
				rs.ViaGotos = append(rs.ViaGotos, v)
			}
		}
	}
	w.Header().Add(constants.HeaderGotoUpstreamStatus, util.ToJSONText(callResults.Statuses()))
	// the status is written before the body, which is after the headers that have to go with it
	if util.IsAcceptJSON(r) {
		w.Header().Add(constants.HeaderContentType, constants.ContentTypeJSON)
		w.WriteHeader(callResults.Status())
		payload.WriteJson(w, callResults)
	} else {
		w.Header().Add(constants.HeaderContentType, constants.ContentTypeYAML)
		w.WriteHeader(callResults.Status())
		payload.WriteYaml(w, callResults)
	}
}
