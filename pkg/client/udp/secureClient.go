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

package udpclient

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/pion/dtls/v3"
	"github.com/quic-go/quic-go"
)

// maxStreamResponse is the most that is read from a QUIC stream: the echo of the packet that was sent has the headers of
// the destination before it.
const maxStreamResponse = 1 << 20

// connectedConn makes a UDP socket that is connected to its destination a net.PacketConn, which is what the DTLS client
// takes. The socket that dtls.Dial makes is not a connected one, so the system doesn't tell it when the destination refuses
// its packets (the port is closed), which a connected one is told of, as an error of its next read.
type connectedConn struct{ *net.UDPConn }

func (c connectedConn) ReadFrom(b []byte) (int, net.Addr, error) {
	n, err := c.UDPConn.Read(b)
	return n, c.UDPConn.RemoteAddr(), err
}

func (c connectedConn) WriteTo(b []byte, _ net.Addr) (int, error) {
	return c.UDPConn.Write(b)
}

// callDTLS does the handshake with the destination from a new socket, sends the packet in a datagram of the session, and
// gives the datagram that comes back. The deadline is for all of it.
func (c *CallSpec) callDTLS(packet []byte, result *CallResult, deadline time.Time) ([]byte, error) {
	udpConn, err := net.DialUDP("udp", nil, c.addr)
	if err != nil {
		return nil, &requestError{fmt.Errorf("failed to open a connection to [%s]: %w", c.addr, err)}
	}
	result.LocalAddr = udpConn.LocalAddr().String()
	opts := []dtls.ClientOption{
		dtls.WithInsecureSkipVerify(c.tlsConfig.InsecureSkipVerify),
		dtls.WithServerName(c.tlsConfig.ServerName),
	}
	if !c.tlsConfig.InsecureSkipVerify {
		opts = append(opts, dtls.WithRootCAs(c.tlsConfig.RootCAs))
	}
	if len(c.tlsConfig.Certificates) > 0 {
		opts = append(opts, dtls.WithCertificates(c.tlsConfig.Certificates...))
	}
	if len(c.tlsConfig.NextProtos) > 0 {
		opts = append(opts, dtls.WithSupportedProtocols(c.tlsConfig.NextProtos...))
	}
	conn, err := dtls.ClientWithOptions(connectedConn{udpConn}, c.addr, opts...)
	if err != nil {
		udpConn.Close()
		return nil, &requestError{fmt.Errorf("failed to set up the DTLS connection to [%s]: %w", c.addr, err)}
	}
	// the DTLS connection closes the socket
	defer conn.Close()
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	if err := conn.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	state, _ := conn.ConnectionState()
	var leaf *x509.Certificate
	if len(state.PeerCertificates) > 0 {
		leaf, _ = x509.ParseCertificate(state.PeerCertificates[0])
	}
	result.NegotiatedALPN = state.NegotiatedProtocol
	result.ServerCert = certSummary(c.addr.String(), leaf, c.tlsConfig.ServerName, state.NegotiatedProtocol)
	conn.SetDeadline(deadline)
	if _, err := conn.Write(packet); err != nil {
		return nil, err
	}
	buf := make([]byte, maxResponseSize)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

// callQUIC connects to the destination with QUIC from a new socket, sends the packet in a datagram, or on a stream, and
// gives what comes back, which is a datagram, or what the destination sends on the stream until it is done. The deadline is
// for all of it.
func (c *CallSpec) callQUIC(packet []byte, result *CallResult, deadline time.Time) ([]byte, error) {
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	conn, err := quic.DialAddr(ctx, c.addr.String(), c.tlsConfig.Clone(), &quic.Config{
		EnableDatagrams:      true,
		HandshakeIdleTimeout: time.Until(deadline),
	})
	if err != nil {
		return nil, err
	}
	defer conn.CloseWithError(0, "")
	result.LocalAddr = conn.LocalAddr().String()
	state := conn.ConnectionState().TLS
	var leaf *x509.Certificate
	if len(state.PeerCertificates) > 0 {
		leaf = state.PeerCertificates[0]
	}
	result.NegotiatedALPN = state.NegotiatedProtocol
	result.ServerCert = certSummary(c.addr.String(), leaf, c.tlsConfig.ServerName, state.NegotiatedProtocol)
	if c.Stream {
		return c.quicStream(ctx, conn, packet, deadline)
	}
	if err := conn.SendDatagram(packet); err != nil {
		var tooLarge *quic.DatagramTooLargeError
		if errors.As(err, &tooLarge) {
			return nil, &requestError{fmt.Errorf("the packet is too large for a QUIC datagram: it is %d bytes, and the connection takes %d: set stream to send it on a stream", len(packet), tooLarge.MaxDatagramPayloadSize)}
		}
		return nil, err
	}
	return conn.ReceiveDatagram(ctx)
}

// quicStream sends the packet on a new stream of the connection, and reads what the destination sends back on it until it is
// done sending.
func (c *CallSpec) quicStream(ctx context.Context, conn *quic.Conn, packet []byte, deadline time.Time) ([]byte, error) {
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return nil, err
	}
	stream.SetDeadline(deadline)
	if _, err := stream.Write(packet); err != nil {
		return nil, err
	}
	// the end of what is sent is what tells the destination that it can end what it sends
	if err := stream.Close(); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(stream, maxStreamResponse))
}
