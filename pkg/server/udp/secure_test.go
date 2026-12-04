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
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/pion/dtls/v3"
	"github.com/quic-go/quic-go"

	udpproxy "goto/pkg/proxy/udp"
	"goto/pkg/server/listeners"
)

const secureWait = 5 * time.Second

// openSecure opens a udps listener on a free port, with the JSON of extra fields if there are any.
func openSecure(t *testing.T, extra string) int {
	t.Helper()
	serverMode(t)
	port := freeUDPPort(t)
	forget(t, port)
	body := fmt.Sprintf(`{"port":%d,"protocol":"udps","open":true%s}`, port, extra)
	rr := callWithBody("POST", "/server/listeners/add", body)
	if rr.Code != http.StatusOK {
		t.Fatalf("add = %d %q", rr.Code, rr.Body.String())
	}
	if l := listeners.GetListenerForPort(port); l == nil || !l.Open || !l.UDPServed() {
		t.Fatalf("listener = %+v, want one that is open and served: %s", l, rr.Body.String())
	}
	return port
}

// clientCert makes a self-signed cert for a client.
func clientCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "udp.client"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func loopback(port int) *net.UDPAddr { return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port} }

// dialDTLS connects to the port with DTLS, with the given options besides trusting any server cert.
func dialDTLS(t *testing.T, port int, opts ...dtls.ClientOption) (*dtls.Conn, error) {
	t.Helper()
	opts = append([]dtls.ClientOption{dtls.WithInsecureSkipVerify(true)}, opts...)
	conn, err := dtls.DialWithOptions("udp", loopback(port), opts...)
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(secureWait))
	return conn, nil
}

// dtlsEchoRaw sends the message over DTLS and gives what comes back, with the Goto headers that it has before the payload.
func dtlsEchoRaw(conn *dtls.Conn, msg []byte) ([]byte, error) {
	if _, err := conn.Write(msg); err != nil {
		return nil, err
	}
	buf := make([]byte, maxPacketSize)
	n, err := conn.Read(buf)
	return buf[:n], err
}

// dtlsEcho sends the message over DTLS and gives what comes back, without the Goto headers.
func dtlsEcho(conn *dtls.Conn, msg []byte) ([]byte, error) {
	got, err := dtlsEchoRaw(conn, msg)
	return stripHead(got), err
}

// dialQUIC connects to the port with QUIC, offering the ALPN protocols.
func dialQUIC(t *testing.T, port int, cert *tls.Certificate, protos ...string) (*quic.Conn, error) {
	t.Helper()
	return dialQUICNamed(t, port, "", cert, protos...)
}

// dialQUICNamed is dialQUIC asking for the server name, which the server finds out as the SNI of the client.
func dialQUICNamed(t *testing.T, port int, serverName string, cert *tls.Certificate, protos ...string) (*quic.Conn, error) {
	t.Helper()
	conf := &tls.Config{InsecureSkipVerify: true, NextProtos: protos, ServerName: serverName}
	if cert != nil {
		conf.Certificates = []tls.Certificate{*cert}
	}
	ctx, cancel := context.WithTimeout(context.Background(), secureWait)
	defer cancel()
	conn, err := quic.DialAddr(ctx, loopback(port).String(), conf, &quic.Config{EnableDatagrams: true, HandshakeIdleTimeout: secureWait})
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { conn.CloseWithError(0, "") })
	return conn, nil
}

// quicStreamEcho sends the message on a new stream, and gives what comes back before the stream ends, without the Goto
// headers that the stream begins with.
func quicStreamEcho(conn *quic.Conn, msg []byte) ([]byte, error) {
	got, err := quicStreamEchoRaw(conn, msg)
	return stripHead(got), err
}

// quicStreamEchoRaw is quicStreamEcho with the Goto headers that the stream begins with.
func quicStreamEchoRaw(conn *quic.Conn, msg []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), secureWait)
	defer cancel()
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return nil, err
	}
	stream.SetDeadline(time.Now().Add(secureWait))
	if _, err := stream.Write(msg); err != nil {
		return nil, err
	}
	stream.Close()
	return io.ReadAll(stream)
}

// quicDatagramEcho sends the message as a datagram, and gives the datagram that comes back, without the Goto headers.
func quicDatagramEcho(conn *quic.Conn, msg []byte) ([]byte, error) {
	got, err := quicDatagramEchoRaw(conn, msg)
	return stripHead(got), err
}

// quicDatagramEchoRaw is quicDatagramEcho with the Goto headers that the datagram has before the payload.
func quicDatagramEchoRaw(conn *quic.Conn, msg []byte) ([]byte, error) {
	if err := conn.SendDatagram(msg); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), secureWait)
	defer cancel()
	return conn.ReceiveDatagram(ctx)
}

func TestUDPSEchoesDatagramsOverDTLS(t *testing.T) {
	port := openSecure(t, "")
	conn, err := dialDTLS(t, port)
	if err != nil {
		t.Fatalf("DTLS handshake: %v", err)
	}
	binary := make([]byte, 256)
	for i := range binary {
		binary[i] = byte(i)
	}
	for name, msg := range map[string][]byte{"text": []byte("hello dtls"), "binary": binary, "large": bytes.Repeat([]byte("0123456789"), 100)} {
		got, err := dtlsEcho(conn, msg)
		if err != nil || !bytes.Equal(got, msg) {
			t.Errorf("%s: got %d bytes (%v), want the %d bytes that were sent", name, len(got), err, len(msg))
		}
	}
}

func TestUDPSEchoesStreamsAndDatagramsOverQUIC(t *testing.T) {
	port := openSecure(t, "")
	conn, err := dialQUIC(t, port, nil, "echo")
	if err != nil {
		t.Fatalf("QUIC handshake: %v", err)
	}
	large := bytes.Repeat([]byte("0123456789"), 5000)
	for name, msg := range map[string][]byte{"text": []byte("hello quic"), "large": large} {
		got, err := quicStreamEcho(conn, msg)
		if err != nil || !bytes.Equal(got, msg) {
			t.Errorf("stream %s: got %d bytes (%v), want the %d bytes that were sent", name, len(got), err, len(msg))
		}
	}
	got, err := quicDatagramEcho(conn, []byte("a datagram"))
	if err != nil || string(got) != "a datagram" {
		t.Errorf("datagram: got %q (%v), want an echo", got, err)
	}
	if proto := conn.ConnectionState().TLS.NegotiatedProtocol; proto != "echo" {
		t.Errorf("negotiated protocol = %q, want echo", proto)
	}
}

func TestUDPSServesDTLSAndQUICOnTheSamePortAtTheSameTime(t *testing.T) {
	port := openSecure(t, "")
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			conn, err := dialDTLS(t, port)
			if err != nil {
				t.Errorf("DTLS client %d: %v", i, err)
				return
			}
			msg := []byte(fmt.Sprintf("dtls-%d", i))
			if got, err := dtlsEcho(conn, msg); err != nil || !bytes.Equal(got, msg) {
				t.Errorf("DTLS client %d got %q (%v), want %q", i, got, err, msg)
			}
		}()
		go func() {
			defer wg.Done()
			conn, err := dialQUIC(t, port, nil, "echo")
			if err != nil {
				t.Errorf("QUIC client %d: %v", i, err)
				return
			}
			msg := []byte(fmt.Sprintf("quic-%d", i))
			if got, err := quicStreamEcho(conn, msg); err != nil || !bytes.Equal(got, msg) {
				t.Errorf("QUIC client %d got %q (%v), want %q", i, got, err, msg)
			}
		}()
	}
	wg.Wait()
}

func TestUDPSDoesNotEchoPacketsThatAreNotEncrypted(t *testing.T) {
	port := openSecure(t, "")
	for _, packet := range [][]byte{[]byte("plain text"), {22, 254, 253, 0, 0}, {0x40, 1, 2, 3}, {}} {
		if got, err := echoedWithin(t, port, packet, 300*time.Millisecond); err == nil {
			t.Errorf("packet %v was echoed as %v", packet, got)
		}
	}
	// and the port still serves what is encrypted
	conn, err := dialDTLS(t, port)
	if err != nil {
		t.Fatalf("DTLS handshake after the plain packets: %v", err)
	}
	if got, err := dtlsEcho(conn, []byte("still here")); err != nil || string(got) != "still here" {
		t.Errorf("got %q (%v), want an echo", got, err)
	}
}

func TestUDPSWithMTLSNeedsAClientCert(t *testing.T) {
	port := openSecure(t, `,"mTLS":true`)
	cert := clientCert(t)

	if conn, err := dialDTLS(t, port, dtls.WithCertificates(cert)); err != nil {
		t.Errorf("DTLS with a client cert: %v", err)
	} else if got, err := dtlsEcho(conn, []byte("with cert")); err != nil || string(got) != "with cert" {
		t.Errorf("DTLS with a client cert: got %q (%v), want an echo", got, err)
	}
	if conn, err := dialDTLS(t, port); err == nil {
		if got, err := dtlsEcho(conn, []byte("no cert")); err == nil {
			t.Errorf("DTLS without a client cert was echoed %q", got)
		}
	}

	if conn, err := dialQUIC(t, port, &cert, "echo"); err != nil {
		t.Errorf("QUIC with a client cert: %v", err)
	} else if got, err := quicStreamEcho(conn, []byte("with cert")); err != nil || string(got) != "with cert" {
		t.Errorf("QUIC with a client cert: got %q (%v), want an echo", got, err)
	}
	if conn, err := dialQUIC(t, port, nil, "echo"); err == nil {
		if got, err := quicStreamEcho(conn, []byte("no cert")); err == nil && len(got) > 0 {
			t.Errorf("QUIC without a client cert was echoed %q", got)
		}
	}
}

func TestUDPSNegotiatesTheALPNProtocolsOfTheListener(t *testing.T) {
	port := openSecure(t, `,"alpn":{"protos":["custom-echo"]}`)
	if conn, err := dialQUIC(t, port, nil, "custom-echo"); err != nil {
		t.Errorf("QUIC with the protocol of the listener: %v", err)
	} else if got, err := quicStreamEcho(conn, []byte("hi")); err != nil || string(got) != "hi" {
		t.Errorf("got %q (%v), want an echo", got, err)
	}
	if _, err := dialQUIC(t, port, nil, "echo"); err == nil {
		t.Error("QUIC with a protocol that the listener does not have connected")
	}
	if conn, err := dialDTLS(t, port, dtls.WithSupportedProtocols("custom-echo")); err != nil {
		t.Errorf("DTLS with the protocol of the listener: %v", err)
	} else if got, err := dtlsEcho(conn, []byte("hi")); err != nil || string(got) != "hi" {
		t.Errorf("got %q (%v), want an echo", got, err)
	}
}

func TestUDPProxyTakesTheDatagramsOfASecurePort(t *testing.T) {
	port := openSecure(t, "")
	upstream := startEchoUpstream(t)
	dconn, err := dialDTLS(t, port)
	if err != nil {
		t.Fatal(err)
	}
	qconn, err := dialQUIC(t, port, nil, "echo")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := dtlsEcho(dconn, []byte("before")); err != nil || string(got) != "before" {
		t.Fatalf("DTLS before the proxy: got %q (%v), want an echo", got, err)
	}

	udpproxy.ProxyUDPUpstream(port, upstream.addr, 0, 0)
	if got, err := dtlsEchoRaw(dconn, []byte("one")); err != nil || string(got) != "echo:one" {
		t.Errorf("DTLS with the proxy: got %q (%v), want the answer of the upstream", got, err)
	}
	if got, err := quicDatagramEchoRaw(qconn, []byte("two")); err != nil || string(got) != "echo:two" {
		t.Errorf("QUIC datagram with the proxy: got %q (%v), want the answer of the upstream", got, err)
	}
	if n := upstream.packets.Load(); n != 2 {
		t.Errorf("upstream got %d packets, want 2", n)
	}

	udpproxy.StopUDPUpstream(port, upstream.addr)
	if got, err := dtlsEcho(dconn, []byte("after")); err != nil || string(got) != "after" {
		t.Errorf("DTLS after the proxy stopped: got %q (%v), want an echo", got, err)
	}
}

func TestUDPSIsClosedAndOpenedThroughTheListenersAPIWithSessionsActive(t *testing.T) {
	port := openSecure(t, "")
	dconn, err := dialDTLS(t, port)
	if err != nil {
		t.Fatal(err)
	}
	qconn, err := dialQUIC(t, port, nil, "echo")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := dtlsEcho(dconn, []byte("up")); err != nil || string(got) != "up" {
		t.Fatalf("got %q (%v), want an echo", got, err)
	}

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		callWithBody("POST", fmt.Sprintf("/server/listeners/%d/close", port), "")
	}()
	select {
	case <-closed:
	case <-time.After(secureWait):
		t.Fatal("closing the listener did not finish with sessions active")
	}
	if !portIsFree(port) {
		t.Error("the closed port is still bound")
	}
	if _, err := dtlsEcho(dconn, []byte("down")); err == nil {
		t.Error("a DTLS session of the closed listener still echoes")
	}
	if _, err := quicStreamEcho(qconn, []byte("down")); err == nil {
		t.Error("a QUIC connection of the closed listener still echoes")
	}

	rr := callWithBody("POST", fmt.Sprintf("/server/listeners/%d/open", port), "")
	if rr.Code != http.StatusOK {
		t.Fatalf("open = %d %q", rr.Code, rr.Body.String())
	}
	conn, err := dialDTLS(t, port)
	if err != nil {
		t.Fatalf("DTLS handshake after the port was opened again: %v", err)
	}
	if got, err := dtlsEcho(conn, []byte("back")); err != nil || string(got) != "back" {
		t.Errorf("got %q (%v), want an echo", got, err)
	}
	if conn, err := dialQUIC(t, port, nil, "echo"); err != nil {
		t.Errorf("QUIC after the port was opened again: %v", err)
	} else if got, err := quicStreamEcho(conn, []byte("back")); err != nil || string(got) != "back" {
		t.Errorf("QUIC got %q (%v), want an echo", got, err)
	}
}

func TestUDPSSessionThatGoesQuietIsEnded(t *testing.T) {
	saved := idleTimeout
	idleTimeout = 500 * time.Millisecond
	t.Cleanup(func() { idleTimeout = saved })
	port := openSecure(t, "")
	conn, err := dialDTLS(t, port)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := dtlsEcho(conn, []byte("hi")); err != nil || string(got) != "hi" {
		t.Fatalf("got %q (%v), want an echo", got, err)
	}
	// the session of the server is ended once it has had nothing to read for the idle timeout: the client finds out
	// with the close that the server sent
	conn.SetReadDeadline(time.Now().Add(secureWait))
	if _, err := conn.Read(make([]byte, 16)); err == nil {
		t.Error("the session of a client that went quiet was not ended")
	}
}

func TestUDPSWithoutACertDoesNotServe(t *testing.T) {
	if _, err := serveSecure(listeners.UDPServeConfig{Port: 1}); err == nil {
		t.Error("a udps listener without a TLS config was served")
	}
	if _, err := serveSecure(listeners.UDPServeConfig{Port: 1, TLSConfig: &tls.Config{}}); err == nil {
		t.Error("a udps listener without a cert was served")
	}
}

func TestUDPSListenerOpensWithTheServerOfDTLSAndQUIC(t *testing.T) {
	serverMode(t)
	RegisterSecureServer(nil)
	port := openUDP(t, "udps")
	l := listeners.GetListenerForPort(port)
	if l == nil || !l.Open || !l.UDPServed() || !l.TLS || l.L8Proto != "udps" {
		t.Errorf("listener = %+v, want an open udps listener that is served", l)
	}
}
