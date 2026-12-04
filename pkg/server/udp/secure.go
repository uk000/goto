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
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"goto/pkg/server/listeners"
	"io"
	"log"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/dtls/v3"
	"github.com/quic-go/quic-go"
)

const (
	// dtlsContentTypeHandshake is the first byte of a DTLS record that carries a handshake message, which is what the first
	// packet of a DTLS session is.
	dtlsContentTypeHandshake = 22
)

var (
	// defaultALPN is what QUIC listeners negotiate when no ALPN protocols are configured: QUIC can't do without one.
	defaultALPN = []string{"echo", "goto"}

	// handshakeTimeout is how long the handshake of a DTLS session can take.
	handshakeTimeout = 10 * time.Second
	// idleTimeout is how long a DTLS session, or a QUIC connection, can go without a packet before the server ends it.
	idleTimeout = 30 * time.Second
	// maxDTLSSessions is how many DTLS sessions a port has at a time. The packets of the clients that would be more are
	// dropped.
	maxDTLSSessions = 1024
	// socketBacklog is how many packets that the server did not read yet are kept for a QUIC server or a DTLS session.
	socketBacklog = 1024
)

// secureServer serves the socket of a udps listener with DTLS and QUIC at once. The first byte of a packet tells which of
// them it is for (the way that RFC 9443 has them told apart): a DTLS record starts with a byte from 20 to 63, and a QUIC
// packet with a byte from 64 on. Every packet is given to the QUIC server, or to the DTLS session of the client that sent
// it, which are both run over shares of the socket. The datagrams that come out of the sessions are handled as the ones of
// a plain UDP port are (the proxy of the port gets them if it has an upstream, and they are echoed with the Goto headers
// before them otherwise), and what is sent on a QUIC stream is echoed back on it, after the headers that are sent once.
type secureServer struct {
	cfg       listeners.UDPServeConfig
	dtlsOpts  []dtls.ServerOption
	transport *quic.Transport
	quicConn  *virtualConn

	// mu guards the fields that follow, and makes starting a goroutine of the server not race with stopping it
	mu        sync.Mutex
	stopped   bool
	sessions  map[string]*virtualConn
	dtlsConn  map[*dtls.Conn]struct{}
	quicConns map[*quic.Conn]struct{}
	wg        sync.WaitGroup
}

// serveSecure serves the socket of the udps listener with DTLS and QUIC, and gives what stops it.
func serveSecure(cfg listeners.UDPServeConfig) (func(), error) {
	if cfg.TLSConfig == nil {
		return nil, fmt.Errorf("no TLS config for the udps listener on port [%d]", cfg.Port)
	}
	if len(cfg.TLSConfig.Certificates) == 0 && cfg.TLSConfig.GetCertificate == nil {
		return nil, fmt.Errorf("no cert for the udps listener on port [%d]", cfg.Port)
	}
	dtlsOpts, err := dtlsOptions(cfg)
	if err != nil {
		return nil, err
	}
	s := &secureServer{
		cfg:       cfg,
		dtlsOpts:  dtlsOpts,
		sessions:  map[string]*virtualConn{},
		dtlsConn:  map[*dtls.Conn]struct{}{},
		quicConns: map[*quic.Conn]struct{}{},
	}
	s.quicConn = newVirtualConn(cfg.Conn, nil, socketBacklog, nil)
	s.transport = &quic.Transport{Conn: s.quicConn}
	listener, err := s.transport.Listen(quicTLSConfig(cfg), &quic.Config{
		EnableDatagrams:      true,
		MaxIdleTimeout:       idleTimeout,
		HandshakeIdleTimeout: 10 * time.Second,
	})
	if err != nil {
		s.quicConn.Close()
		return nil, fmt.Errorf("failed to start the QUIC server on port [%d]: %w", cfg.Port, err)
	}
	s.wg.Add(2)
	go s.acceptQUIC(listener)
	go s.readSocket()
	return s.stop, nil
}

// quicTLSConfig makes the TLS config of the QUIC server of the listener: QUIC takes TLS 1.3 only, and needs ALPN protocols.
func quicTLSConfig(cfg listeners.UDPServeConfig) *tls.Config {
	conf := cfg.TLSConfig.Clone()
	conf.MinVersion = tls.VersionTLS13
	if len(cfg.ALPN) > 0 {
		conf.NextProtos = append([]string(nil), cfg.ALPN...)
	} else if len(conf.NextProtos) == 0 {
		conf.NextProtos = append([]string(nil), defaultALPN...)
	}
	return conf
}

// dtlsOptions makes the options of the DTLS sessions of the listener from its TLS config.
func dtlsOptions(cfg listeners.UDPServeConfig) ([]dtls.ServerOption, error) {
	conf := cfg.TLSConfig
	opts := []dtls.ServerOption{}
	if len(conf.Certificates) > 0 {
		opts = append(opts, dtls.WithCertificates(conf.Certificates...))
	}
	switch conf.ClientAuth {
	case tls.RequestClientCert:
		opts = append(opts, dtls.WithClientAuth(dtls.RequestClientCert))
	case tls.RequireAnyClientCert:
		opts = append(opts, dtls.WithClientAuth(dtls.RequireAnyClientCert))
	case tls.VerifyClientCertIfGiven:
		opts = append(opts, dtls.WithClientAuth(dtls.VerifyClientCertIfGiven))
	case tls.RequireAndVerifyClientCert:
		opts = append(opts, dtls.WithClientAuth(dtls.RequireAndVerifyClientCert))
	default:
		opts = append(opts, dtls.WithClientAuth(dtls.NoClientCert))
	}
	if conf.ClientCAs != nil {
		opts = append(opts, dtls.WithClientCAs(conf.ClientCAs))
	}
	if len(cfg.ALPN) > 0 {
		opts = append(opts, dtls.WithSupportedProtocols(cfg.ALPN...))
	}
	return opts, nil
}

// sessionOptions gives the options of a DTLS session: the ones of the listener, and a getter of the cert that records the
// server name that the client asks for, which is what the handshake leaves no other trace of. The getter gives no cert
// when the listener has its own certs, which are then the ones that the session uses.
func (s *secureServer) sessionOptions(serverName *atomic.Pointer[string]) []dtls.ServerOption {
	getCert := s.cfg.TLSConfig.GetCertificate
	if len(s.cfg.TLSConfig.Certificates) > 0 {
		getCert = nil
	}
	opts := slices.Clone(s.dtlsOpts)
	return append(opts, dtls.WithGetCertificate(func(hello *dtls.ClientHelloInfo) (*tls.Certificate, error) {
		name := hello.ServerName
		serverName.Store(&name)
		if getCert == nil {
			return nil, nil
		}
		return getCert(&tls.ClientHelloInfo{ServerName: name})
	}))
}

// readSocket reads the packets of the socket, and gives each to the QUIC server or to a DTLS session, until the socket is closed.
func (s *secureServer) readSocket() {
	defer s.wg.Done()
	socket := s.cfg.Conn
	buff := make([]byte, maxPacketSize)
	for {
		n, client, err := socket.ReadFromUDP(buff)
		if err != nil {
			if s.isStopped() || errors.Is(err, net.ErrClosed) {
				return
			}
			log.Printf("[UDP Server: %d] Read error: %s\n", s.cfg.Port, err.Error())
			time.Sleep(readErrorDelay)
			continue
		}
		if n == 0 {
			continue
		}
		packet := datagram{data: append([]byte(nil), buff[:n]...), addr: client}
		switch first := buff[0]; {
		case first >= 20 && first <= 63:
			s.routeDTLS(packet)
		case first >= 64:
			s.quicConn.deliver(packet)
		}
	}
}

// routeDTLS gives the packet to the DTLS session of the client that sent it. A client that has none gets one if the packet
// begins a handshake, and the packet is dropped otherwise.
func (s *secureServer) routeDTLS(packet datagram) {
	key := packet.addr.String()
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	session := s.sessions[key]
	isNew := false
	if session == nil {
		if packet.data[0] != dtlsContentTypeHandshake || len(s.sessions) >= maxDTLSSessions {
			s.mu.Unlock()
			return
		}
		session = newVirtualConn(s.cfg.Conn, packet.addr, socketBacklog, func() { s.forgetSession(key) })
		s.sessions[key] = session
		isNew = true
		s.wg.Add(1)
	}
	s.mu.Unlock()
	session.deliver(packet)
	if isNew {
		go s.serveDTLS(session)
	}
}

// forgetSession drops the DTLS session of the client from the ones that the server has.
func (s *secureServer) forgetSession(key string) {
	s.mu.Lock()
	delete(s.sessions, key)
	s.mu.Unlock()
}

// serveDTLS does the handshake of a DTLS session with the client, and then handles the datagrams that the client sends
// until the client is gone.
func (s *secureServer) serveDTLS(session *virtualConn) {
	defer s.wg.Done()
	defer session.Close()
	var serverName atomic.Pointer[string]
	conn, err := dtls.ServerWithOptions(session, session.remote, s.sessionOptions(&serverName)...)
	if err != nil {
		log.Printf("[UDP Server: %d] DTLS session with [%s] failed: %s\n", s.cfg.Port, session.remote, err.Error())
		return
	}
	if !s.trackDTLS(conn) {
		conn.Close()
		return
	}
	defer s.untrackDTLS(conn)
	defer conn.Close()
	// The handshake is not done by the call that makes the connection, and what it finds out (the name that the client asks
	// for, its cert and the protocol that is agreed on) is told by the headers of the echoes, so it is done here.
	ctx, cancel := context.WithTimeout(context.Background(), handshakeTimeout)
	err = conn.HandshakeContext(ctx)
	cancel()
	if err != nil {
		log.Printf("[UDP Server: %d] DTLS handshake with [%s] failed: %s\n", s.cfg.Port, session.remote, err.Error())
		return
	}
	state, _ := conn.ConnectionState()
	var peer *x509.Certificate
	if len(state.PeerCertificates) > 0 {
		peer, _ = x509.ParseCertificate(state.PeerCertificates[0])
	}
	sni := ""
	if name := serverName.Load(); name != nil {
		sni = *name
	}
	id := secureIdentity(s.cfg, session.remote, protocolDTLS, sni, state.NegotiatedProtocol, peer)
	buff := make([]byte, maxPacketSize)
	reply := func(b []byte) error {
		_, err := conn.Write(b)
		return err
	}
	for {
		conn.SetReadDeadline(time.Now().Add(idleTimeout))
		n, err := conn.Read(buff)
		if err != nil {
			return
		}
		id.handle(buff[:n], reply)
	}
}

// trackDTLS remembers the connection so that it is closed when the server stops, and tells false if it already did.
func (s *secureServer) trackDTLS(conn *dtls.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return false
	}
	s.dtlsConn[conn] = struct{}{}
	return true
}

func (s *secureServer) untrackDTLS(conn *dtls.Conn) {
	s.mu.Lock()
	delete(s.dtlsConn, conn)
	s.mu.Unlock()
}

// acceptQUIC accepts the QUIC connections until the listener is closed.
func (s *secureServer) acceptQUIC(listener *quic.Listener) {
	defer s.wg.Done()
	for {
		conn, err := listener.Accept(context.Background())
		if err != nil {
			return
		}
		if !s.trackQUIC(conn) {
			conn.CloseWithError(0, "server stopped")
			return
		}
		go s.serveQUIC(conn)
	}
}

// trackQUIC remembers the connection so that it is closed when the server stops, and tells false if the server did stop.
// It also counts the connection in the goroutines that stopping waits for.
func (s *secureServer) trackQUIC(conn *quic.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return false
	}
	s.quicConns[conn] = struct{}{}
	s.wg.Add(1)
	return true
}

// serveQUIC echoes the datagrams and the streams of a QUIC connection until the connection is over.
func (s *secureServer) serveQUIC(conn *quic.Conn) {
	defer s.wg.Done()
	defer func() {
		s.mu.Lock()
		delete(s.quicConns, conn)
		s.mu.Unlock()
		conn.CloseWithError(0, "")
	}()
	ctx := conn.Context()
	remote := conn.RemoteAddr()
	state := conn.ConnectionState().TLS
	var peer *x509.Certificate
	if len(state.PeerCertificates) > 0 {
		peer = state.PeerCertificates[0]
	}
	id := secureIdentity(s.cfg, remote, protocolQUIC, state.ServerName, state.NegotiatedProtocol, peer)
	var streams sync.WaitGroup
	defer streams.Wait()
	datagrams := make(chan struct{})
	go func() {
		defer close(datagrams)
		reply := conn.SendDatagram
		for {
			packet, err := conn.ReceiveDatagram(ctx)
			if err != nil {
				return
			}
			id.handle(packet, reply)
		}
	}()
	// the connection is over when no stream can be accepted, which the datagrams are then over with
	defer func() { <-datagrams }()
	for {
		stream, err := conn.AcceptStream(ctx)
		if err != nil {
			return
		}
		streams.Add(1)
		go func() {
			defer streams.Done()
			echoStream(stream, id)
		}()
	}
}

// echoStream sends the head of the Goto headers on the stream, and then everything that the client sends on the stream
// back on it, as it is, until the client is done sending. The head is sent once for the stream, as it is not a stream of
// packets: the client reads it up to the blank line, and what follows is its own data.
func echoStream(stream *quic.Stream, id *identity) {
	if _, err := stream.Write(id.head(time.Now())); err != nil {
		stream.CancelRead(0)
		stream.CancelWrite(0)
		return
	}
	if _, err := io.Copy(stream, stream); err != nil {
		stream.CancelRead(0)
		stream.CancelWrite(0)
		return
	}
	stream.Close()
}

// isStopped tells whether the server was stopped.
func (s *secureServer) isStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

// stop ends all the sessions and connections of the server, closes the socket, and waits for the server to be done with it.
func (s *secureServer) stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	dtlsConns := make([]*dtls.Conn, 0, len(s.dtlsConn))
	for c := range s.dtlsConn {
		dtlsConns = append(dtlsConns, c)
	}
	quicConns := make([]*quic.Conn, 0, len(s.quicConns))
	for c := range s.quicConns {
		quicConns = append(quicConns, c)
	}
	sessions := make([]*virtualConn, 0, len(s.sessions))
	for _, session := range s.sessions {
		sessions = append(sessions, session)
	}
	s.mu.Unlock()

	for _, c := range quicConns {
		c.CloseWithError(0, "server stopped")
	}
	// ends the QUIC server, which is done with the share of the socket then
	s.transport.Close()
	s.quicConn.Close()
	for _, c := range dtlsConns {
		c.Close()
	}
	for _, session := range sessions {
		session.Close()
	}
	s.cfg.Conn.Close()
	s.wg.Wait()
}
