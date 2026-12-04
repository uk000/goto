<a name="toc"></a>

# Goto Server Features

`Goto` as a server is useful for doing feature testing as well as chaos testing of client applications, proxies/sidecars, gateways, etc. Or, the server can also be used as a proxy to be put in between a client and a target server application, so that traffic flows through this server where headers can be inspected/tracked before forwarding the requests further. The server can add headers, replace request URI with some other URI, add artificial delays to the response, respond with a specific status, monitor request/connection timeouts, etc. The server tracks all the configured parameters, applying those to runtime traffic and building metrics, which can be viewed via various APIs.

###### <small> [Back to TOC](#toc) </small>

# <a name="goto-response-headers)"></a>
## HTTP Headers
#### Server response headers

`Goto` adds the following common response headers to the http responses it sends (the cases where some of them are missing or replaced are listed after the list):

- `Goto-Host`: identifies the `goto` instance via an auto-generated identity in the format: <PodName>.<Namespace>[<PodIP>](<NodeName>[<HostIP>]@<Cluster>). `Goto` reads the identity of the instance from these environment variables: `POD_NAME` (falls back to the host name, then `local`), `POD_IP` (falls back to the IP address of the local outbound interface, then `localhost`), `NAMESPACE` (falls back to the service account namespace file in a K8s pod, then `local`), `NODE_NAME` (default `LocalNode`), `HOST_IP` (default `0.0.0.0`) and `CLUSTER` (default `LocalCluster`).

  Example, with none of the variables set: `myhost.local[10.0.0.5](LocalNode[0.0.0.0]@LocalCluster)`.
- `Via-Goto`: carries the label of the listener that served the request. By default the label is `[{ip}:{port}][{pod}@{namespace}@{cluster}]`; when `goto` is given the `--label` startup argument, that value takes the place of `{ip}` (`--label foo --ports 8080` gives `[foo:8080][{pod}@{namespace}@{cluster}]`). On the response headers the label is followed by a marker of the kind of request that was served, e.g. `[foo:8080][...](HTTP)`: `(HTTP)` for a regular request (also on a TLS listener), `(Proxy)(HTTP)` for a request served by the HTTP proxy, `(Client)(HTTP)` for the `/client/...` APIs, `(MCP)` for MCP requests and `(A2A)` for A2A requests. `Via-Goto` is also declared as a response trailer: on the responses that `goto` builds from calls to other `goto` instances (HTTP proxy, client invoke API, MCP/A2A clients), it carries one value for `goto` itself and one for each `goto` instance that those calls went through.
- `Goto-Port`: carries the port number on which the request was received
- `Goto-Protocol`: identifies the protocol over which the request was received: `HTTP/1.1`, `HTTPS` (TLS with HTTP/1.1), `H2C` (HTTP/2 without TLS), `HTTP/2` (HTTP/2 over TLS) or `GRPC`
- `Goto-Remote-Address`: remote client's address as visible to `goto`
- `Goto-TLS`, `Goto-mTLS`: `true` or `false`, telling whether the request was received over TLS, and whether the listener requires the client to present a certificate (mTLS)
- `Goto-SNI`: the server name that the client presented via SNI (can be empty); sent for requests received over TLS
- `Goto-Client-Cert`, `Goto-Server-Cert`: sent for requests received over TLS. `Goto-Client-Cert` has the details of the client certificate recorded for the connection (the details of the TLS session if the client presented none), and `Goto-Server-Cert` has the subject, DNS names and issuer of the certificate that the listener served
- `Goto-Response-Status`: HTTP response status code that `goto` responded with. This additional header is useful to verify if the final response code got changed by an intermediary proxy/gateway. 
- `Goto-In-At`: UTC timestamp when the request was received by `goto`
- `Goto-Out-At`: UTC timestamp when `goto` finished processing the request and sent a response
- `Goto-Took`: Total processing time taken by `goto` to process the request
- `Goto-Upstream-Status`: statuses of the calls that `goto` made to other targets while serving the request. The client invoke API sends a JSON array with the status of each call; the HTTP proxy collects the `Goto-Upstream-Status` values sent by the `goto` upstreams (and it is also declared as a response trailer). It is not sent when there were no such calls
- `Request-*`: the request headers are sent back as response headers with the `Request-` prefix (e.g. `Request-User-Agent`), along with `Request-Method`, `Request-Host`, `Request-URI`, `Request-TLS-SNI` and `Request-TLS-Version` (the last two only for TLS requests). Request headers that have `content` in their name (`Content-Type`, `Content-Length`, ...) are not echoed, nor are the headers that were excluded via the [log headers API](../log/README.md) or marked for removal via the [response headers API](response/header/README.md)

Header names are case-insensitive. Over HTTP/1.1 they are sent in canonical form: for example `Goto-TLS`, `Goto-mTLS`, `Goto-SNI` and `Goto-URI-Status` show up as `Goto-Tls`, `Goto-Mtls`, `Goto-Sni` and `Goto-Uri-Status` in the output of `curl`. Over HTTP/2 (and h2c) all header names are in lower case.

The common headers are not sent, or are replaced, in these cases:
- Streaming responses (for example `/stream`) are flushed in chunks before `goto` is done processing the request, so they carry no `Goto-In-At`, `Goto-Out-At`, `Goto-Took` or `Goto-Response-Status`.
- A request served by the HTTP proxy gets the `Goto-Proxy-In-At`, `Goto-Proxy-Out-At`, `Goto-Proxy-Head-Took` and `Goto-Proxy-Response-Status` headers (see below) in place of `Goto-In-At`, `Goto-Out-At`, `Goto-Took` and `Goto-Response-Status`. The ones that the upstream `goto` sent are only passed through when the proxy target is `transparent`.
- A request that is tunneled is answered with the response of the tunnel endpoint, and the `goto` instances that tunneled it add the per-hop headers described under tunnel response headers.
- gRPC calls get their response headers as metadata, see gRPC response headers.
- A readiness probe received while the server is shutting down is answered with `404` and only the `Stopping-Readiness-Request-*` headers (see probe response headers).

The following response headers are added conditionally under different scenarios:

#### Client request headers:
These are request headers that `goto` sends to its targets. They are not response headers, but a `goto` target echoes them back in its response as `Request-*` headers (e.g. `Request-Goto-Target-Id`).

- `From-Goto`, `From-Goto-Host`: Sent by `goto` client with each traffic invocation, passing the label and host id of the client `goto` instance
- `Goto-Request-Id`, `Goto-Target-ID`, `Goto-Target-URL`: Sent by `goto` client with each traffic invocation (`Goto-Target-ID` and `Goto-Target-URL` are also sent on the upstream calls made by the HTTP proxy). RequestID and TargetID are auto-generated from the target name and request counters; the request id is sent only for targets that are configured to send one (the header name is configurable). TargetURL header identifies the URL that `goto` invoked, which can be useful when an intermediate proxy rewrites the URL.
- `Goto-Retry-Count`: Sent by `goto` client instance when traffic invocations are retried (if a target was configured for retries)
- `Goto-Client-TLS`, `Goto-Client-mTLS`: Sent by the `goto` client call APIs: `Goto-Client-TLS` tells whether the call is made over TLS, and `Goto-Client-mTLS` (sent only for TLS calls) tells whether the client presents a certificate
- `Goto-MCP-Server`, `Goto-MCP-Tool`, `Goto-MCP-Request-ID`: Sent by the MCP client with the tool calls that it makes, naming the target MCP server and tool, and the request that the call is a part of
- `Goto-A2A-Server`, `Goto-A2A-Agent`, `Goto-A2A-Request-ID`: Sent by the A2A client with its calls, naming the target server URL and agent, and the request that the call is a part of

#### Proxy response headers
These are sent by the HTTP proxy, which also sends the common headers above (`Goto-Host`, `Goto-Port`, `Via-Goto` and so on, which are those of the proxy). Apart from `Via-Goto` and the status headers listed below, the headers of the upstream responses are not passed on, except those of the first upstream response for a `transparent` target.

- `Goto-Proxy-Response-Status`: HTTP response status code that `goto` proxy instance responded with. Upstream's response status code is preserved in another header listed below.
- `Goto-Proxy-In-At`: UTC timestamp when the request was received by the `goto` proxy instance
- `Goto-Proxy-Out-At`: UTC timestamp when the `goto` proxy instance finished processing the request and sent a response
- `Goto-Proxy-Head-Took`: Time taken by the `goto` proxy instance from receiving the request to sending the head of the response
- `Goto-Proxy-Took`: Time taken by the `goto` proxy instance from the first byte of the request to the last byte of the response. It is sent as a response header, and is also declared in `Trailer` and repeated after the body when the response is chunked
- `Goto-Proxy-Upstream-Status`: the statuses that the proxy's upstream services responded with, as JSON by target and endpoint (e.g. `{"t1":{"ep1":200}}`), which may be different than the status `goto` responded with to the downstream client. A call that failed without a response is `503` (the proxy answers `503` for it too, or `502` when no upstream was called), and an endpoint that was called several times has the list of the statuses of its calls (e.g. `{"t1":{"ep1":[200,500]}}`). The statuses of this proxy are the first value. When an upstream is itself a `goto` proxy, the `Goto-Proxy-Upstream-Status` that it returned is included as an additional value after it. A proxy that streams sends this as a trailer instead of a header (its status line and head are sent before all the upstreams have answered), so it is read after the body
- `Goto-Proxy-Delay`: any delay added to the request/response by `goto` as a proxy
- `Goto-Client-Cert`: set by the proxy to the details of the certificates presented by the upstreams that it called over TLS (one JSON value per call), replacing the common header of that name

The following are sent only by the gRPC proxy (as response headers of the calls that it proxies); the HTTP proxy does not send them:
- `Goto-Proxy-Host`: identifies the `goto` instance that acted as a proxy for this call
- `Goto-Proxy-Port`: port number on which the `goto` proxy instance received this call
- `Proxy-Via-Goto`: label of the `goto` listener that acted as a proxy for this call. The `Via-Goto` header of the call also gets a value with the `(Proxy)` suffix (`(proxy)` for streaming calls)
- `Goto-Proxy-Upstream-Took`: Total roundtrip time the proxy's upstream call took (unary calls only)
- `Goto-Proxy-Delay`: any delay added to the call by the proxy (unary calls only)
- `TeeProxy-Goto-Host`, `TeeProxy-Goto-Port`, `TeeProxy-Via-Goto`: sent when a response is replayed by the gRPC tee proxy

#### CONNECT proxy response headers
A port in CONNECT mode (see the [CONNECT proxy](../proxy/tcp/README.md#http-connect-proxy)) has headers of its own, which are none of the `Goto-Proxy-*` ones above, so the two proxies can be told apart. The proxy sends them to any client, `curl -x` included (`-v` shows the answer to the CONNECT request). The one header that it shares with the other proxy is `Via-Goto`, which has the label of the listener followed by `(Proxy)(HTTP)`, in the answer to the CONNECT request and in the responses of a tunnel that carries HTTP.
- `Goto-Connect-Proxy-Took`: time taken by the proxy from the first byte of the request to the answer to the CONNECT request, and, in the responses of a tunnel that carries HTTP, to the head of each response
- `Goto-Connect-Proxy-Delay`: any delay that the proxy added, in the same two places
- `Goto-Connect-Proxy-DNS-Took`, `Goto-Connect-Proxy-Dial-Took`: how much of the time of the answer to the CONNECT request went to resolving the name of the destination, and to connecting to it (only in the answer)
- `Goto-Connect-Proxy-Host`, `Goto-Connect-Proxy-Port`, `Goto-Connect-Proxy-Remote-Address`, `Goto-Connect-Proxy-Upstream-Status`: the identity of the proxy, the address of the client, and the status that the destination answered with, as JSON by target and endpoint (both are the destination), like `Goto-Proxy-Upstream-Status` (only in the responses of a tunnel that carries HTTP)

#### Tunnel response headers:
A request that goes through a `goto` tunnel (see [Tunnels](../tunnel/README.md)) is answered with the response of the tunnel endpoint, which has the common headers of the endpoint, and the `goto` instances that tunneled the request add headers that are named for their position in the tunnel chain. The identity headers of the tunneling instance have the position after an underscore (`_0` for the first one), and the timing headers have the number of the hop after a dash, counting from `1`:
- `Goto-Tunnel-Host_<seq>`: identifies the `goto` instance host through which this request was tunneled
- `Via-Goto-Tunnel_<seq>`: identifies the `goto` instance label through which this request was tunneled
- `Goto-Port_<seq>`, `Goto-Protocol_<seq>`, `Goto-Remote-Address_<seq>`, `Goto-SNI_<seq>`: the port, protocol, remote address and SNI of the request as received by the tunneling `goto` instance
- `Goto-In-At-<seq>`: UTC timestamp when the request was received by a `goto` in the tunnel chain
- `Goto-Out-At-<seq>`: UTC timestamp when the request finished processing by the `goto` tunnel instance
- `Goto-Took-<seq>`: Total processing time taken by the `goto` tunnel instance
- `Goto-Tunnel`: sent when the request was tunneled by the `Goto-Tunnel` request header, carrying the tunnel endpoints that the request asked for

#### Use-case based response headers:
- `Goto-Response-Delay`: set if `goto` applied a delay to the response: the configured response delay, a URI-specific delay, or a delay requested via the `/delay` or `/status` APIs. The value is the delay that was applied.
- `Goto-Payload-Content-Type`: set if `goto` sent a configured response payload
- `Goto-Payload-Length`: set if `goto` sent a configured response payload as raw bytes (it is not set for a payload sent as JSON or as a stream), and for the random payload sent by `/response/payload/{size}`
- `Goto-Payload-Count`: set if the configured response payload is a stream, carrying the number of chunks in the payload
- `Goto-Chunk-Count`, `Goto-Chunk-Length`, `Goto-Chunk-Delay`, `Goto-Stream-Length`, `Goto-Stream-Duration`: set when client requests a streaming response (`Goto-Stream-Duration` only when a duration is requested)
- `Goto-Requested-Status`: set when `/status` API request is made requesting a specific status
- `Goto-Forced-Status`, `Goto-Forced-Status-Remaining`: set when a configured custom response status is applied to a response that didn't have a URI-specific response status. `Goto-Forced-Status-Remaining` is the number of calls left after this one while a count runs, and `-1` for a status that was set without a count; it is not sent for the call that uses the count up (for gRPC, MCP and A2A calls it is always sent, `0` included)
- `Goto-URI-Status`, `Goto-URI-Status-Remaining`: set when a configured custom response status is applied to a uri. `Goto-URI-Status-Remaining` is only there while more calls are left
- `Goto-Status-Flip`: set when a flip-flop status request resulted in a status change from the previous response's status (the value is the previous status; see the feature to understand it better)
- `Goto-Filtered-Request`: set (to `true`) when a request is filtered due to a configured `ignore` or `bypass` filter
- Custom headers: the headers that were configured with the [response headers API](response/header/README.md) (`/response/headers/add/{header}={value}`) are added to all the responses of the port, with the names and values that were configured

#### MCP and A2A response headers
- `Goto-MCP-Server`: ID of the MCP server that served the request
- `Goto-Server`: also carries the ID of the MCP server, sent for the MCP servers that were added via the MCP APIs (not for the default servers)
- `Goto-MCP-Tool`: name of the tool, when the request URI addresses a tool of the MCP server
- `Goto-A2A-Server`, `Goto-A2A-Agent`: ID of the A2A server and of the agent that served the request
- `Goto-Forced-Status`, `Goto-Forced-Status-Remaining`: set when a forced status is applied to an MCP or A2A call, as described above

#### gRPC response headers
A call to the `Goto` gRPC services gets these headers as response metadata:
- `Goto-Host`, `Via-Goto` (the label of the listener, without the `(HTTP)` marker), `Goto-Port`, `Goto-Remote-Address`
- `Goto-Protocol`: `gRPC`
- `Goto-RPC-Method`: the full method that was called
- `Request-<name>`: each request metadata entry, with the `Request-` prefix (the `:` of pseudo headers such as `:authority` is dropped)
- `Goto-Forced-Status`, `Goto-Forced-Status-Remaining`: set when a forced status is applied to the call, which then fails with `Internal` and the message `Goto-Forced-Status={status}`

The calls to the other gRPC services that `goto` serves (the generic gRPC server) are run through the same middleware chain as the HTTP requests, and the response headers that the chain sets are sent back as the response metadata of the call.

#### Probe response headers
The responses to the readiness and liveness probe URIs carry the common headers too, and the following ones:
- `Readiness-Request-*`: prefix is added to all request headers for Readiness probe requests (along with `Readiness-Request-Method`, `Readiness-Request-Host` and `Readiness-Request-URI`)
- `Liveness-Request-*`: prefix is added to all request headers for Liveness probe requests (along with `Liveness-Request-Method`, `Liveness-Request-Host` and `Liveness-Request-URI`)
- `Readiness-Request-Count`: header added to readiness probe responses, carrying the number of readiness requests received so far
- `Readiness-Overflow-Count`: header added to readiness probe responses, carrying the number of times readiness request count has overflown
- `Liveness-Request-Count`: header added to liveness probe responses, carrying the number of liveness requests received so far
- `Liveness-Overflow-Count`: header added to liveness probe responses, carrying the number of times liveness request count has overflown
- `Stopping-Readiness-Request-*`: set when a readiness probe is received while `goto` server is shutting down (after the stop signal, during the shutdown delay). The response has status `404` and only these headers (`Stopping-Readiness-Request-Method`, `-Host`, `-URI` and one for each request header), without any of the common headers. The other requests are served as usual during the shutdown delay.


###### <small> [Back to TOC](#toc) </small>

# <a name="goto-server-logs"></a>

### Goto Logs

`goto` server logs are generated with a useful pattern to help figuring out the steps `goto` took for a request. Each log line tells the complete story about request details, how the request was processed, and response sent. Each log line contains the following segments separated by `-->`:

<details>
<summary>Goto Log Format</summary>

- Request Timestamp
- Listener Label: label of the listener that served the request
- Local and Remote addresses (if available)
- Request Protocol
- Request Host (from Host request header)
- Request Content Length
- Request Headers (if logging enabled)
- Request Body Length (if logging enabled)
- Request Body or Request Mini Body (first and last 50 characters from request body) (if logging enabled)
- Request URI, Protocol and Method
- Action(s) taken by `goto` (e.g. delaying a request, echoing back, responding with custom payload, etc.)
- Response Headers (if logging enabled)
- Response Status Code (final code sent to client after applying any configured overrides)
- Response Body Length
- Response Body or Response Mini Body (first and last 50 characters from response body) (if logging enabled)

`goto` client, invocation, job, proxy and tunnel logs produce multiline logs for the tasks being performed.

#### Sample server log line:

```
2021/07/31 16:38:07.400110 [Goto] --> LocalAddr: [[::1]:8080], RemoteAddr: [[::1]:52103], Protocol [HTTP/1.1], Host: [localhost:8080], Content Length: [154] --> Request Headers: {"Accept":["*/*"],"Content-Length":["154"],"Content-Type":["application/x-www-form-urlencoded"],"User-Agent":["curl/7.76.1"]} --> Request Body Length: [154] --> Request Mini Body: [a1234567890b1234567890c1234567890d1234567890e12345...567890k1234567890l1234567890m1234567890n1234567890] --> Request URI: [/hello], Protocol: [HTTP/1.1], Method: [POST] --> Responding with configured payload of length [154] and content type [text/plain] for URI [/hello] --> Response Status Code: [200] --> Response Body Length: [154] --> Response Mini Body: [a1234567890b1234567890c1234567890d1234567890e12345...567890k1234567890l1234567890m1234567890n1234567890]
```
</details>

# <a name="listeners"></a>
## Listeners

#### Features
- The server starts with a bootstrap http listener. When startup arg `--ports` is used, the first port in the list is treated as the bootstrap port and is forced to be an HTTP port (`--port` sets it when `--ports` is not used; the default is 8080). Two more listeners are always added at startup: a JSON-RPC listener on `--rpcPort` (default 3000, serves MCP and A2A traffic; if it is in use at startup, the listener takes the next free port, which then is the instance's JSON-RPC port) and a gRPC listener on `--grpcPort` (default 1234; if it is in use at startup, e.g. by another instance on the same host, the listener takes the next free port, which then is the instance's gRPC port).
- The bootstrap port is not meant to be managed via listeners APIs. The APIs do not reject it, but the server itself holds the port, so a restart cannot bind it: an `add` (or `update`) on the bootstrap port waits for 25s (5 attempts, 5s apart) and then answers `200 Listener {port} already present, failed to restart.`. A startup config file (`--config`) cannot reconfigure the bootstrap, JSON-RPC and gRPC ports either; it logs an error and skips them.
- The `listeners APIs` let you manage/open/close an arbitrary number of HTTP/HTTPS/TCP/TCP+TLS/gRPC/UDP listeners (except the default bootstrap listener that is set as HTTP and cannot be modified). 
- All HTTP listener ports respond to the same set of API calls, so any of the admin APIs described in this document as well as any arbitrary URI call for runtime traffic can be done via any active HTTP listener. 
- Any of the TCP operations described in the TCP section can be performed on any active TCP listener, and any of the gRPC operations can be performed on any gRPC listener. 
- The HTTP listeners perform double duty of also acting as gRPC listeners, but listeners explicitly configured as `gRPC` act as `gRPC-only` and don't support HTTP operations. See `gRPC` section later in this doc for details on gRPC operations supported by `goto`.
- A TLS listener accepts plain-text clients as well as TLS clients on the same port: `goto` looks at the first byte of each connection to tell them apart.
- `/server/listeners` API lets you view a list of configured listeners, including the default bootstrap listener. Both `/server/listeners` and `/server/listener` (singular) are accepted in all the URIs below.
- Listeners can also be declared in a startup config file (key `listeners`, see the `--config` argument in the [command arguments](../../cmd/README.md#startup-config-files)); the sample config is [sample-listeners-config.yaml](listeners/sample-listeners-config.yaml).

#### <a name="listener-startup-ports"></a>Startup listeners: the `--ports` argument
`--ports` takes a comma-separated list of `{port}[/{protocol}[/{option}]]` entries, for example:

```
--ports 8080,8081/http,8443/https,8444/https/mtls,8445/https/mtlss,8000/tcp,8001/tcp/->8443,9000/tls,10000/grpc,3000/rpc
```

> A `udp` entry (`5353/udp`) opens a UDP listener at startup that echoes back the packets it receives. UDP listeners can also be added with the listener API (`{"port":5353,"protocol":"udp","open":true}`) or through a startup config file. See [UDP Server](#udp-apis). A `udps` entry (`5354/udps`) opens one whose traffic is encrypted with DTLS or QUIC.

- The first entry is the bootstrap HTTP port, and its protocol is always `http` (anything else given for it is ignored).
- `{protocol}` is any value from the protocols table below. When it is left out the port is an `http` port.
- `{option}` is one of `mtls` (the TLS listener requires a client certificate, without verifying it), `mtlss` (requires a client certificate and verifies it against the CA certs of the listener), or `->{port}` (forward: a `tcp` listener relays its connections to the listener on that port). The common name of the auto-generated certs is not part of the entry: it comes from the `--cn` argument (default `goto.goto`).
- An invalid port number (not an integer, or outside 1-65535) stops the process at startup (`Error: Invalid port [N]`). A port that is repeated in the list is logged as `Error: Duplicate port [N]` and skipped.
- Startup listeners get the label `[{ip}:{port}][{pod}@{namespace}@{cluster}]` (when `--label` is given it replaces `{ip}`, for every listener, the bootstrap one included). TLS startup listeners use auto-generated certs.

#### <a name="listener-protocols"></a>Protocols
`protocol` (in the listener JSON, or in `--ports`) is not case sensitive. These values are understood:

|`protocol`|Serves|TLS|Reported `l8Proto`|Notes|
|---|---|---|---|---|
| `http` | HTTP/1.x and cleartext HTTP/2 (h2c) | no | `h2c` | |
| `http1` | HTTP/1.x only | no | `http` | Stored as protocol `http`. Use to test clients when HTTP/2 is explicitly disallowed. |
| `https` | HTTP/1.x and HTTP/2 | yes | `h2` | A cert is auto-generated unless one is added. |
| `https1` | HTTP/1.x only | yes | `https` | Stored as protocol `https`. |
| `httpss` | HTTP/1.x and HTTP/2 | yes | `h2` | Same as `https` with `verifyClientCert` on (a client cert is verified if the client presents one). |
| `grpc` | gRPC only (no HTTP APIs) | no | `grpc` | |
| `grpcs` | gRPC only | yes | `grpc` | Stored as protocol `grpc`. **Known issue:** the listener does not offer ALPN `h2` in the TLS handshake, so gRPC clients that enforce ALPN (grpc-go 1.67 and later, including the goto client) cannot connect to it. Tracked as bug RPX-27 in `bug-report/`. |
| `grpcss` | gRPC only | yes | `grpc` | Same as `grpcs` with `verifyClientCert` on (same ALPN known issue). |
| `xds` | gRPC with the XDS server | no | `xds` | Stored as protocol `grpc`. |
| `jsonrpc`, `rpc` | JSON-RPC over HTTP/2 (MCP, A2A) | no | `jsonrpc` | Stored as protocol `http`. |
| `jsonrpcs`, `rpcs` | JSON-RPC over HTTP/2 | yes | `jsonrpc` | Stored as protocol `https`. |
| `tcp` | raw TCP, see the [TCP Server](tcp/README.md) | no | `tcp` | |
| `tls` | raw TCP over TLS | yes | `tcp` | |
| `udp` | UDP: echoes the packets back, or proxies them if the port has a [UDP proxy](#udp-apis) | no | `udp` | |
| `udps` | UDP with DTLS and QUIC, see [UDP APIs](#udp-apis) | yes | `udps` | A cert is auto-generated unless one is added. `mTLS` and `alpn` apply to it. Protocol `udp` with `tls: true` is the same listener (see the `tls` field). |

> A `protocol` that is not in this table is not rejected: the listener is created as a `tcp` listener. A typo such as `htp` therefore gives a TCP listener.

> For any TLS protocol, `goto` sets `autoCert` when no certificate was given, so the listener serves a self-signed cert generated for its `commonName` (default `goto.goto`).

#### Prefixing APIs with `/port={port}`
- Several configuration APIs (used to configure server features on `goto` instances) support `/port={port}/...` URI prefix to allow use of one listener to configure another listener's HTTP features. This allows for configuring another listener that might be closed or otherwise inaccessible when the configuration call is being made.
- For example, the API `http://localhost:8081/probes/readiness/set/status=503` that's meant to configure readiness probe for listener on port 8081, can also be invoked via another port as `http://localhost:8080/port=8081/probes/readiness/set/status=503`. 

#### TLS Listeners
`Goto` provide following kind of TLS listeners, configured via `protocol` field (in listener config JSON or at startup):
- Protocol: `https`
  - Serve HTTPS traffic over both HTTP/1.x and HTTP/2 protocol.
- Protocol: `https1`
  - Serve HTTPS traffic over HTTP/1.x only with no HTTP/2 upgrade support. This can be useful for testing a client behavior when server explicitly disallows HTTP/2.
- Protocol: `grpcs`
  - Serve gRPC traffic over TLS
- Protocol: `tls`
  - Serve TCP traffic over TLS

#### Client certificates (mutual TLS)
Two fields of the listener decide what the listener asks of the client, and they combine like this:

|`mTLS`|`verifyClientCert`|Server behaviour|
|---|---|---|
| false | false | The client is not asked for a certificate. |
| false | true | The client may present a certificate; it is verified if it does. |
| true | false | The client must present a certificate, but it is not verified. |
| true | true | The client must present a certificate that is verified against the CA certs of the listener (added with `/server/listeners/{port}/ca/add`). |

For HTTP and gRPC listeners, `verifyClientCert` can only be switched on by choosing protocol `httpss` or `grpcss` (see the limitation in the schema below); in `--ports` use `https/mtlss` for `mTLS` plus verification, or `https/mtls` for `mTLS` without it.

The certificates that clients present are recorded per listener, and can be read with `GET /server/listeners/client/certs` (all listeners) or `GET /server/listeners/{port}/client/certs`, and cleared with `POST` on `.../client/certs/clear`.

#### Auto Certs 
- TLS listeners created via startup command arg use auto-generated certs by default, but custom certs can be deployed for these listeners via admin APIs.
- For TLS listeners created via admin APIs (JSON), you can choose to use auto-certs or custom certs.
- Common name of the auto-generated certs can be supplied both for startup listeners as well as via admin APIs. If no common name supplied, the default common name `goto.goto` is used.
- API `/server/listeners/{port}/cert/auto/{domain}?spiffeID={spiffeID}` allows you to convert any existing listener to TLS with auto-cert. The API auto-generates a cert for the listener if not already present, and reopens it in TLS mode. The `spiffeID` query parameter must be present (the URI answers `404` without it), but its value can be empty (`?spiffeID=`). When a value is given, it is added to the certificate as a URI SAN.
- APIs `/server/listeners/{port}/cert/add` and `/server/listeners/{port}/key/add` allow you to add your own cert and key to a listener (PEM, in the request body). After invoking these two APIs to upload cert and private key, you must explicitly call `/server/listeners/{port}/reopen` to make the listener serve TLS traffic.
- `cert/remove` drops the cert and key, turns TLS off for the listener and reopens it, so it serves plain traffic.

> &#x1F4DD; <small><i>Known issues with converting a listener that was added as plain `http`: `cert/auto/{domain}` answers success and reports `"tls": true`, but the socket keeps serving plain-text until the listener is reopened once more, so call `POST /server/listeners/{port}/reopen` after it. `cert/autosni` answers success but a plain listener stays plain (`"tls": false`), however often it is reopened. `cert/autosni` works on a listener that is TLS from the start: add it as `{"protocol":"https","autoSNI":true}`, or call `cert/autosni` on a listener that is already serving TLS.</i></small>


#### Auto SNI
- API `/server/listeners/{port}/cert/autosni` allows you to configure a TLS listener to auto-generate certs on-the-fly to match the SNI presented by the client. The listener behavior in this mode is different than `cert/auto/{domain}` API mode in that:
  - In `auto-cert` mode, the listener auto-generates one cert for the given common name and always uses that one cert regardless of what  SNI the client presents. This leaves open the possibility of a mismatch between the server name requested by the client and the cert presented by the server.
  - In `cert/autosni` mode, the listener always presents correct certs matching the SNI requested by the client. This ensures there will never be a server name mismatch.

> Whether you should use auto-cert mode or auto-SNI mode depends on your testing requirements. `Auto-Cert` mode allows for negative testing with cert mismatch, whereas `Auto-SNI` ensures there will never be a cert mismatch (although still self-signed certs).

> &#x1F4DD; <small><i>Goto maintains a cert cache for auto-sni listeners so that it only generates a cert upon first call for a server name on a listener port, and reuses that cert upon subsequent calls for the same server name</i></small>

> &#x1F4DD; <small> See TCP and gRPC Listeners section later for details of TCP or gRPC features </small>

### Listeners APIs
|METHOD|URI|Description|
|---|---|---|
| POST, PUT  | /server/listeners/add           | Add a listener. [See Listener Payload JSON Schema](#listener-json-schema). If a listener already exists on the port it is restarted with the new config, as for `update`. |
| POST, PUT  | /server/listeners/update        | Update an existing listener (same behaviour as `add`: the payload replaces the listener on that port, which is restarted if it was open). |
| POST, PUT  | /server/listeners<br/>/`{port}`/cert/auto/`{domain}`<br/>?spiffeID=`{spiffeID}`   | Auto-generate certificate for the given domain and service on this listener. Listener is automatically reopened as a TLS listener serving this cert. The `spiffeID` query parameter is mandatory, and can be empty. |
| POST, PUT  | /server/listeners<br/>/`{port}`/cert/autosni   | The listener will auto-generate a certificate on-the-fly to always match the SNI presented by the client in any arbitrary call. Listener is automatically reopened as a TLS listener after this API call. |
| POST, PUT  | /server/listeners<br/>/`{port}`/cert/add   | Add/update certificate (PEM, request body) for a listener. Presence of both cert and key results in the port serving HTTPS traffic when opened/reopened. |
| POST, PUT  | /server/listeners<br/>/`{port}`/key/add   | Add/update private key (PEM, request body) for a listener. Presence of both cert and key results in the port serving HTTPS traffic when opened/reopened. |
| POST, PUT  | /server/listeners<br/>/`{port}`/cert/remove   | Remove certificate and key for a listener and reopen it to serve HTTP traffic instead of HTTPS. |
| GET  | /server/listeners/{port}/cert   | Get the certificate currently being used by the given listener (PEM, `application/octet-stream`; an empty body if the listener has none). |
| GET  | /server/listeners/{port}/key   | Get the private key currently being used by the given listener (PEM, `application/octet-stream`; an empty body if the listener has none). |
| POST, PUT  | /server/listeners<br/>/{port}/ca/add   | Add a CA root certificate (PEM, request body) to be used for client mutual TLS on this listener. If mTLS is enabled on a listener, one or more CA certificates must be added for the listener to validate client certificates. The listener is reopened. |
| POST, PUT  | /server/listeners/{port}/ca/clear   | Remove all CA root certificates configured on this listener, and reopen it. |
| GET  | /server/listeners/client/certs<br/>/server/listeners/{port}/client/certs | Get the certificates that clients presented to all listeners, or to one listener (YAML, one entry per port, `{}` when none). |
| POST | /server/listeners/client/certs/clear<br/>/server/listeners/{port}/client/certs/clear | Clear the recorded client certificates of all listeners, or of one listener. Answers `200` with an empty body. |
| POST, PUT  | /server/listeners<br/>/`{port}`/remove | Remove a listener|
| POST, PUT  | /server/listeners<br/>/`{port}`/open   | Open an added listener to accept traffic|
| POST, PUT  | /server/listeners<br/>/`{port}`/reopen | Close and reopen an existing listener if already opened, otherwise open it. (`open` does the same: it reopens a listener that is open.) |
| POST, PUT  | /server/listeners<br/>/`{port}`/close  | Close an added listener|
| GET        | /server/listeners/`{port}`               | Get details of a chosen listener. A port that has no listener answers `200` with an empty body; a `{port}` that is not a number returns the list of all listeners. |
| GET        | /server/listeners               | Get a list of listeners, by port. The list of listeners in the output includes the default startup port even though the default port cannot be mutated by other listener APIs. |
| GET        | /server/listeners/ports         | Get the L8 protocol (`h2c`, `h2`, `tcp`, `udp`, `grpc`, `jsonrpc`, ...) of each listener port, e.g. `{"8080":"h2c","9000":"tcp"}`. |


<br/>
<a name="listener-json-schema"></a>
<details>
<summary>Listener JSON Schema</summary>

The payload of `add`/`update` is a Listener. All fields except `port` are optional. JSON field names are matched case-insensitively (the sample YAML config writes `mtls`, the output writes `mTLS`). The same schema is used in a startup config file, where the `listeners` map is keyed by port and the `port` field is taken from the key.

|Field|Data Type|Description|
|---|---|---|
| listenerID    | string | Read-only field identifying the listener's port and current generation, e.g. `8081-2`. Empty until the listener is opened for the first time. |
| label    | string | Label to be applied to the listener. This can also be set/changed via REST API later. Defaults to `[{ip}:{port}][{pod}@{namespace}@{cluster}]`. |
| hostLabel    | string | The host label is auto-generated and assigned to the listeners to uniquely identify the host while still differentiating between multiple listeners active on the `goto` instance. Its format is `<pod>.<namespace>[<podIP>](<node>[<hostIP>]@<cluster>)`. Host Label is also sent back in the `Goto-Host` response header.  |
| port     | int    | Port on which the new listener will listen on. Required, 1-65535 (otherwise `[Invalid port number: N]`). |
| forward  | int    | For a `tcp` listener: the port of another listener of this `goto` instance to which every connection is relayed. 0 means no forwarding. The target is looked up again each time a listener is added or removed. |
| protocol | string | See the [protocols table](#listener-protocols): `http`, `http1`, `https`, `https1`, `httpss`, `grpc`, `grpcs`, `grpcss`, `xds`, `jsonrpc`/`rpc`, `jsonrpcs`/`rpcs`, `tcp`, `tls`, `udp`, or `udps`. Protocol `tls` implies TCP+TLS and `grpcs` implies gRPC+TLS as opposed to `tcp` and `grpc` being plain-text versions. Unknown values give a `tcp` listener. The output shows the stored (normalised) value. |
| l8Proto | string | Read-only. The L8 protocol derived from `protocol`: `h2c`, `http`, `h2`, `https`, `grpc`, `xds`, `jsonrpc`, `tcp`, `udp`, `udps`. |
| uds | string | Optional Unix domain socket path. If set, the listener binds this socket instead of TCP `port` (which remains the listener's ID). Not supported for UDP. See [Unix Domain Sockets](../../docs/listeners-example.md#unix-domain-sockets-uds). |  
| alpn | ALPN | Optional ALPN config of a TLS listener, see [ALPN config](#listener-alpn). |
| open | bool | Controls whether the listener should be opened as soon as it's added. Also reflects the listener's current status when queried. It is `false` when left out. |
| autoCert | bool | Controls whether a TLS certificate should be auto-generated for an HTTPS or TLS listener. If enabled, the TLS cert for the listener is generated using the `CommonName` field if configured, or else the cert common name is defaulted to `goto.goto`. Set automatically for a TLS protocol that has no cert. |
| autoSNI | bool | If enabled, the listener generates a certificate on the fly for the SNI that each client presents (see `cert/autosni`). |
| commonName | string | If given, this common name is used to generate self-signed cert for this listener. |
| spiffeID | string | SPIFFE ID to embed in the generated cert (or the one loaded from a SPIFFE workload API). |
| altNames | []string | Subject alternate names for the generated cert. |
| tls | bool | Reports whether the listener serves TLS. It is derived from `protocol` (`https`, `https1`, `httpss`, `grpcs`, `grpcss`, `jsonrpcs`, `tls`, `udps`) and from the cert APIs: choose a TLS protocol to get TLS, rather than setting this field. **The exception is `udp`**: `protocol: udp` with `tls: true` makes a secure UDP listener, the same as `protocol: udps`, so that UDP listeners are configured with the `tls` field like the other ones (TLS is not what UDP has: the packets are encrypted with DTLS and QUIC). `protocol: udps` is secure whether `tls` is set or not. |
| mTLS | bool | Controls whether the HTTPS or TLS listener should require clients to present a certificate. Whether the certificate is verified depends on `verifyClientCert`, see [Client certificates](#client-certificates-mutual-tls). CA certs can be added to a listener using API `/server/listeners/{port}/ca/add`. |
| verifyClientCert | bool | Controls whether a client certificate is verified against the listener's CA certs. Set by protocols `httpss` and `grpcss`. **Known limitation:** for the other HTTP and gRPC protocols (`http`, `https`, `grpcs`, ...) the value in the payload is overwritten with `false` when the listener is added, so use `httpss`/`grpcss` (with `mTLS: true`) to get verified client certificates. The value is kept for `tcp` and `tls` listeners. |
| tcp | TCPConfig | Supplemental TCP config for a TCP listener. See TCP Config JSON schema under `TCP Server` section. **Known limitation:** a `tcp` block inside the listener payload (also in a startup config file) is not applied to the listener, and the listener then resets its connections. Add the listener without the block and call `POST /server/tcp/{port}/configure` instead. |
| isHTTP, isH2, isGRPC, isJSONRPC, isTCP, isUDP, isXDS | bool | Read-only flags derived from `protocol`. |
| generation | int | Read-only. Counts the times the listener has been opened or reopened (0 if never opened). |
| serverCert | object | Read-only. For a TLS listener, the subject, DNS names, issuer and start time of the certificate that it serves (`null` for a plain listener). |

</details>

<a name="listener-alpn"></a>
<details>
<summary>ALPN config</summary>

The `alpn` field of a TLS listener controls which application protocols the listener negotiates, and can optionally run a scripted exchange of bytes ("handshake") on a TCP connection once a protocol has been negotiated.

|Field|Data Type|Description|
|---|---|---|
| protos | []string | ALPN protocol names offered in addition to `h2` (which an HTTP/2 listener always offers). |
| keepDefault | bool | Used by `goto` as a client (transport) only; it has no effect on a listener. |
| handshake.protos | []string | The handshake runs only if the negotiated protocol is in this list. If empty, it runs for any protocol. |
| handshake.seq | []step | The steps, run in order. A step has either a `read` or a `write`. |
| read.len | uint | Number of bytes to read in this step. |
| read.nextSize | bool | The first 4 bytes read are a big-endian unsigned integer that is the number of bytes to read in the next `read` step (`len` must be at least 4). |
| read.collect | bool | Keep the bytes that were read in this step (the "preamble" data). |
| write.preamble | string | Bytes to write, hex-encoded. |

Sample (from [sample-listeners-config.yaml](listeners/sample-listeners-config.yaml)):

```yaml
8000:
  protocol: tcp
  open: true
  forward: 8443
  alpn:
    handshake:
      protos: ["istio-peer-exchange"]
      seq:
      - read: {len: 8}
      - read: {len: 4, nextSize: true}
      - read: {collect: true}
      - write: {preamble: "a16e3c2e54424d45000000140a120a044e414d45120a0a08746573742d706f64"}
```

</details>

<br/>
<details>
<summary>Listener API Examples</summary>

Minimal payload (an HTTP listener that is added but not opened; opening it is a separate call):

```
curl -X POST localhost:8080/server/listeners/add --data '{"port":8081}'
# Listener 8081 added.
curl -X POST localhost:8080/server/listeners/8081/open
# Listener opened on port 8081
```

Rich payload (an HTTPS listener with an auto-generated cert for `foo.com` with extra SANs, client certificates required and verified, and ALPN protocols):

```
curl -X POST localhost:8080/server/listeners/add --data '{
  "port": 8443, "protocol": "https", "label": "https-8443", "open": true,
  "autoCert": true, "commonName": "foo.com", "altNames": ["a.foo.com", "b.foo.com"],
  "mTLS": true, "verifyClientCert": true,
  "alpn": {"protos": ["istio", "istio-h2"]}
}'
# Listener 8443 added and opened.
curl -X POST localhost:8080/server/listeners/8443/ca/add --data-binary @ca.pem
# CA Cert added for listener 8443, and reopened
```

Certificate APIs:

```
curl -X POST 'localhost:8080/server/listeners/8443/cert/auto/bar.com?spiffeID='
# Cert auto-generated for listener 8443
curl -X POST localhost:8080/server/listeners/8443/cert/autosni
# Listener [8443] configured to auto-generate cert for any SNI (on a listener that already serves TLS)
curl -X POST localhost:8080/server/listeners/8443/cert/add --data-binary @cert.pem
# Cert added for listener 8443
curl -X POST localhost:8080/server/listeners/8443/key/add --data-binary @key.pem
# Key added for listener 8443
curl -X POST localhost:8080/server/listeners/8443/reopen
# TLS Listener reopened on port 8443
curl localhost:8080/server/listeners/8443/cert
curl -X POST localhost:8080/server/listeners/8443/cert/remove
# Cert and Key removed for listener 8443, and reopened
curl localhost:8080/server/listeners/client/certs
```

Other calls:

```
curl localhost:8080/server/listeners/8443
curl localhost:8080/server/listeners/ports
curl -X POST localhost:8080/server/listeners/8443/close
# Listener on port 8443 closed
curl -X POST localhost:8080/server/listeners/8443/remove
# Listener on port 8443 removed
```

</details>

<br/>
<details>
<summary>Listener API responses</summary>

Responses are plain text, one line.

|API|Status|Body|
|---|---|---|
| add, update | 200 | `Listener {port} added.` (not opened) / `Listener {port} added and opened.` / `Listener {port} already present, restarted.` / `Listener {port} already present, failed to restart.` / `Listener {port} added but failed to open.` (the last two are still status 200) |
| add, update | 400 | `[Invalid port number: {port}]` (port missing, 0 or above 65535) / `Failed to parse json with error: {error}` (invalid JSON or an empty body) |
| open, reopen | 200 | `Listener opened on port {port}` / `TLS Listener opened on port {port}` / `Listener reopened on port {port}` / `TLS Listener reopened on port {port}` |
| open, reopen | 500 | `Failed to listen on port {port}` (the port could not be bound) |
| close | 200 / 400 | `Listener on port {port} closed` / `Port {port} not open` |
| remove | 200 | `Listener on port {port} removed` |
| any API with `{port}` | 400 | `Port {port}: No listener on the port, or listener not closeable` (no listener was added on the port) |
| cert/auto | 200 / 400 / 500 | `Cert auto-generated for listener {port}` / `Missing domain for cert auto-generation for listener {port}` / `Failed to auto-generate cert for listener {port}` (or `Failed to reopen listener {port} for auto-generate cert`, with status 200) |
| cert/autosni | 200 | `Listener [{port}] configured to auto-generate cert for any SNI` |
| cert/add, key/add | 200 / 400 | `Cert added for listener {port}` / `Key added for listener {port}` / `No payload` (empty body) |
| cert/remove | 200 / 500 | `Cert and Key removed for listener {port}, and reopened` / `Listener [{port}] cert removal failed with error {error}` |
| ca/add | 200 / 400 / 500 | `CA Cert added for listener {port}, and reopened` / `No payload` / `CA Cert added for listener {port} but failed to reopen` |
| ca/clear | 200 / 500 | `CA Certs cleared for listener {port}, and reopened` / `CA Certs cleared for listener {port} but failed to reopen` |
| GET /server/listeners | 200 | JSON, a map of port to Listener (see [Listeners Example](../../docs/listeners-example.md)) |
| GET /server/listeners/{port} | 200 | JSON Listener; empty body when the port has no listener |
| GET /server/listeners/ports | 200 | JSON map of port to L8 protocol |

</details>

<br/>

#### Behaviour notes
- `add` and `update` are the same operation. The listener in the payload is built from scratch (fields that you leave out take their defaults, they are not merged with the old listener) and replaces the one on that port; if the port had a listener, it is restarted, and its `generation` goes up.
- A restart or open retries 5 times, 5 seconds apart, when the port is still in use, so an API call that cannot get the port blocks for up to 25 seconds before it answers.
- `open: true` in an `add` payload opens the listener immediately. A listener that is added with `open` false (or left out) only gets a `listenerID` and `generation` once `open` (or `reopen`) is called.
- Cert and key uploaded with `cert/add` and `key/add` are kept, but not served until the listener is reopened. `cert/auto`, `cert/autosni`, `cert/remove`, `ca/add` and `ca/clear` reopen the listener themselves.
- UDP listeners are closed, opened, reopened and removed like the others: `close` frees the UDP port, `open` binds it again, and `remove` closes it and drops the listener.
- A TLS listener also answers plain-text clients on the same port (checked with `curl http://` against an `https` listener).

See [Listeners Example](../../docs/listeners-example.md)



# <a name="listener-label"></a>

## Listener Label

By default, each listener adds a header `Via-Goto: [{ip}:{port}][{pod}@{namespace}@{cluster}](HTTP)` to each response it sends (see the `Via-Goto` header above for the format and the marker that follows the label), where `{port}` is the port on which the listener is running (default being 8080). A custom label can be added to a listener using the label APIs described below, and it then replaces the whole label: `Via-Goto: Server-8080(HTTP)`. In addition to `Via-Goto`, each listener also adds another header `Goto-Host` that carries the pod/host name, pod namespace (or `local` if not running as a K8s pod), pod/host IP address, node and cluster to identify where the response came from.

#### Listener Label APIs
###### <small>* These APIs can be invoked with prefix `/port={port}/...` to configure/read data of one port via another.</small>

|METHOD|URI|Description|
|---|---|---|
| POST, PUT | /server/label/set/`{label}`  | Set label for this port |
| POST      | /server/label/clear        | Remove label for this port (a `PUT` is answered with `404`) |
| GET       | /server/label              | Get current label of this port |

<details>
<summary>Listener Label API Examples</summary>

```
curl -X PUT localhost:8080/server/label/set/Server-8080

curl -X POST localhost:8080/server/label/clear

curl localhost:8080/server/label
```

Responses (status 200):

```
$ curl -X POST localhost:8080/server/label/set/Server-8080
Will use label Server-8080 for all responses on port 8080
$ curl localhost:8080/server/label
Server Label: Server-8080
$ curl -X POST localhost:8080/server/label/clear
Port [8080] Label Cleared
```

> Known issue: on the bootstrap port of a fresh instance, `label/clear` answers as above but `GET /server/label` still shows the label that was set; the other listeners go back to their default label.

</details>


# <a name="echo-api"></a>
# Echo API
This URI echoes back the headers and payload sent by the client. The responses carry the usual `Goto-*` headers, including `Via-Goto` (also declared and sent as a trailer), so a `goto` client that calls an echo URI on another `goto` adds the `Via-Goto` of the echoing instance to its own. A forced response status (`/response/status/set`) does not apply to the echo URIs: they keep answering `200` (checked with a forced `503` on the port).

#### API
|METHOD|URI|Description|
|---|---|---|
| ALL       |	/echo         | Responds by echoing request headers and some additional request details (JSON) |
| ALL       |	/echo/body    | Echoes request body |
| ALL       |	/echo/headers | Responds by echoing request headers in response payload (JSON, with the `RequestHeaders` and a `Goto-Info` block) |
| ALL       |	/echo/stream  | Streams the request body back line by line, flushing after each line, with the request headers echoed back as `Request-*` response headers. Meant for HTTP/2 (or HTTP/1.1 chunked) requests. |
| GET (websocket upgrade) |	/echo/ws      | Upgrades to a websocket, sends the request headers as the first message, and then streams every message the client sends back to it. |

<br/>
<details>
<summary>Echo API Example</summary>

```
curl -I  localhost:8080/echo

curl -X POST 'localhost:8080/echo?x=1' -d hello
{
  "Goto-Client-Cert": "",
  "Goto-Host": "pod.ns[10.0.0.5](LocalNode[0.0.0.0]@LocalCluster)",
  "Goto-Listener": "Server-8080",
  "Goto-Port": 8080,
  "Goto-Remote-Address": "[::1]:55521",
  "Goto-Server-Cert": "",
  "Goto-TLS": false,
  "Goto-mTLS": false,
  "Request-Host": "localhost:8080",
  "Request-Method": "POST",
  "Request-PayloadSize": 0,
  "Request-Protocol": "HTTP/1.1",
  "Request-Query": "x=1",
  "Request-URI": "/echo?x=1",
  "Response-PayloadSize": 0,
  "Via-Goto": "Server-8080",
  "headers": {
    "Request-Accept": ["*/*"],
    "Request-Content-Length": ["5"],
    "Request-Content-Type": ["application/x-www-form-urlencoded"],
    "Request-User-Agent": ["curl/8.7.1"]
  }
}

curl -X POST localhost:8080/echo/body -d 'hello body'
hello body

curl -X PUT localhost:8080/echo/stream --data-binary $'line1\nline2\n'
line1
line2
```

> `Request-PayloadSize` is 0 in the response of the echo URIs even when the request has a body: the request body size is recorded by the request body middleware, which the echo URIs (like the other `goto` APIs) don't go through. The [catch-all](#catch-all) response, which is the same echo response, reports it.
</details>

###### <small> [Back to TOC](#toc) </small>

# <a name="udp-apis"></a>
## UDP APIs

#### UDP server
A UDP listener (`"protocol":"udp"`) is served by the UDP server, which echoes back every packet it receives, with the [`Goto-*` identity headers](#udp-response-headers) before the payload, which is sent as it was received. A UDP listener is opened by:
- the startup argument `--ports`, with protocol `udp` (`--ports 8080,5353/udp`) or `udps` (`--ports 8080,5354/udps`);
- the listener API: `POST /server/listeners/add` with `{"port":5353,"protocol":"udp","open":true}`. The listener is closed with `POST /server/listeners/5353/close`, opened again with `/open`, and dropped with `/remove`, as any other listener;
- a startup config file, with the listener under the `listeners` key (see [sample-listeners-config.yaml](listeners/sample-listeners-config.yaml)).

The traffic of a UDP port is handled by the UDP proxy if the port has an upstream that is running (see below), and by the UDP server otherwise: stopping the last upstream of a port makes it echo again. What the proxy answers is what its upstream answers, as it is: only the echo of the UDP server has the headers.

<a name="udp-response-headers"></a>
##### Identity headers of the echo
UDP has no headers, so the echo has them in a head that is made as the head of an HTTP response is: a `Name: value` line for each header, each line ending in `\r\n`, and a blank line (`\r\n`) after the last one. The payload follows the blank line, byte for byte as the client sent it. A client that wants the payload reads up to the first `\r\n\r\n` of the response, which it finds at the start of it (a head always begins with `Via-Goto: `); the values of the headers are on a line each, so they have no `\r\n` in them.

The headers are the identity ones that an HTTP response of `goto` has, in this order:

| Header | Value |
|---|---|
| `Via-Goto` | label of the listener, and the protocol in brackets: `my-udp(UDP)`, `my-udp(DTLS)` or `my-udp(QUIC)` |
| `Goto-Remote-Address` | address that the packet came from |
| `Goto-Port` | port that the packet came in on |
| `Goto-mTLS` | `true` if the listener asks for client certs, `false` otherwise |
| `Goto-TLS` | `true` for DTLS and QUIC, `false` for plain UDP |
| `Goto-SNI`, `Goto-Client-Cert`, `Goto-Server-Cert` | only for DTLS and QUIC: the server name that the client asked for, the summary of what the handshake found out about the client (its cert if it sent one, the SNI and the negotiated ALPN), and the summary of the cert of the listener. They are the same as the headers of an HTTPS response |
| `Goto-Host` | label of the `goto` host |
| `Goto-Protocol` | `UDP`, `DTLS` or `QUIC` |
| `Goto-Response-Status` | always `200`: UDP has no status, and an echo that is sent is a success |
| `Goto-In-At`, `Goto-Out-At`, `Goto-Took` | when the packet was received and when the echo was sent (UTC), and the time between them |

The headers of the constants of `Goto-*` that an HTTP response of `goto` doesn't have (`Goto-Listener`, `Goto-Request-Id`, `Goto-Response-Delay`, `Goto-Upstream-Status`, `From-Goto*`, `Goto-Client-*`) are not in the echo either: they are about a request, a delay, an upstream or a client call, none of which a UDP echo has.

A secure UDP listener is configured with the protocol `udps`, or with the protocol `udp` and `tls: true`, which gives the same listener (its `protocol` and `l8Proto` are reported as `udps`). In a startup config file:

```yaml
listeners:
  3333:
    protocol: udp        # plain: echoes the packets as they are
    open: true
  4444:
    protocol: udp
    tls: true            # secure, the same as protocol: udps
    open: true
  5354:
    protocol: udps
    open: true
```

A listener of protocol `udps` encrypts its traffic with DTLS (1.2) and QUIC, both served on the one port: `goto` looks at the first byte of each packet to tell them apart (a DTLS record starts with a byte from 20 to 63, a QUIC packet with a byte from 64 on, as in RFC 9443). A packet that is neither is dropped, so the port never echoes what is not encrypted.
- The listener has a cert like any TLS listener (auto-generated for its `commonName` unless one is added with the listener cert APIs), and `mTLS`, `verifyClientCert` and `alpn` apply to it.
- **DTLS**: every datagram that a client sends is handled as on a plain UDP port: it is echoed back with the headers before it, or proxied if the port has a UDP proxy upstream running.
- **QUIC**: a stream is echoed back on the same stream until the client is done sending on it: the headers are sent once, at the start of the stream, and the data that the client sent follows them as it was sent. A datagram (RFC 9221) is handled as on a plain UDP port. QUIC needs ALPN, so the listener negotiates the protocols of its `alpn` config, or `echo` and `goto` when it has none. The streams of QUIC are not handed to the UDP proxy, only its datagrams are.
- The headers add some 400 bytes to a plain echo, and some 600 to an encrypted one (it has the summaries of the certs too). A packet that has no room for them (a datagram that is as big as the connection takes, which for a QUIC datagram is about 1.2KB) is echoed without them, and the echo of one that is too big even without them is dropped.
- A DTLS session or a QUIC connection that is quiet for 30s is ended, and closing the listener ends the ones it has.

#### UDP proxy
A UDP listener can proxy datagrams to an upstream, optionally with a delay. The APIs below are served by any HTTP listener. See the [UDP proxy](../proxy/udp/README.md) for details of what the proxy does with the traffic.

|METHOD|URI|Description|
|---|---|---|
| POST | /server/udp/`{port}`/proxy/`{upstream}` | Start proxying UDP datagrams received on `{port}` to `{upstream}` (`host:port`). A UDP listener is opened on the port if there is none. |
| POST | /server/udp/`{port}`/proxy/`{upstream}`<br/>/delay/`{delay}` | Same, and also delays the datagrams by `{delay}`: a duration (`50ms`) or a range `{min}-{max}` (`100ms-200ms`). A delay that cannot be parsed is taken as no delay. |
| POST | /server/udp/`{port}`/delay/`{upstream}`/`{delay}` | Change the delay of the proxy of an upstream. |
| POST | /server/udp/`{port}`/stop/`{upstream}` | Stop proxying `{port}` to `{upstream}`. |

|Status|Body|
|---|---|
| 200 | `Proxying UDP on port [20065] to upstream [localhost:20099] with delay [0s-0s]` |
| 200 | `Delay configured for UDP port [20065]` |
| 200 | `Stopped Proxying UDP on port [20065] to upstream [localhost:20099]` (also for an upstream that was not being proxied) |
| 400 | `Port 20067 is not a UDP listener` / `No listener for port 20099` (delay and stop, when the port has a listener of another kind, or none) |
| 400 | `Invalid delay value [xyz]` (delay) |
| 400 | `Invalid port [0] or upstream address []` / `Failed to open UDP listener on port [N] with error: ...` (proxy) |

<details>
<summary>UDP API Examples</summary>

```
curl -X POST localhost:8080/server/udp/5353/proxy/10.0.0.8:53
curl -X POST localhost:8080/server/udp/5353/proxy/10.0.0.8:53/delay/100ms-200ms
curl -X POST localhost:8080/server/udp/5353/delay/10.0.0.8:53/50ms
curl -X POST localhost:8080/server/udp/5353/stop/10.0.0.8:53
```
</details>

> A UDP listener is closed, opened and removed with the listener APIs (`/server/listeners/{port}/close`, `/open`, `/remove`), which also stop the proxy from getting its traffic.

###### <small> [Back to TOC](#toc) </small>

# <a name="goto-info-apis"></a>
## Server Information APIs (`/goto`)

|METHOD|URI|Description|
|---|---|---|
| GET | /goto/version | Version and commit of the running `goto`. |
| GET | /goto/routes<br/>/goto/apis | The routes that this `goto` serves, as a tree: root path, then sub-root, then sub-path, each with its methods. `routes` and `apis` give the same output. |
| GET | /goto/{routes\|apis}/level=`{level}` | The same tree cut to `level` 1 (root paths), 2 (sub-roots) or 3 (sub-paths). |
| GET | /goto/{routes\|apis}?q=`{q}` | Only the routes whose root, sub-root or path contains `{q}`. |
| GET | /goto/{routes\|apis}?url=`{url}`[&q=`{q}`] | The routes as ready-to-run `curl` commands against `{url}`. |
| GET | /goto/{routes\|apis}/refresh | Rebuild the list of routes from the router, then report it. The list is built on the first call and cached after that. |

The output is JSON by default; send `Accept: application/yaml` for YAML, or `Accept: text/plain` for a sorted plain list (`/probes [GET]`).

<details>
<summary>Server Information API Examples</summary>

```
$ curl localhost:8080/goto/version
{
  "commit": "",
  "version": "0.9.20"
}

$ curl -H "Accept: text/plain" 'localhost:8080/goto/routes?q=probes'
/probes [GET]
/probes/counts/clear [POST]
/probes/{type}/set/status={status} [PUT POST]
/probes/{type}/set?uri={uri} [PUT POST]
/registry/peers/probes [GET]
/registry/peers/probes/{type}/set/status={status} [POST PUT]
/registry/peers/probes/{type}/set?uri={uri} [POST PUT]

$ curl localhost:8080/goto/routes/level=1
{
  "/a2a": {},
  "/agent": {},
  "/ai": {},
  ...
  "/ui": {}
}

$ curl 'localhost:8080/goto/apis?q=probes&url=localhost:8080'
{
  "/probes": {
    "": {
      "": [ { "/probes": "[curl -v -XGET localhost:8080/probes]" } ]
    },
    ...
```
</details>

> Routes that are registered without a method (the echo APIs, the label GET) do not appear in this list.

###### <small> [Back to TOC](#toc) </small>

# <a name="hooks-api"></a>
## Hooks (`/hooks`)

Hooks are how a feature of `goto` (the request and header tracking, and the JSON-RPC (MCP and A2A) call tracker) gets to see the requests and the gRPC streams of a port without owning a route. They are registered from Go code, not through REST, so there is no API to add one. The only REST API is:

|METHOD|URI|Description|
|---|---|---|
| GET | /hooks | Lists the ports that have hooks, as YAML. |

```
$ curl localhost:8080/hooks
"8080": {}
"3000": {}
```

> Known limitation: the details of the hooks (URIs, ids, matches) are not exported, so each port shows as an empty object; the API tells which ports have a hook table, nothing more.

###### <small> [Back to TOC](#toc) </small>

# <a name="ui-api"></a>
## UI (`/ui`)

|METHOD|URI|Description|
|---|---|---|
| GET | /ui | A web terminal page (xterm.js) that connects to `/ui/ws` and prints what the server broadcasts there: the requests and responses that the listener handles, live. What you type in it is sent over the socket. |
| GET | /ui/api | The `goto API Console` page, for trying out the `goto` APIs from the browser. |
| GET | /ui/ws | Websocket endpoint for the page. Needs a websocket upgrade request (a plain GET answers `400 Bad Request`). While at least one websocket is connected, every request that the listener handles, with its headers, status, response headers and response body, is broadcast to the connected sockets. |

The pages are embedded in the binary; the terminal page loads its `xterm` scripts from public CDNs, so the browser needs internet access.

###### <small> [Back to TOC](#toc) </small>

# <a name="catch-all"></a>
## Catch-all

A request to any URI that no API or feature handles (any method) gets the echo response (see the Echo API below) with two more fields, `At` (local time of the response) and `Goto-Port` (the port that served the request). The response is JSON, or YAML when the request has `Accept: application/yaml`. These requests are counted under the request type `catchAll` in the [metrics](../metrics/README.md).

###### <small> [Back to TOC](#toc) </small>

# Server Package REST APIs

This package provides core server functionality and various REST APIs for server management, request/response handling, and configuration. This is the index of the APIs of the server package; the details of each are in the sections above, or in the linked docs.

## Server Information APIs
<a name="get-version"></a><a name="get-routesapis"></a>
- **GET** `/goto/version`
- **GET** `/goto/routes`, `/goto/apis` (also `/goto/{routes|apis}/level={level}`, `/goto/{routes|apis}/refresh`, `?q={q}`, `?q={q}&url={url}`)
- **GET** `/hooks`
- **GET** `/ui`, `/ui/api`, `/ui/ws`

## Listener Management APIs
<a name="addupdate-listener"></a><a name="certificate-management"></a><a name="ca-certificate-management"></a><a name="listener-control"></a><a name="get-listeners"></a>
Both `/server/listeners` and `/server/listener` are accepted.

- **POST/PUT** `/server/listeners/add`
- **POST/PUT** `/server/listeners/update`
- **PUT/POST** `/server/listeners/{port}/cert/auto/{domain}?spiffeID={spiffeID}`
- **PUT/POST** `/server/listeners/{port}/cert/autosni`
- **PUT/POST** `/server/listeners/{port}/cert/add`
- **PUT/POST** `/server/listeners/{port}/key/add`
- **PUT/POST** `/server/listeners/{port}/cert/remove`
- **GET** `/server/listeners/{port}/cert`
- **GET** `/server/listeners/{port}/key`
- **PUT/POST** `/server/listeners/{port}/ca/add`
- **PUT/POST** `/server/listeners/{port}/ca/clear`
- **GET** `/server/listeners/client/certs`, `/server/listeners/{port}/client/certs`
- **POST** `/server/listeners/client/certs/clear`, `/server/listeners/{port}/client/certs/clear`
- **PUT/POST** `/server/listeners/{port}/remove`
- **PUT/POST** `/server/listeners/{port}/open`
- **PUT/POST** `/server/listeners/{port}/reopen`
- **PUT/POST** `/server/listeners/{port}/close`
- **GET** `/server/listeners`, `/server/listeners/{port}`, `/server/listeners/ports`
- **PUT/POST** `/server/label/set/{label}`, **POST** `/server/label/clear`, **GET** `/server/label`

## TCP and UDP Server APIs
- `/server/tcp/...`: see the [TCP Server](tcp/README.md)
- **POST** `/server/udp/{port}/proxy/{upstream}`, `/server/udp/{port}/proxy/{upstream}/delay/{delay}`, `/server/udp/{port}/delay/{upstream}/{delay}`, `/server/udp/{port}/stop/{upstream}`

## Response Payload and Stream APIs
<a name="response-payload-apis"></a><a name="set-response-payload"></a><a name="payload-transform"></a><a name="clear-payload"></a><a name="get-payload"></a><a name="dynamic-payload-endpoints"></a>
These are served under `/response/payload/...` (for example `POST /response/payload/set/default/{size}`, `GET /response/payload`) and `/stream` (query form only, for example `GET /stream?duration={duration}&delay={delay}&chunksize={chunksize}` or `GET /stream?count={count}&delay={delay}`; there are no `/stream/count=...` path forms). See [Response Payload](response/payload/README.md) and [Stream](stream/README.md) for the full lists.

## Probe Management APIs
<a name="set-probes"></a><a name="clear-probe-counts"></a><a name="get-probes"></a>
- **PUT/POST** `/probes/{type}/set?uri={uri}`
- **PUT/POST** `/probes/{type}/set/status={status}`
- **POST** `/probes/counts/clear`
- **GET** `/probes`

See [Probes](probes/README.md).

## Log, Metrics and Stats APIs
- `/log/...`: see the [log package](../log/README.md)
- **GET** `/metrics`, `/metrics/go`, **POST** `/metrics/clear`, **GET** `/stats`, **POST** `/stats/clear`: see [Metrics](../metrics/README.md)

## Notes
- `{port}` - Listener port number
- `{type}` - Probe type: "readiness" or "liveness"
- `{count}` - Number of streaming chunks
- `{delay}` - A duration such as `100ms` or `2s` (for the payload and stream APIs; see their docs)
- `{size}` - Payload size in bytes
- Most endpoints support port-specific operations via the `/port={port}/...` URI prefix
- Payload data should be sent in the request body for set operations
