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

package listeners

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"goto/pkg/constants"
	"goto/pkg/server/middleware"
	gototls "goto/pkg/tls"
	"goto/pkg/util"
	"goto/pkg/util/payload"
	"net/http"
	"strconv"
	"strings"

	"github.com/gorilla/mux"
)

var (
	Middleware = middleware.NewMiddleware("listeners", setRoutes, nil)
)

// setRoutes registers the /server/listener routes to add, update, open, close and remove listeners and to manage their certs, keys and CA certs.
func setRoutes(r *mux.Router) {
	server := middleware.RootPath("/server")
	lRouter := util.PathRouter(server, "/listener{s:s|}")
	util.AddRoute(lRouter, "/add", addListener, "POST", "PUT")
	util.AddRoute(lRouter, "/update", updateListener, "POST", "PUT")
	util.AddRouteQ(lRouter, "/{port}/cert/auto/{domain}", autoCert, "spiffeID", "PUT", "POST")
	util.AddRoute(lRouter, "/{port}/cert/autosni", autoSNI, "PUT", "POST")
	util.AddRoute(lRouter, "/{port}/cert/add", addListenerCert, "PUT", "POST")
	util.AddRoute(lRouter, "/{port}/key/add", addListenerKey, "PUT", "POST")
	util.AddRoute(lRouter, "/{port}/cert/remove", removeListenerCertAndKey, "PUT", "POST")
	util.AddRoute(lRouter, "/{port}/cert", getListenerCertOrKey, "GET")
	util.AddRoute(lRouter, "/{port}/key", getListenerCertOrKey, "GET")
	util.AddRoute(lRouter, "/{port}/ca/add", addListenerCACert, "PUT", "POST")
	util.AddRoute(lRouter, "/{port}/ca/clear", clearListenerCACerts, "PUT", "POST")
	util.AddRoute(lRouter, "/{port}/remove", removeListener, "PUT", "POST")
	util.AddRoute(lRouter, "/{port}/open", openListener, "PUT", "POST")
	util.AddRoute(lRouter, "/{port}/reopen", openListener, "PUT", "POST")
	util.AddRoute(lRouter, "/{port}/close", closeListener, "PUT", "POST")
	util.AddRoute(lRouter, "/ports", getListeners, "GET")
	util.AddRoute(lRouter, "/{port}", getListeners, "GET")
	util.AddRoute(lRouter, "", getListeners, "GET")
	util.AddRoute(lRouter, "/{port}/client/certs", getClientCerts, "GET")
	util.AddRoute(lRouter, "/{port}/client/certs/clear", clearClientCerts, "POST")
	util.AddRoute(lRouter, "/client/certs", getClientCerts, "GET")
	util.AddRoute(lRouter, "/client/certs/clear", clearClientCerts, "POST")

}

// addListener adds a listener from the request body.
func addListener(w http.ResponseWriter, r *http.Request) {
	addOrUpdateListenerAndRespond(w, r)
}

// updateListener updates a listener from the request body.
func updateListener(w http.ResponseWriter, r *http.Request) {
	addOrUpdateListenerAndRespond(w, r)
}

// addListenerCert adds the request body as the TLS cert of a listener.
func addListenerCert(w http.ResponseWriter, r *http.Request) {
	addListenerCertOrKey(w, r, false)
}

// addListenerKey adds the request body as the TLS key of a listener.
func addListenerKey(w http.ResponseWriter, r *http.Request) {
	addListenerCertOrKey(w, r, true)
}

// removeListenerCertAndKey removes the cert and key of a listener and reopens it.
func removeListenerCertAndKey(w http.ResponseWriter, r *http.Request) {
	if l := validateListener(w, r); l != nil {
		msg := ""
		if err := RemoveListenerCert(l.Port); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			msg = fmt.Sprintf("Listener [%d] cert removal failed with error %s\n", l.Port, err.Error())
		} else {
			msg = fmt.Sprintf("Cert and Key removed for listener %d, and reopened\n", l.Port)
		}
		fmt.Fprintln(w, msg)
		util.AddLogMessage(msg, r)
	}
}

// addListenerCACert adds the request body to the CA cert pool of a listener and reopens it.
func addListenerCACert(w http.ResponseWriter, r *http.Request) {
	if l := validateListener(w, r); l != nil {
		msg := ""
		data := util.ReadBytes(r.Body)
		if len(data) > 0 {
			l.lock.Lock()
			if l.CACerts == nil {
				l.CACerts = x509.NewCertPool()
			}
			l.CACerts.AppendCertsFromPEM(data)
			l.lock.Unlock()
			if l.ReopenListener() {
				msg = fmt.Sprintf("CA Cert added for listener %d, and reopened\n", l.Port)
			} else {
				w.WriteHeader(http.StatusInternalServerError)
				msg = fmt.Sprintf("CA Cert added for listener %d but failed to reopen\n", l.Port)
			}

		} else {
			w.WriteHeader(http.StatusBadRequest)
			msg = "No payload"
		}
		fmt.Fprintln(w, msg)
		util.AddLogMessage(msg, r)
	}
}

// clearListenerCACerts empties the CA cert pool of a listener and reopens it.
func clearListenerCACerts(w http.ResponseWriter, r *http.Request) {
	if l := validateListener(w, r); l != nil {
		msg := ""
		l.lock.Lock()
		l.CACerts = x509.NewCertPool()
		l.lock.Unlock()
		if l.ReopenListener() {
			msg = fmt.Sprintf("CA Certs cleared for listener %d, and reopened\n", l.Port)
		} else {
			w.WriteHeader(http.StatusInternalServerError)
			msg = fmt.Sprintf("CA Certs cleared for listener %d but failed to reopen\n", l.Port)
		}
		fmt.Fprintln(w, msg)
		util.AddLogMessage(msg, r)
	}
}

// getListenerCertOrKey serves the raw or generated TLS cert or key of a listener.
func getListenerCertOrKey(w http.ResponseWriter, r *http.Request) {
	cert := strings.Contains(r.RequestURI, "cert")
	key := strings.Contains(r.RequestURI, "key")
	if l := validateListener(w, r); l != nil {
		msg := ""
		var err error
		if cert {
			raw := l.RawCert
			if raw == nil && len(l.Certificates) > 0 {
				raw, err = gototls.EncodeX509Cert(l.Certificates[0])
			}
			if raw != nil {
				w.Header().Set(constants.HeaderContentLength, strconv.Itoa(len(raw)))
				w.Header().Set(constants.HeaderContentType, "application/octet-stream")
				w.Write(raw)
				msg = "Listener TLS cert served"
			} else if err != nil {
				msg = fmt.Sprintf("Failed to serve listener tls cert with error: %s", err.Error())
			} else {
				msg = "Failed to serve listener tls cert"
			}
		} else if key {
			raw := l.RawKey
			if raw == nil && len(l.Certificates) > 0 {
				raw, err = gototls.EncodeX509Key(l.Certificates[0])
			}
			if raw != nil {
				w.Header().Set(constants.HeaderContentLength, strconv.Itoa(len(raw)))
				w.Header().Set(constants.HeaderContentType, "application/octet-stream")
				w.Write(raw)
				msg = "Listener TLS key served"
			} else if err != nil {
				msg = fmt.Sprintf("Failed to serve listener tls key with error: %s", err.Error())
			} else {
				msg = "Failed to serve listener tls key"
			}
		} else {
			w.WriteHeader(http.StatusBadRequest)
			msg = "Neither cert nor key requested"
			fmt.Fprintln(w, msg)
		}
		util.AddLogMessage(msg, r)
	}
}

// getClientCerts reports the certs of the clients that connected to a listener, or to all listeners, as YAML.
func getClientCerts(w http.ResponseWriter, r *http.Request) {
	util.AddLogMessage("Sent Active certs", r)
	port := util.GetIntParamValue(r, "port")
	output := GetPeerCerts(port)
	fmt.Fprintln(w, payload.ToYaml(output))
}

// clearClientCerts clears the recorded client certs of a listener, or of all listeners.
func clearClientCerts(w http.ResponseWriter, r *http.Request) {
	util.AddLogMessage("Cleared Active certs", r)
	port := util.GetIntParamValue(r, "port")
	ClearPeerCerts(port)
}

// autoCert generates a cert for the requested domain, with an optional SPIFFE ID, for a listener and reopens it.
func autoCert(w http.ResponseWriter, r *http.Request) {
	if l := validateListener(w, r); l != nil {
		msg := ""
		domain := util.GetStringParamValue(r, "domain")
		spiffeID := util.GetStringParamValue(r, "spiffeID")
		if domain != "" {
			if cert, err := gototls.CreateCertificate([]string{domain}, spiffeID, fmt.Sprintf("%s-%d", l.Label, l.Port)); err == nil {
				l.lock.Lock()
				l.Certificates = []*tls.Certificate{cert}
				l.lock.Unlock()
				if l.ReopenListener() {
					msg = fmt.Sprintf("Cert auto-generated for listener %d\n", l.Port)
				} else {
					msg = fmt.Sprintf("Failed to reopen listener %d for auto-generate cert\n", l.Port)
				}
			} else {
				msg = fmt.Sprintf("Failed to auto-generate cert for listener %d\n", l.Port)
				w.WriteHeader(http.StatusInternalServerError)
			}
		} else {
			msg = fmt.Sprintf("Missing domain for cert auto-generation for listener %d\n", l.Port)
			w.WriteHeader(http.StatusBadRequest)
		}
		fmt.Fprintln(w, msg)
		util.AddLogMessage(msg, r)
	}
}

// autoSNI makes a listener generate certs on demand for any SNI and reopens it.
func autoSNI(w http.ResponseWriter, r *http.Request) {
	if l := validateListener(w, r); l != nil {
		l.lock.Lock()
		l.AutoSNI = true
		l.AutoCert = false
		l.lock.Unlock()
		msg := ""
		if l.ReopenListener() {
			msg = fmt.Sprintf("Listener [%d] configured to auto-generate cert for any SNI", l.Port)
		} else {
			msg = fmt.Sprintf("Failed to reopen listener %d for auto-generate SNI\n", l.Port)
		}
		fmt.Fprintln(w, msg)
		util.AddLogMessage(msg, r)
	}
}

// isListening tells if the listener has the listener of the network that serves its port, or the socket of a UDP port.
func (l *Listener) isListening() bool {
	l.lock.RLock()
	defer l.lock.RUnlock()
	return l.Listener != nil || l.UDPConn != nil
}

// getListeners reports the listener of a port, the listener ports, or all listeners as JSON.
func getListeners(w http.ResponseWriter, r *http.Request) {
	port := util.GetIntParamValue(r, "port")
	ports := strings.Contains(r.RequestURI, "ports")
	// The lock is taken by the getters, and it must not be held here: a waiting writer blocks a reader that takes the
	// lock again.
	if port > 0 {
		payload.WriteJsonPayload(w, GetListenerForPort(port))
	} else if ports {
		payload.WriteJsonPayload(w, GetListenerPorts())
	} else {
		payload.WriteJsonPayload(w, GetListeners())
	}
}

// openListener opens a listener that isn't listening, or reopens one that is.
func openListener(w http.ResponseWriter, r *http.Request) {
	if l := validateListener(w, r); l != nil {
		msg := ""
		if !l.isListening() {
			if l.openListener(true) {
				if l.TLS {
					msg = fmt.Sprintf("TLS Listener opened on port %d\n", l.Port)
				} else {
					msg = fmt.Sprintf("Listener opened on port %d\n", l.Port)
				}
			} else {
				w.WriteHeader(http.StatusInternalServerError)
				msg = fmt.Sprintf("Failed to listen on port %d\n", l.Port)
			}
		} else {
			l.ReopenListener()
			if l.TLS {
				msg = fmt.Sprintf("TLS Listener reopened on port %d\n", l.Port)
			} else {
				msg = fmt.Sprintf("Listener reopened on port %d\n", l.Port)
			}
		}
		fmt.Fprintln(w, msg)
		util.AddLogMessage(msg, r)
	}
}

// closeListener closes a listener that is open.
func closeListener(w http.ResponseWriter, r *http.Request) {
	if l := validateListener(w, r); l != nil {
		msg := ""
		if !l.isListening() {
			w.WriteHeader(http.StatusBadRequest)
			msg = fmt.Sprintf("Port %d not open\n", l.Port)
		} else {
			l.Close()
			msg = fmt.Sprintf("Listener on port %d closed\n", l.Port)
		}
		fmt.Fprintln(w, msg)
		util.AddLogMessage(msg, r)
	}
}

// removeListener closes a listener and removes it from the registered listeners.
func removeListener(w http.ResponseWriter, r *http.Request) {
	if l := validateListener(w, r); l != nil {
		l.lock.Lock()
		if l.Listener != nil {
			l.Listener.Close()
			l.Listener = nil
		}
		if l.UDPConn != nil {
			l.closeUDPConn()
			l.Open = false
		}
		l.lock.Unlock()
		RemoveListener(l)
		LinkForwardListeners()
		msg := fmt.Sprintf("Listener on port %d removed", l.Port)
		fmt.Fprintln(w, msg)
		util.AddLogMessage(msg, r)
	}
}
