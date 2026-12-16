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

package intercept

import (
	"bufio"
	"fmt"
	. "goto/pkg/constants"
	"goto/pkg/util"
	"goto/pkg/util/payload"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
)

type ResponseInterceptor interface {
	SetChunked()
	SetHijacked()
}

type InterceptResponseWriter struct {
	http.ResponseWriter
	http.Hijacker
	http.Flusher
	conn        net.Conn
	parent      ResponseInterceptor
	rs          *util.RequestStore
	StatusCode  int
	Data        []byte
	Hold        bool
	HoldChunked bool
	Hijacked    bool
	Chunked     bool
	IsH2C       bool
	Proceeded   bool
	BodyLength  int
	headerSent  bool
}

type HeaderInterceptResponseWriter struct {
	http.ResponseWriter
	rs      *util.RequestStore
	Headers http.Header
}

type FlushWriter interface {
	io.Writer
	http.Flusher
}

type FlushWriterImpl struct {
	flusher http.Flusher
	w       io.Writer
}

type ChanWriter interface {
	http.ResponseWriter
}

type ChanWriterImpl struct {
	http.ResponseWriter
	c chan []byte
}

type BodyTracker struct {
	io.ReadCloser
}

// CreateOrGetFlushWriter returns w if it already is a FlushWriter, otherwise wraps it in a new one (nil if w can't flush).
func CreateOrGetFlushWriter(w io.Writer) FlushWriter {
	if fw, ok := w.(FlushWriter); ok {
		return fw
	}
	return NewFlushWriter(w)
}

// NewFlushWriter wraps w in a FlushWriter that flushes after each write, marking an intercept writer as chunked; it returns nil if w can't flush.
func NewFlushWriter(w io.Writer) FlushWriter {
	if f, ok := w.(http.Flusher); ok {
		if irw, ok := w.(*InterceptResponseWriter); ok {
			irw.SetChunked()
		}
		return &FlushWriterImpl{w: w, flusher: f}
	}
	return nil
}

// Write writes p to the underlying writer and flushes after a successful write.
func (fw *FlushWriterImpl) Write(p []byte) (int, error) {
	n, err := fw.w.Write(p)
	if err == nil {
		fw.Flush()
	}
	return n, err
}

// Flush flushes the underlying flusher, if there is one.
func (fw *FlushWriterImpl) Flush() {
	if fw.flusher != nil {
		fw.flusher.Flush()
	}
}

// NewChanWriter returns a response writer that sends the data written to its body to the channel.
func NewChanWriter(c chan []byte, w http.ResponseWriter) ChanWriter {
	return &ChanWriterImpl{c: c, ResponseWriter: w}
}

// Write hands a copy of the data to the channel: the writer is given buffers that are reused, e.g. by io.Copy, once the
// write returns, and what the receiver gets must not change with them.
func (c *ChanWriterImpl) Write(p []byte) (int, error) {
	c.c <- append([]byte(nil), p...)
	return len(p), nil
}

// Chan returns the channel that receives the written data.
func (c *ChanWriterImpl) Chan() chan []byte {
	return c.c
}

// trackRequestBody wraps the request body in a BodyTracker.
func trackRequestBody(r *http.Request) {
	r.Body = &BodyTracker{r.Body}
}

// Read reads from the wrapped body unchanged.
func (b *BodyTracker) Read(p []byte) (n int, err error) {
	// util.PrintCallers(3, "BodyTracker.Read")
	return b.ReadCloser.Read(p)
}

// Close closes the wrapped body.
func (b *BodyTracker) Close() error {
	//util.PrintCallers(3, "BodyTracker.Close")
	return b.ReadCloser.Close()
}

// Rewind rewinds the wrapped body if it is a ReReader.
func (b *BodyTracker) Rewind() {
	// util.PrintCallers(3, "BodyTracker.Close")
	if rr, ok := b.ReadCloser.(*util.ReReader); ok {
		rr.Rewind()
	}
}

// WriteHeader records the first status code (later ones are ignored and logged) and passes it down unless the response is held or hijacked.
func (rw *InterceptResponseWriter) WriteHeader(statusCode int) {
	if rw.StatusCode == 0 {
		rw.StatusCode = statusCode
		rw.rs.StatusCode = statusCode
	} else {
		log.Printf("Ignoring status [%d] due to forced status  [%d]\n", statusCode, rw.StatusCode)
	}
	if !rw.Hijacked && !rw.Hold {
		rw.ResponseWriter.WriteHeader(statusCode)
	}
}

// Write counts the body length and either writes the data through or, while the response is held, buffers it; nothing is written once hijacked.
func (rw *InterceptResponseWriter) Write(b []byte) (int, error) {
	// util.PrintCallers(3, "InterceptResponseWriter.Write")
	l := len(b)
	rw.BodyLength += l
	if !rw.Hijacked {
		if !rw.Hold || rw.Chunked && !rw.HoldChunked {
			if len(rw.Data) > 0 {
				if n, err := rw.ResponseWriter.Write(rw.Data); err != nil {
					return n, err
				}
				rw.Data = []byte{}
			}
			if n, err := rw.ResponseWriter.Write(b); err != nil {
				return n, err
			} else {
				return n, nil
			}
		} else {
			rw.Data = append(rw.Data, b...)
		}
	}
	return l, nil
}

// Flush marks the response chunked, sends the held status and data, and flushes the underlying writer, unless chunked data is held.
func (rw *InterceptResponseWriter) Flush() {
	// util.PrintCallers(3, "InterceptResponseWriter.Flush")
	if !rw.HoldChunked {
		rw.SetChunked()
		rw.sendHeld()
		if rw.Flusher != nil {
			rw.Flusher.Flush()
		}
	}
}

// sendHeld sends the status and the data that the writer has held back so far. It is for a handler that flushes, which
// is a handler that streams: the client is to get what was written before the flush when it is flushed, with the status
// that was set, and not with the next write, or with the end of the response.
func (rw *InterceptResponseWriter) sendHeld() {
	if !rw.Hold || rw.Hijacked || rw.headerSent {
		return
	}
	if rw.StatusCode <= 0 {
		rw.StatusCode = http.StatusOK
		rw.rs.StatusCode = rw.StatusCode
	}
	rw.rs.ReportTime(rw.ResponseWriter)
	rw.ResponseWriter.WriteHeader(rw.StatusCode)
	rw.headerSent = true
	if len(rw.Data) > 0 {
		if _, err := rw.ResponseWriter.Write(rw.Data); err != nil {
			log.Printf("InterceptResponseWriter.Flush: failed to write [%d] held bytes with error: %s\n", len(rw.Data), err.Error())
		}
		rw.Data = []byte{}
	}
}

// Hijack hijacks the underlying connection, or falls back to a reader/writer over the request's connection, failing if neither is available.
func (rw *InterceptResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	// util.PrintCallers(3, "InterceptResponseWriter.Hijack")
	if rw.Hijacker != nil {
		rw.Hijacked = true
		return rw.Hijacker.Hijack()
	}
	if rw.conn == nil {
		return nil, nil, http.ErrNotSupported
	}
	return rw.conn, bufio.NewReadWriter(bufio.NewReader(rw.conn), bufio.NewWriter(rw.conn)), nil

}

// SetHijacked flags the response as hijacked, as well as the parent interceptor.
func (rw *InterceptResponseWriter) SetHijacked() {
	rw.Hijacked = true
	if rw.parent != nil {
		rw.parent.SetHijacked()
	}
}

// SetChunked flags the response as chunked, as well as the parent interceptor.
func (rw *InterceptResponseWriter) SetChunked() {
	rw.Chunked = true
	if rw.parent != nil {
		rw.parent.SetChunked()
	}
}

// Proceed sends the held status (default 200) and data to the client, only once, unless the response was already streamed in chunks.
func (rw *InterceptResponseWriter) Proceed() {
	if rw.Proceeded {
		return
	}
	rw.Proceeded = true
	if rw.Hijacked || rw.Hold || rw.HoldChunked || !rw.Chunked {
		if rw.StatusCode <= 0 {
			rw.StatusCode = 200
			rw.rs.StatusCode = rw.StatusCode
		}
		if !rw.headerSent {
			rw.rs.ReportTime(rw.ResponseWriter)
			rw.ResponseWriter.WriteHeader(rw.StatusCode)
		}
		if _, err := rw.ResponseWriter.Write(rw.Data); err == http.ErrHijacked {
			rw.Hijacked = true
			if rw.conn == nil {
				fmt.Printf("InterceptResponseWriter.Proceed: the connection was hijacked, and there is no connection to write [%d] bytes to\n", len(rw.Data))
			} else if _, err := rw.conn.Write(rw.Data); err != nil {
				fmt.Printf("InterceptResponseWriter.Proceed: failed to write [%d] bytes with error: %s\n", len(rw.Data), err.Error())
			}
		}
	}
}

// NewInterceptResponseWriter wraps w in an InterceptResponseWriter bound to the request store, optionally holding the response until Proceed.
func NewInterceptResponseWriter(r *http.Request, w http.ResponseWriter, hold bool) *InterceptResponseWriter {
	parent, _ := w.(ResponseInterceptor)
	hijacker, _ := w.(http.Hijacker)
	flusher, _ := w.(http.Flusher)
	//trackRequestBody(r)
	return &InterceptResponseWriter{
		rs:             r.Context().Value(util.RequestStoreKey).(*util.RequestStore),
		ResponseWriter: w,
		Hijacker:       hijacker,
		Flusher:        flusher,
		parent:         parent,
		Hold:           hold,
		IsH2C:          util.IsH2C(r),
		conn:           util.GetConn(r),
	}
}

// WithInterceptAndStatus gets or creates the intercept writer of the request, forcing the given status if positive and setting whether chunked data is held.
func WithInterceptAndStatus(r *http.Request, w http.ResponseWriter, status int, chunked bool) (http.ResponseWriter, *InterceptResponseWriter) {
	w, irw := GetOrCreateInterceptWriter(r, w)
	if status > 0 {
		w.WriteHeader(status)
		irw.StatusCode = status
	}
	irw.HoldChunked = chunked
	return w, irw
}

// WithIntercept wraps w in a new response-holding intercept writer and registers it in the request store.
func WithIntercept(r *http.Request, w http.ResponseWriter) (http.ResponseWriter, *InterceptResponseWriter) {
	var irw *InterceptResponseWriter
	irw = NewInterceptResponseWriter(r, w, true)
	rs := util.GetRequestStore(r)
	rs.InterceptResponseWriter = irw
	w = irw
	return w, irw
}

// WithInterceptChunked gets or creates the intercept writer of the request and makes it hold chunked data too.
func WithInterceptChunked(r *http.Request, w http.ResponseWriter) (http.ResponseWriter, *InterceptResponseWriter) {
	w, irw := GetOrCreateInterceptWriter(r, w)
	irw.HoldChunked = true
	return w, irw
}

// GetOrCreateInterceptWriter returns the intercept writer of the request, creating one if it has none.
func GetOrCreateInterceptWriter(r *http.Request, w http.ResponseWriter) (http.ResponseWriter, *InterceptResponseWriter) {
	var irw *InterceptResponseWriter
	rs := util.GetRequestStore(r)
	if rs.InterceptResponseWriter != nil {
		irw = rs.InterceptResponseWriter.(*InterceptResponseWriter)
	}
	if irw == nil {
		w, irw = WithIntercept(r, w)
	}
	return w, irw
}

// GetInterceptWriter returns the intercept writer of the request, or nil if it has none.
func GetInterceptWriter(r *http.Request) *InterceptResponseWriter {
	var irw *InterceptResponseWriter
	rs := util.GetRequestStore(r)
	if rs.InterceptResponseWriter != nil {
		irw = rs.InterceptResponseWriter.(*InterceptResponseWriter)
	}
	return irw
}

// WithHeadersIntercept wraps w in a headers-intercepting writer registered in the request store, except for known non-traffic requests.
func WithHeadersIntercept(r *http.Request, w http.ResponseWriter) (http.ResponseWriter, *HeaderInterceptResponseWriter) {
	var irw *HeaderInterceptResponseWriter
	rs := util.GetRequestStore(r)
	if !rs.IsKnownNonTraffic {
		irw = NewHeadersInterceptResponseWriter(w)
		rs.HeadersInterceptRW = irw
		w = irw
	}
	return w, irw
}

// NewHeadersInterceptResponseWriter wraps w in a writer that keeps the response headers for inspection.
func NewHeadersInterceptResponseWriter(w http.ResponseWriter) *HeaderInterceptResponseWriter {
	return &HeaderInterceptResponseWriter{
		ResponseWriter: w,
		Headers:        w.Header(),
	}
}

// HeadersSent reports whether any response headers have been set.
func (rw *HeaderInterceptResponseWriter) HeadersSent() bool {
	return len(rw.Headers) > 0
}

// postIntercept adds the response status header (tunnel, proxy or goto status as applicable) to the response.
func postIntercept(w http.ResponseWriter, r *http.Request) {
	rs := util.GetRequestStore(r)
	statusCodeText := strconv.Itoa(rs.StatusCode)
	if rs.IsTunnelRequest {
		w.Header()[HeaderGotoTunnel] = r.Header[HeaderGotoRequestedTunnel]
	} else if rs.ProxiedRequest {
		w.Header().Add(HeaderGotoProxyResponseStatus, statusCodeText)
	} else {
		w.Header().Add(HeaderGotoResponseStatus, statusCodeText)
	}
}

// IntereceptMiddleware returns middleware that wraps the response in an intercept writer, runs the optional pre and post handlers around next, records the status, and then sends the held response.
func IntereceptMiddleware(pre, post http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rs := util.GetRequestStore(r)
			var irw *InterceptResponseWriter
			if rs.InterceptChunked {
				w, irw = WithInterceptChunked(r, w)
			} else {
				w, irw = WithIntercept(r, w)
			}
			if pre != nil {
				pre.ServeHTTP(w, r)
			}
			next.ServeHTTP(w, r)
			if !rs.IsKnownNonTraffic && irw != nil {
				rs.StatusCode = irw.StatusCode
			}
			if rs.StatusCode == 0 {
				rs.StatusCode = http.StatusOK
			}
			postIntercept(w, r)
			if post != nil {
				post.ServeHTTP(w, r)
			}
			if irw != nil {
				irw.Proceed()
			}
			payload.DiscardRequestBody(r)
		})
	}
}
