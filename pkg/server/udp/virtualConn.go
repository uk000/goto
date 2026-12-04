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
	"net"
	"os"
	"sync"
	"time"
)

// datagram is a packet that was read from the socket of a listener, and the address that it came from.
type datagram struct {
	data []byte
	addr *net.UDPAddr
}

// virtualConn is a share of a UDP socket: the packets that the demultiplexer of the socket hands to it are the ones that
// it reads, and what it writes goes out of the socket. A DTLS or QUIC server is given one to run over, which lets the one
// socket of a port serve both. It is a net.PacketConn, and it is closed on its own: closing it leaves the socket open.
type virtualConn struct {
	socket *net.UDPConn
	// remote is the one client that a conn for a single DTLS session talks to (nil for the conn of the QUIC server, which
	// talks to all of its clients)
	remote  *net.UDPAddr
	in      chan datagram
	closed  chan struct{}
	once    sync.Once
	onClose func()
	rd      deadline
}

// newVirtualConn makes a conn over the socket that has room for the given number of packets that were not read yet.
func newVirtualConn(socket *net.UDPConn, remote *net.UDPAddr, backlog int, onClose func()) *virtualConn {
	return &virtualConn{
		socket:  socket,
		remote:  remote,
		in:      make(chan datagram, backlog),
		closed:  make(chan struct{}),
		onClose: onClose,
		rd:      newDeadline(),
	}
}

// deliver gives the conn a packet to read, and drops it if the conn has too many that it didn't read yet: that is what a
// socket does when it is read too slowly.
func (c *virtualConn) deliver(d datagram) {
	select {
	case <-c.closed:
	case c.in <- d:
	default:
	}
}

// ReadFrom reads the next packet that was given to the conn.
func (c *virtualConn) ReadFrom(b []byte) (int, net.Addr, error) {
	select {
	case <-c.closed:
		return 0, nil, net.ErrClosed
	default:
	}
	select {
	case <-c.closed:
		return 0, nil, net.ErrClosed
	case <-c.rd.wait():
		return 0, nil, os.ErrDeadlineExceeded
	case d := <-c.in:
		return copy(b, d.data), d.addr, nil
	}
}

// WriteTo sends the packet out of the socket, to the client that the conn is for if it is for one.
func (c *virtualConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	select {
	case <-c.closed:
		return 0, net.ErrClosed
	default:
	}
	to := c.remote
	if to == nil {
		udpAddr, ok := addr.(*net.UDPAddr)
		if !ok {
			return 0, &net.AddrError{Err: "not a UDP address", Addr: addr.String()}
		}
		to = udpAddr
	}
	return c.socket.WriteToUDP(b, to)
}

// Close ends the reads and writes of the conn, once. The socket is not closed.
func (c *virtualConn) Close() error {
	c.once.Do(func() {
		close(c.closed)
		if c.onClose != nil {
			c.onClose()
		}
	})
	return nil
}

// LocalAddr is the address of the socket.
func (c *virtualConn) LocalAddr() net.Addr { return c.socket.LocalAddr() }

// SetReadBuffer sizes the receive buffer of the socket, which is where the packets that the conn is not given yet wait.
// The QUIC server asks for it, and warns when it can't.
func (c *virtualConn) SetReadBuffer(bytes int) error { return c.socket.SetReadBuffer(bytes) }

// SetWriteBuffer sizes the send buffer of the socket.
func (c *virtualConn) SetWriteBuffer(bytes int) error { return c.socket.SetWriteBuffer(bytes) }

// SetDeadline sets the deadline of reads, as writes don't wait.
func (c *virtualConn) SetDeadline(t time.Time) error { return c.SetReadDeadline(t) }

// SetReadDeadline sets when reads time out, which a read that is waiting is woken up for.
func (c *virtualConn) SetReadDeadline(t time.Time) error {
	c.rd.set(t)
	return nil
}

// SetWriteDeadline does nothing, as writes to a socket don't wait.
func (c *virtualConn) SetWriteDeadline(time.Time) error { return nil }

// deadline is a point in time that waiters are woken up at, which can be moved (the way that the deadlines of net.Pipe are).
type deadline struct {
	mu     sync.Mutex
	timer  *time.Timer
	cancel chan struct{}
}

func newDeadline() deadline { return deadline{cancel: make(chan struct{})} }

// set moves the deadline: a zero time means none, and a time that has passed wakes the waiters at once.
func (d *deadline) set(t time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.timer != nil && !d.timer.Stop() {
		// the function of the timer is running, and closes the channel: wait for that to be done
		<-d.cancel
	}
	d.timer = nil
	closed := isClosed(d.cancel)
	if t.IsZero() {
		if closed {
			d.cancel = make(chan struct{})
		}
		return
	}
	if dur := time.Until(t); dur > 0 {
		if closed {
			d.cancel = make(chan struct{})
		}
		cancel := d.cancel
		d.timer = time.AfterFunc(dur, func() { close(cancel) })
		return
	}
	if !closed {
		close(d.cancel)
	}
}

// wait gives the channel that is closed when the deadline passes.
func (d *deadline) wait() chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cancel
}

func isClosed(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}
