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

package udp

import (
	"bytes"
	"crypto/x509"
	"goto/pkg/constants"
	"goto/pkg/global"
	udpproxy "goto/pkg/proxy/udp"
	"goto/pkg/server/listeners"
	gototls "goto/pkg/tls"
	"log"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	protocolUDP  = "UDP"
	protocolDTLS = "DTLS"
	protocolQUIC = "QUIC"

	// echoStatus is the Goto-Response-Status of an echo, as the HTTP echo has it. UDP has no status, and an echo that is sent
	// is a success.
	echoStatus = "200"

	// headEnd ends each line of the head of a response, and the head itself when it is on a line of its own. The head is the
	// Goto headers, each as a line of "Name: value", as the head of an HTTP response has them. What follows it is what the
	// client sent, as it was sent.
	headEnd = "\r\n"
)

// identity is what the headers of a response tell about the connection that a packet came in on: the client, the protocol
// that it speaks, and what the TLS handshake of an encrypted one found out.
//
// An identity is made out of what the server was given when the listener was opened, and what the handshake found out, and
// not out of the listener: the listener is locked while it waits for the server to stop, so a server that asks the
// listener for something can't be stopped.
type identity struct {
	port     int
	client   net.Addr
	protocol string
	secure   bool
	mtls     bool
	sni      string
	// the summaries of the certs of the server and of the client, as the headers of an HTTP response give them
	serverCert string
	clientCert string
}

// header is a name and a value of the head of a response.
type header struct {
	name  string
	value string
}

// plainIdentity is the identity of a client of a plain UDP port.
func plainIdentity(port int, client net.Addr) *identity {
	return &identity{port: port, client: client, protocol: protocolUDP}
}

// secureIdentity makes the identity of a client of a udps port, whose handshake is done. The client cert is not set when
// the client didn't present one, and the summary of the client says what else the handshake found out (SNI and ALPN),
// as the one of an HTTP request does.
func secureIdentity(cfg listeners.UDPServeConfig, client net.Addr, protocol, sni, alpn string, peer *x509.Certificate) *identity {
	pci := gototls.NewPeerCertInfo(client.String())
	pci.SNI = sni
	pci.NegotiatedALPN = alpn
	if peer != nil {
		pci.Subject = gototls.SubjectToString(peer)
		pci.Issuer = gototls.IssuerToString(peer)
		pci.DNSNames = peer.DNSNames
		for _, uri := range peer.URIs {
			pci.URIs = append(pci.URIs, uri.String())
		}
	}
	return &identity{
		port:       cfg.Port,
		client:     client,
		protocol:   protocol,
		secure:     true,
		mtls:       cfg.MTLS,
		sni:        sni,
		serverCert: cfg.ServerCert,
		clientCert: pci.Summary(),
	}
}

// headers gives the identity headers that an HTTP response of the server has (the ones of its echo, which are what a UDP
// response can have: it has no request, no upstream and no delay to tell about). The times are when the packet was received, and when
// the response is sent.
func (s *identity) headers(received, sent time.Time) []header {
	label := listeners.GetListenerLabelForPort(s.port) + "(" + s.protocol + ")"
	h := []header{
		{constants.HeaderViaGoto, label},
		{constants.HeaderGotoRemoteAddress, s.client.String()},
		{constants.HeaderGotoPort, strconv.Itoa(s.port)},
		{constants.HeaderGotoMTLS, strconv.FormatBool(s.mtls)},
		{constants.HeaderGotoTLS, strconv.FormatBool(s.secure)},
	}
	if s.secure {
		h = append(h,
			header{constants.HeaderGotoSNI, s.sni},
			header{constants.HeaderGotoClientCert, s.clientCert},
			header{constants.HeaderGotoServerCert, s.serverCert})
	}
	return append(h,
		header{constants.HeaderGotoHost, global.Self.HostLabel},
		header{constants.HeaderGotoProtocol, s.protocol},
		header{constants.HeaderGotoResponseStatus, echoStatus},
		header{constants.HeaderGotoInAt, received.UTC().String()},
		header{constants.HeaderGotoOutAt, sent.UTC().String()},
		header{constants.HeaderGotoTook, sent.Sub(received).String()})
}

// head is the head of a response to a packet that was received at the given time, as it goes before the payload.
func (s *identity) head(received time.Time) []byte {
	var b bytes.Buffer
	for _, h := range s.headers(received, time.Now()) {
		b.WriteString(h.name)
		b.WriteString(": ")
		b.WriteString(oneLine(h.value))
		b.WriteString(headEnd)
	}
	b.WriteString(headEnd)
	return b.Bytes()
}

// oneLine makes a value that has line breaks fit in the line of a header.
func oneLine(v string) string {
	if strings.ContainsAny(v, "\r\n") {
		return strings.NewReplacer("\r", " ", "\n", " ").Replace(v)
	}
	return v
}

// handle deals with a datagram of the client: the UDP proxy of the port gets it if the proxy has an upstream that is
// running, and the client gets what the upstream answers, as it is. Otherwise the datagram is echoed back, with the head
// of the Goto headers before it.
func (s *identity) handle(packet []byte, reply func([]byte) error) {
	received := time.Now()
	if udpproxy.HandlePacket(s.port, s.client, packet, reply) {
		return
	}
	s.echo(packet, received, reply)
}

// echo sends the packet back to the client with the head before it. If that can't be sent, which is the case for a packet
// that has no room for the head (it fills a datagram of its own, or of the QUIC connection), the packet is sent as it is:
// it is better echoed without the headers than not echoed.
func (s *identity) echo(packet []byte, received time.Time, reply func([]byte) error) {
	err := reply(append(s.head(received), packet...))
	if err != nil {
		if err = reply(packet); err == nil {
			log.Printf("[UDP Server: %d] Echoed [%d] bytes to [%s] without the headers, as they would not fit with them\n", s.port, len(packet), s.client)
			return
		}
		log.Printf("[UDP Server: %d] Failed to echo [%d] bytes to [%s]: %s\n", s.port, len(packet), s.client, err.Error())
	} else if global.Flags.EnableServerLogs {
		log.Printf("[UDP Server: %d] Echoed [%d] bytes to [%s] over %s\n", s.port, len(packet), s.client, s.protocol)
	}
}
