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
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"goto/pkg/constants"
	"goto/pkg/server/listeners"
	serverudp "goto/pkg/server/udp"
	gototls "goto/pkg/tls"
)

// testCert is a self-signed cert, which is what the destination has, or what the client presents.
type testCert struct {
	tls.Certificate
	leaf    *x509.Certificate
	certPEM []byte
	keyPEM  []byte
}

func newTestCert(t *testing.T, cn string, usage x509.ExtKeyUsage) *testCert {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: cn},
		DNSNames:     []string{cn, "localhost"},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{usage},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &testCert{
		Certificate: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key},
		leaf:        leaf,
		certPEM:     pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		keyPEM:      pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
	}
}

// startSecureGotoUDP is the udps server of goto on a port of its own: it serves DTLS and QUIC, and echoes the packets with
// its identity headers. It asks for a client cert if mtls is set.
func startSecureGotoUDP(t *testing.T, cert *testCert, mtls bool, alpn ...string) int {
	t.Helper()
	setup()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	tlsConf := &tls.Config{Certificates: []tls.Certificate{cert.Certificate}, ClientAuth: tls.NoClientCert}
	if mtls {
		tlsConf.ClientAuth = tls.RequireAnyClientCert
	}
	stop, err := serverudp.Serve(listeners.UDPServeConfig{
		Port: port, Conn: conn, Secure: true, MTLS: mtls, ServerCert: "server cert of " + cert.leaf.Subject.CommonName,
		TLSConfig: tlsConf, ALPN: alpn,
	})
	if err != nil {
		conn.Close()
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return port
}

// trustRoots makes the server trust the cert, which is what verifyTLS verifies the cert of the destination against.
func trustRoots(t *testing.T, certs ...*testCert) {
	t.Helper()
	prev := gototls.RootCAs
	pool := x509.NewCertPool()
	for _, c := range certs {
		pool.AddCert(c.leaf)
	}
	gototls.RootCAs = pool
	t.Cleanup(func() { gototls.RootCAs = prev })
}

// uploadCert makes the cert one that the server has by the name, which is what a spec asks for as its client cert.
func uploadCert(t *testing.T, name string, cert *testCert) {
	t.Helper()
	gototls.AddCert(name, cert.certPEM)
	gototls.AddKey(name, cert.keyPEM)
	t.Cleanup(func() { gototls.RemoveCert(name); gototls.RemoveKey(name) })
}

func oneHeader(t *testing.T, r *CallResult, name string) string {
	t.Helper()
	if got := r.Headers[name]; len(got) == 1 {
		return got[0]
	}
	t.Errorf("%s = %v, want one value", name, r.Headers[name])
	return ""
}

func TestSecureCallsAreEchoedByGotoOverDTLSAndQUIC(t *testing.T) {
	useHostLabel(t, "client-host")
	server := newTestCert(t, "udps.test", x509.ExtKeyUsageServerAuth)
	port := startSecureGotoUDP(t, server, false)
	for name, tc := range map[string]struct {
		extra    string
		protocol string
		alpn     bool
	}{
		"dtls":                {``, "DTLS", false},
		"dtls named":          {`,"protocol":"dtls"`, "DTLS", false},
		"quic datagram":       {`,"protocol":"quic"`, "QUIC", true},
		"quic stream":         {`,"protocol":"QUIC","stream":true`, "QUIC", true},
		"dtls with tls flag":  {`,"tls":true`, "DTLS", false},
		"quic with tls field": {`,"tls":true,"protocol":"quic"`, "QUIC", true},
	} {
		url := fmt.Sprintf("udps://127.0.0.1:%d", port)
		if strings.Contains(tc.extra, `"tls":true`) {
			url = fmt.Sprintf("127.0.0.1:%d", port)
		}
		out := invoked(t, fmt.Sprintf(`{"url":%q,"payload":"hello secure"%s}`, url, tc.extra))
		if len(out.Results) != 1 {
			t.Fatalf("%s: results = %+v", name, out)
		}
		r := out.Results[0]
		if r.Error != "" || r.Status != http.StatusOK || r.Protocol != tc.protocol {
			t.Errorf("%s: result = %+v, want a response over %s", name, r, tc.protocol)
			continue
		}
		for header, want := range map[string]string{
			constants.HeaderGotoProtocol: tc.protocol,
			constants.HeaderGotoTLS:      "true",
			constants.HeaderGotoMTLS:     "false",
			constants.HeaderGotoPort:     fmt.Sprint(port),
		} {
			if got := oneHeader(t, r, header); got != want {
				t.Errorf("%s: %s = %q, want %q", name, header, got, want)
			}
		}
		if got := oneHeader(t, r, constants.HeaderViaGoto); !strings.HasSuffix(got, "("+tc.protocol+")") {
			t.Errorf("%s: %s = %q, want it for %s", name, constants.HeaderViaGoto, got, tc.protocol)
		}
		if got := oneHeader(t, r, constants.HeaderGotoServerCert); got != "server cert of udps.test" {
			t.Errorf("%s: %s = %q", name, constants.HeaderGotoServerCert, got)
		}
		// the echo has the packet that was sent, which says that the call was a TLS one
		if !r.Echoed || !strings.HasPrefix(r.Payload, "User-Agent: client-host\r\nGoto-Client-TLS: true\r\nGoto-Client-mTLS: false\r\n") || !strings.HasSuffix(r.Payload, "\r\n\r\nhello secure") {
			t.Errorf("%s: payload = %q, echoed = %v", name, r.Payload, r.Echoed)
		}
		if !strings.Contains(r.ServerCert, "cn=[udps.test]") || !strings.Contains(r.ServerCert, "RemoteAddr: 127.0.0.1:") {
			t.Errorf("%s: server cert = %q, want what the handshake found out about the destination", name, r.ServerCert)
		}
		if tc.alpn && r.NegotiatedALPN != "echo" && r.NegotiatedALPN != "goto" {
			t.Errorf("%s: negotiated ALPN = %q, want one of the defaults of a QUIC call", name, r.NegotiatedALPN)
		}
		if r.LocalAddr == "" || r.Took == "" || r.SentSize == 0 || r.Size <= r.SentSize {
			t.Errorf("%s: result = %+v", name, r)
		}
	}
}

func TestSecureCallsMakeASessionForEachCall(t *testing.T) {
	server := newTestCert(t, "udps.test", x509.ExtKeyUsageServerAuth)
	port := startSecureGotoUDP(t, server, false)
	for _, protocol := range []string{"dtls", "quic"} {
		out := invoked(t, fmt.Sprintf(`{"url":"udps://127.0.0.1:%d","protocol":%q,"count":3}`, port, protocol))
		locals := map[string]bool{}
		for _, r := range out.Results {
			locals[r.LocalAddr] = true
			if r.Status != 200 || !r.Echoed {
				t.Errorf("%s: result = %+v", protocol, r)
			}
		}
		if len(out.Results) != 3 || len(locals) != 3 {
			t.Errorf("%s: %d results from %d sockets, want 3 from 3", protocol, len(out.Results), len(locals))
		}
	}
}

func TestSecureCallsOfQUICStreamsTakeWhatDatagramsCannot(t *testing.T) {
	server := newTestCert(t, "udps.test", x509.ExtKeyUsageServerAuth)
	port := startSecureGotoUDP(t, server, false)
	large := strings.Repeat("0123456789", 3000)
	spec := fmt.Sprintf(`{"url":"udps://127.0.0.1:%d","protocol":"quic","payload":%q`, port, large)

	// a datagram has no room for it, which is told by the request
	rr, _ := invoke(t, spec+`}`)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "too large for a QUIC datagram") || !strings.Contains(rr.Body.String(), "stream") {
		t.Errorf("datagram: status = %d, body: %s, want a 400 that tells to use a stream", rr.Code, rr.Body.String())
	}

	out := invoked(t, spec+`,"stream":true}`)
	r := out.Results[0]
	if r.Status != 200 || !r.Echoed || !strings.HasSuffix(r.Payload, "\r\n\r\n"+large) || oneHeader(t, r, constants.HeaderGotoProtocol) != "QUIC" {
		t.Errorf("stream: result = %+v (payload of %d bytes), want the packet echoed with the headers of the destination before it", r.Status, len(r.Payload))
	}
	if n := strings.Count(r.Payload, "User-Agent:"); n != 1 {
		t.Errorf("the payload has the headers of the packet %d times, want once", n)
	}
}

func TestSecureCallsAskForTheNameOfTheHostOrTheAuthority(t *testing.T) {
	server := newTestCert(t, "udps.test", x509.ExtKeyUsageServerAuth)
	port := startSecureGotoUDP(t, server, false)
	for _, protocol := range []string{"dtls", "quic"} {
		for name, tc := range map[string]struct{ url, extra, wantSNI string }{
			"the name of the host":      {fmt.Sprintf("localhost:%d", port), ``, "localhost"},
			"an address has none":       {fmt.Sprintf("127.0.0.1:%d", port), ``, ""},
			"the authority":             {fmt.Sprintf("127.0.0.1:%d", port), `,"authority":"udps.test:7000"`, "udps.test"},
			"the authority over a host": {fmt.Sprintf("localhost:%d", port), `,"authority":"other.test"`, "other.test"},
			"no name for a host":        {fmt.Sprintf("localhost:%d", port), `,"noSNI":true`, ""},
			"no name for the authority": {fmt.Sprintf("127.0.0.1:%d", port), `,"authority":"udps.test","noSNI":true`, ""},
		} {
			out := invoked(t, fmt.Sprintf(`{"url":"udps://%s","protocol":%q%s}`, tc.url, protocol, tc.extra))
			r := out.Results[0]
			if got := oneHeader(t, r, constants.HeaderGotoSNI); got != tc.wantSNI {
				t.Errorf("%s over %s: SNI = %q, want %q", name, protocol, got, tc.wantSNI)
			}
		}
	}
}

func TestSecureCallsVerifyTheCertOfTheDestinationWhenAskedTo(t *testing.T) {
	server := newTestCert(t, "udps.test", x509.ExtKeyUsageServerAuth)
	port := startSecureGotoUDP(t, server, false)
	for _, protocol := range []string{"dtls", "quic"} {
		spec := func(extra string) string {
			return fmt.Sprintf(`{"url":"udps://127.0.0.1:%d","protocol":%q,"timeout":"3s"%s}`, port, protocol, extra)
		}
		// a cert that the server doesn't trust is no matter when it is not verified
		trustRoots(t)
		if r := invoked(t, spec(`,"authority":"udps.test"`)).Results[0]; r.Status != 200 {
			t.Errorf("%s: without verifying: result = %+v", protocol, r)
		}
		// and it is when it is
		out := invokedWithStatus(t, http.StatusBadGateway, spec(`,"authority":"udps.test","verifyTLS":true`))
		if r := out.Results[0]; r.Status != http.StatusBadGateway || r.Error == "" || r.Payload != "" {
			t.Errorf("%s: untrusted cert: result = %+v, want a failure", protocol, r)
		}

		trustRoots(t, server)
		for name, tc := range map[string]struct {
			extra string
			ok    bool
		}{
			"the name of the cert":   {`,"authority":"udps.test","verifyTLS":true`, true},
			"an address of the cert": {`,"verifyTLS":true`, true},
			"another name":           {`,"authority":"other.test","verifyTLS":true`, false},
		} {
			status := http.StatusOK
			if !tc.ok {
				status = http.StatusBadGateway
			}
			out := invokedWithStatus(t, status, spec(tc.extra))
			if r := out.Results[0]; (r.Error == "") != tc.ok || !tc.ok && r.Status != http.StatusBadGateway {
				t.Errorf("%s over %s: result = %+v, want it to go through: %v", name, protocol, r, tc.ok)
			}
		}
	}
}

func TestSecureCallsPresentTheClientCertToADestinationThatWantsOne(t *testing.T) {
	server := newTestCert(t, "udps.test", x509.ExtKeyUsageServerAuth)
	client := newTestCert(t, "udp.client", x509.ExtKeyUsageClientAuth)
	uploadCert(t, "udp-client-cert", client)
	port := startSecureGotoUDP(t, server, true)
	for _, protocol := range []string{"dtls", "quic"} {
		for _, stream := range []string{"false", "true"} {
			if protocol == "dtls" && stream == "true" {
				continue
			}
			spec := fmt.Sprintf(`{"url":"udps://127.0.0.1:%d","protocol":%q,"stream":%s,"timeout":"3s"`, port, protocol, stream)
			out := invoked(t, spec+`,"clientCert":"udp-client-cert"}`)
			r := out.Results[0]
			if got := oneHeader(t, r, constants.HeaderGotoMTLS); got != "true" {
				t.Errorf("%s: %s = %q, want true", protocol, constants.HeaderGotoMTLS, got)
			}
			if got := oneHeader(t, r, constants.HeaderGotoClientCert); !strings.Contains(got, "cn=[udp.client]") {
				t.Errorf("%s: %s = %q, want the cert of the client", protocol, constants.HeaderGotoClientCert, got)
			}
			if !strings.Contains(r.Payload, "Goto-Client-mTLS: true\r\n") {
				t.Errorf("%s: payload = %q, want the client to say that it has a cert", protocol, r.Payload)
			}
			if !strings.Contains(out.ClientCert, "cn=[udp.client]") {
				t.Errorf("%s: client cert = %q, want the summary of the one that was presented", protocol, out.ClientCert)
			}

			// without it the destination refuses
			out = invokedWithStatus(t, http.StatusBadGateway, spec+`}`)
			if r := out.Results[0]; r.Status != http.StatusBadGateway || r.Error == "" || r.Echoed {
				t.Errorf("%s: without the client cert: result = %+v, want a failure", protocol, r)
			}
		}
	}
}

func TestSecureCallsOfferTheALPNProtocolsOfTheSpec(t *testing.T) {
	server := newTestCert(t, "udps.test", x509.ExtKeyUsageServerAuth)
	port := startSecureGotoUDP(t, server, false, "custom-echo")
	spec := func(protocol, extra string) string {
		return fmt.Sprintf(`{"url":"udps://127.0.0.1:%d","protocol":%q,"timeout":"3s"%s}`, port, protocol, extra)
	}
	for _, protocol := range []string{"dtls", "quic"} {
		out := invoked(t, spec(protocol, `,"alpn":{"protos":["custom-echo"]}`))
		if r := out.Results[0]; r.NegotiatedALPN != "custom-echo" || !strings.Contains(r.ServerCert, "NegotiatedALPN: custom-echo") || oneHeader(t, r, constants.HeaderGotoClientCert) == "" {
			t.Errorf("%s: result = %+v, want custom-echo negotiated", protocol, r)
		}
	}
	// QUIC offers echo and goto by default, which a destination that has another protocol doesn't take
	out := invokedWithStatus(t, http.StatusBadGateway, spec("quic", ``))
	if r := out.Results[0]; r.Status != http.StatusBadGateway || r.Error == "" {
		t.Errorf("quic without the protocol of the destination: result = %+v, want a failure", r)
	}
}

func TestSecureCallsToAPortThatNothingListensOn(t *testing.T) {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	conn.Close()

	// the system tells a socket that is connected when the packets are refused, which a DTLS call is
	start := time.Now()
	out := invokedWithStatus(t, http.StatusServiceUnavailable, fmt.Sprintf(`{"url":"udps://127.0.0.1:%d","timeout":"3s"}`, port))
	if r := out.Results[0]; r.Status != http.StatusServiceUnavailable || !strings.Contains(r.Error, "refused") {
		t.Errorf("dtls: result = %+v, want a refusal", r)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("the call took %s, want the refusal to end it", time.Since(start))
	}

	// and QUIC has a socket of its own, which is not told: the handshake gets no answer
	out = invokedWithStatus(t, http.StatusBadGateway, fmt.Sprintf(`{"url":"udps://127.0.0.1:%d","protocol":"quic","timeout":"500ms"}`, port))
	if r := out.Results[0]; r.Status != http.StatusBadGateway || r.Error == "" {
		t.Errorf("quic: result = %+v, want no response", r)
	}
}

func TestSecureCallsToAPlainPortGetNoResponse(t *testing.T) {
	port := startGotoUDP(t)
	for _, protocol := range []string{"dtls", "quic"} {
		out := invokedWithStatus(t, http.StatusBadGateway, fmt.Sprintf(`{"url":"udps://127.0.0.1:%d","protocol":%q,"timeout":"500ms"}`, port, protocol))
		if r := out.Results[0]; r.Status != http.StatusBadGateway || r.Error == "" || r.Payload != "" || bytes.Contains([]byte(r.Payload), []byte("Via-Goto")) {
			t.Errorf("%s: result = %+v, want no response from a port that is not encrypted", protocol, r)
		}
	}
}
