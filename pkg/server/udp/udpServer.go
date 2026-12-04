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
	"errors"
	"fmt"
	"goto/pkg/server/listeners"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const maxPacketSize = 65535

var (
	// secureServe serves the sockets of the udps listeners: the server of DTLS and QUIC, unless another is registered.
	secureServe = serveSecure
	secureLock  sync.RWMutex

	// readErrorDelay is how long a server waits after a failed read before it reads again.
	readErrorDelay = 10 * time.Millisecond
)

// InitUDPServer makes the UDP server the one that serves the sockets of the UDP listeners, which opens the UDP listeners
// that the startup ports define.
func InitUDPServer() {
	listeners.ConfigureUDPServer(Serve)
}

// RegisterSecureServer replaces what serves the sockets of the listeners of protocol udps, which is the server of DTLS and
// QUIC (see secureServer), and is what it goes back to when it is given none. It is for the tests that need a server that
// they control. A server gives every datagram that comes out of an encrypted session to HandleDatagram, with a reply that
// sends the answer back through the session.
func RegisterSecureServer(serve func(listeners.UDPServeConfig) (stop func(), err error)) {
	secureLock.Lock()
	defer secureLock.Unlock()
	if serve == nil {
		serve = serveSecure
	}
	secureServe = serve
}

// Serve starts serving the socket of a UDP listener: a plain one is read by the server, which echoes the packets back
// (unless the UDP proxy of the port deals with them), and an encrypted one is served with DTLS and QUIC. The function
// that it gives back stops the serving, and waits for the server to be done with the socket.
func Serve(cfg listeners.UDPServeConfig) (stop func(), err error) {
	if cfg.Conn == nil {
		return nil, fmt.Errorf("UDP listener on port [%d] has no socket", cfg.Port)
	}
	if cfg.Secure {
		secureLock.RLock()
		serve := secureServe
		secureLock.RUnlock()
		return serve(cfg)
	}
	s := &server{cfg: cfg, done: make(chan struct{})}
	go s.run()
	return s.stop, nil
}

// HandleDatagram deals with a datagram that a client sent to a plain UDP port: the UDP proxy of the port gets it if the
// proxy has an upstream that is running, and what the upstream answers goes to the client as it is. Otherwise the datagram
// is echoed back, with the Goto headers before it (see identity.head). The packet is not kept: it can be read into again
// once this returns.
func HandleDatagram(port int, client net.Addr, packet []byte, reply func([]byte) error) {
	plainIdentity(port, client).handle(packet, reply)
}

// server reads the packets of the socket of a UDP listener, and has them handled, until it is stopped.
type server struct {
	cfg     listeners.UDPServeConfig
	done    chan struct{}
	stopped atomic.Bool
}

// run reads the packets of the socket until it is closed, handling each as it arrives.
func (s *server) run() {
	defer close(s.done)
	conn := s.cfg.Conn
	buff := make([]byte, maxPacketSize)
	for {
		n, client, err := conn.ReadFromUDP(buff)
		if err != nil {
			if s.stopped.Load() || errors.Is(err, net.ErrClosed) {
				return
			}
			log.Printf("[UDP Server: %d] Read error: %s\n", s.cfg.Port, err.Error())
			time.Sleep(readErrorDelay)
			continue
		}
		HandleDatagram(s.cfg.Port, client, buff[:n], func(b []byte) error {
			_, err := conn.WriteToUDP(b, client)
			return err
		})
	}
}

// stop closes the socket, which ends the reading of it, and waits for the server to be done with it.
func (s *server) stop() {
	s.stopped.Store(true)
	s.cfg.Conn.Close()
	<-s.done
}
