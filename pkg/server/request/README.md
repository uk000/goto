# HTTP Request Tracking Features

###### <small>* All `/request/...` APIs below are also served under the `/server/request/...` prefix (e.g. `/server/request/track/headers` is the same as `/request/track/headers`). Admin and goto-internal URIs (the `/request`, `/response`, `/server`, `/registry`, `/probes`, `/metrics`, `/health`, ... APIs, probes and the like) are never tracked, filtered, delayed or forced to a status by these features.</small>

## Request Headers Tracking

This feature allows tracking request counts by headers (and by URIs, see below). Header names are case-insensitive and are stored lower-cased. A header is counted once for every traffic request (any non-admin URI) that carries it, with a per-value breakdown. Requests to `/echo` and other goto-internal endpoints are not counted.

#### APIs
###### <small>* These APIs can be invoked with prefix `/port={port}/...` to configure/read data of one port via another.</small>

|METHOD|URI|Description|
|---|---|---|
|POST     | /request/track<br/>/headers/clear								| Remove all tracked headers and their counts |
|POST     | /request/track<br/>/headers/`{headers}`							| Add one or more (comma-separated) headers to track. Same as `/add/{headers}` |
|POST     | /request/track<br/>/headers/add/`{headers}`						| Add headers to track |
|POST     |	/request/track<br/>/headers/remove/`{headers}`					| Remove given headers from tracking |
|POST     | /request/track<br/>/headers/counts/clear/`{headers}`			| Clear counts for given tracked headers |
|POST     | /request/track<br/>/headers/counts/clear						| Clear counts for all tracked headers |
|GET      | /request/track<br/>/headers/counts								| Get all tracking data (headers and URIs, see the result example) |
|GET      | /request/track<br/>/counts											| Same as above |
|GET      | /request/track														| Same as above |
|GET      | /request/track/headers											| Get list of tracked headers (JSON array of names) |
|POST     | /request/track<br/>?uri=`{uri}`									| Track request counts of a URI |
|POST     | /request/track<br/>/headers/`{headers}`?uri=`{uri}`				| Track request counts of a URI, and the given headers for that URI |
|POST     | /request/track<br/>/`{header}`=`{value}`?uri=`{uri}`			| Track request counts of a URI, and the given header for that URI. The `{value}` must be non-empty but is otherwise ignored: header values are always counted per value |

Notes:
* Only `POST` is registered for the tracking APIs (the earlier doc listed `PUT` too, and a `/track/{header}/counts` API for a single header; neither exists).
* `GET /request/track/headers/counts`, `/request/track/counts` and `/request/track` all return the same document: the tracking data for all ports and keys. There is no per-header counts API.
* `track/headers/{headers}` with no valid header returns `400 Invalid Headers`; `add`/`remove` with no valid header return `400`. `?uri=` calls with a missing URI/header/value return `400 Invalid URI/...`.
* A tracked URI is matched as a prefix, and counted under the URI that was requested. Tracking `/trk` and `/trk2` therefore counts a request for `/trk2` twice (once per matching tracked prefix). Use distinct, non-overlapping URIs.
* The short form `POST /request/track/headers/{headers}` is the catch-all of the headers router, so a typo such as `POST /request/track/headers/counts` does not report an error: it starts tracking a header called `counts`.


<details>
<summary>Request Headers Tracking API Examples</summary>

```
curl -X POST localhost:8080/request/track/headers/clear

curl -X POST localhost:8080/request/track/headers/x,y
curl -X POST localhost:8080/request/track/headers/add/x,y

curl -X POST localhost:8080/request/track/headers/remove/x

curl -X POST localhost:8080/request/track/headers/counts/clear/x

curl -X POST localhost:8080/request/track/headers/counts/clear

curl localhost:8080/request/track/headers

# track calls to a URI
curl -X POST 'localhost:8080/request/track?uri=/foo'

# track calls to a URI along with the values of headers x and y sent to it
curl -X POST 'localhost:8080/request/track/headers/x,y?uri=/foo'
curl -X POST 'localhost:8080/request/track/x=1?uri=/foo'

# read the tracking results
curl localhost:8080/request/track
curl localhost:8080/request/track/headers/counts

# work on another port's tracking data
curl -X POST localhost:8080/port=9090/request/track/headers/x
```

</details>

<details>
<summary>Request Header Tracking Results Example</summary>
<p>

The result is keyed by port. The empty-string key (the second level) is the tracking "key" used by hooks that track under a name of their own; plain HTTP tracking always uses the `""` key. `byHeader` holds the counts of the headers tracked via `/request/track/headers/...` for all URIs; `byURI` and `byURIAndHeader` hold the counts of URIs tracked via `?uri=`.

```
$ curl localhost:8080/request/track/headers/counts

{
  "byPort": {
    "": {
      "8080": {
        "byHeader": {
          "x": {
            "requestCounts": 20,
            "requestCountsByHeaderValue": {
              "x1": 20
            }
          },
          "y": {
            "requestCounts": 20,
            "requestCountsByHeaderValue": {
              "y1": 20
            }
          }
        },
        "byURI": {
          "/foo": 20
        },
        "byURIAndHeader": {
          "/foo": {
            "x": {
              "requestCounts": 20,
              "requestCountsByHeaderValue": {
                "x1": 20
              }
            }
          }
        }
      }
    }
  }
}
```

</p>
</details>

# <a name="request-timeout-tracking"></a>
## Request Timeout Tracking
This feature allows tracking request timeouts (client connection closed before the request completed) by headers, or for all requests.

#### APIs
###### <small>* These APIs can be invoked with prefix `/port={port}/...` to configure/read data of one port via another.</small>

|METHOD|URI|Description|
|---|---|---|
|PUT, POST| /request/timeout<br/>/track/headers/`{headers}`  | Add one or more (comma-separated) headers. Requests carrying these headers will be tracked for timeouts and reported. Replies `200`; `400` if no header is given |
|PUT, POST| /request/timeout<br/>/track/all                | Enable request timeout tracking for all requests |
|POST     |	/request/timeout<br/>/track/clear              | Clear timeout tracking configs (headers and the "all" flag) |
|GET      |	/request/timeout<br/>/status                   | Get a report of tracked request timeouts so far |
|GET      |	/request/timeout                               | Same as `/status` |

(`track/headers/all` is *not* a way of tracking all requests: it tracks a header called `all`. Use `track/all`.)

Known issue: once timeout tracking is enabled (for all requests or for a matching header), goto currently fails the tracked requests (the connection is reset, HTTP status `000`/curl error 52) because the tracking middleware requires the response writer to implement `http.CloseNotifier`. The tracking APIs themselves work.


<details>
<summary>Request Timeout Tracking API Examples</summary>

```
curl -X POST localhost:8080/request/timeout/track/headers/x,y

curl -X POST localhost:8080/request/timeout/track/all

curl -X POST localhost:8080/request/timeout/track/clear

curl localhost:8080/request/timeout/status
```

</details>

<details>
<summary>Request Timeout Status Result Example</summary>
<p>

`all` is `null` unless tracking of all requests is enabled. For each tracked header, the counts are kept per header value seen.

```
{
  "all": {
    "connectionClosed": 1,
    "requestCompleted": 0
  },
  "headers": {
    "x": {
      "x1": {
        "connectionClosed": 1,
        "requestCompleted": 5
      },
      "x2": {
        "connectionClosed": 1,
        "requestCompleted": 4
      }
    },
    "y": {
      "y1": {
        "connectionClosed": 0,
        "requestCompleted": 2
      },
      "y2": {
        "connectionClosed": 1,
        "requestCompleted": 4
      }
    }
  }
}
```

After `track/clear`: `{"all":null,"headers":{}}`. Right after `track/headers/x,y`: `{"all":{"connectionClosed":0,"requestCompleted":0},"headers":{"x":{},"y":{}}}` (if `track/all` was also called).

</p>
</details>


## Request URI Tracking
This feature allows responding with custom status code and delays for specific URIs, and tracking request counts for calls made to specific URIs (ignoring query parameters). URIs can be specified with `*` suffix to match all request URIs carrying the given URI as a prefix. URIs are stored lower-cased, and a request matches the exact URI first, otherwise the glob (`*`) URI with the longest matching prefix.
Note: To configure a `goto` server to respond with custom/random response payloads for specific URIs, see [`Response Payload`](../response/payload/README.md#response-payload) feature.

#### URI APIs
###### <small>* These APIs can be invoked with prefix `/port={port}/...` to configure/read data of one port via another.</small>

|METHOD|URI|Description|
|---|---|---|
|POST, PUT|	/request/uri<br/>/set/status=`{status:count}`?uri=`{uri}` | Set forced response status to respond with for a URI, either for all subsequent calls until cleared, or for a specific number of subsequent calls. `status` can be either a single status code or a comma-separated list of codes, in which case a randomly selected code will be used each time. Codes must be in the range 100-999 (`400 Invalid status` otherwise); status `0` clears the config for the URI. The `uri` query parameter is required (`400 Cannot add. Invalid URI`) |
|POST, PUT|	/request/uri<br/>/set/delay=`{delay:count}`?uri=`{uri}` | Set forced delay for a URI, either for all subsequent calls until cleared, or for a specific number of subsequent calls. `delay` must be a single Go duration (e.g. `300ms`, `2s`); **ranges are not supported here** (a `low-high` range or any unparseable duration silently clears the URI's delay and still replies `200`). A zero/invalid delay clears the config for the URI. |
|GET      |	/request/uri<br/>/counts                     | Get request counts for all URIs (JSON object `{uri: count}`) |
|POST, PUT|	/request/uri<br/>/counts/enable              | Enable tracking request counts for all URIs (global, not per port) |
|POST, PUT|	/request/uri<br/>/counts/disable             | Disable tracking request counts for all URIs |
|POST     |	/request/uri<br/>/counts/clear               | Clear request counts for all URIs |
|GET      |	/request/uri               | Get current configurations (delays, statuses, counts) for all configured URIs of the port |

Behaviour notes:
* `status` and `delay` accept an optional `:count` suffix (`418:2`, `300ms:2`): the config applies to the next `count` calls and is then removed. Without it (or with a count <= 0) it applies until cleared.
* Responses carry the headers `Goto-URI-Status` (forced status), `Goto-URI-Status-Remaining` (calls left, when a count was given) and `Goto-Response-Delay` (applied delay).
* Matching uses the request path without the query string, lower-cased: the config of the exact URI wins, otherwise the config of the longest `*` (glob) URI that is a prefix of the path. A URI status takes precedence over the global response status ([`/response/status`](../response/status/README.md)).
* Replies: `200` with a plain-text confirmation, e.g. `Port [8080] URI [/foo] status set to [418] for next [2] calls`.


<details>
<summary>URI API Examples</summary>

```
curl -X POST 'localhost:8080/request/uri/set/status=418,401,404:2?uri=/foo'

curl -X POST 'localhost:8080/request/uri/set/status=503?uri=/api*'

curl -X POST 'localhost:8080/request/uri/set/status=0?uri=/foo'    # clear

curl -X POST 'localhost:8080/request/uri/set/delay=2s:2?uri=/foo'

curl -X POST 'localhost:8080/request/uri/set/delay=300ms?uri=/slow*'

curl localhost:8080/request/uri

curl localhost:8080/request/uri/counts

curl -X POST localhost:8080/request/uri/counts/enable

curl -X POST localhost:8080/request/uri/counts/disable

curl -X POST localhost:8080/request/uri/counts/clear
```

</details>

<details>
<summary>URI Counts Result Example</summary>
<p>

```
{
  "/debug": 18,
  "/echo": 5,
  "/foo": 4,
  "/foo/3/bar/4": 10,
  "/foo/4/bar/5": 10
}
```

</p>
</details>

<details>
<summary>URI Configs Result Example (<code>GET /request/uri</code>)</summary>
<p>

Delay is reported in nanoseconds; `Times` is `0` for "until cleared".

```
{
  "uriCountsByPort": {"/foo": 4},
  "uriDelayByPort": {
    "/slow": {"URI": "/slow", "Glob": true, "Delay": 300000000, "Times": 0}
  },
  "uriStatusByPort": {
    "/foo": {"URI": "/foo", "Glob": false, "Statuses": [418, 401, 404], "Times": 2}
  }
}
```

</p>
</details>


## Requests Filtering

This feature allows bypassing or ignoring some requests based on URIs and Headers match. A status code can be configured to be sent for ignored/bypassed requests. While both `bypass` and `ignore` filtering results in requests skipping additional processing, `bypass` requests are still logged whereas `ignored` requests don't generate any logs. Request counts are tracked for both bypassed and ignored requests.

* Ignore and Bypass configurations are not port specific and apply to all ports.
* APIs for Bypass and Ignore are alike and listed in a single table below. The two feature APIs only differ in the prefix `/request/bypass` vs `/request/ignore` (also served as `/server/request/bypass|ignore`).
* The default status for filtered requests is `200`, for both ignore and bypass. Filtered responses carry the header `Goto-Filtered-Request: true` and an empty body.
* For URI matches, prefix `!` can be used for negative matches. Negative URI matches are treated with conjunction (`AND`) whereas positive URI matches are treated with disjunction (`OR`). A URI gets filtered if: 
    * It matches any positive URI filter
    * It doesn't match all negative URI filters
* When `/` is configured as URI match, base URL both with and without `/` are matched
* URI matches are case-insensitive regexes anchored to the whole request URI **including the query string** (`^uri$`): `ignore/add?uri=/foo` filters `/foo` but not `/foo?x=1`; use `/foo.*` for that. An invalid regex currently resets the connection (the API call panics) instead of returning `400`.
* Header matches: the header name is case-insensitive; the optional value is matched case-insensitively against the whole header value, either as a regex (`bar.*`) or, if it ends in `*`, as a glob (`bar*`, stored as `^bar(.*)?$`). A header filter added without a value matches any value of the header.
* Changes are queued (`pendingUpdates: true` in the config) and applied on the next filtered-request check; `GET` shows both the active (`uris`, `notUris`, `headers`) and queued (`uriUpdates`, `notUriUpdates`, `headerUpdates`) sets.
* Order of evaluation per request: ignore URIs, bypass URIs, ignore headers, bypass headers.
* `remove` is by exact key: `remove/header/{header}` removes only the "any value" entry; an entry added as `X-Skip=a*` must be removed with `remove/header/X-Skip=a*`. The reply text for a header removal is `Will not ignore Header [name: value]` regardless of whether anything was removed.

#### Request Ignore/Bypass APIs

|METHOD|URI|Description|
|---|---|---|
|PUT, POST| /request<br/>/`[ignore\|bypass]`<br/>/add?uri=`{uri}`       | Filter (ignore or bypass) requests based on uri match, where uri can be a regex. `!` prefix in the URI causes it to become a negative match. Replies `200 Will ignore URI [..]`; `400` if `uri` is missing. |
|PUT, POST| /request<br/>/`[ignore\|bypass]`<br/>/add/header/`{header}`  | Filter (ignore or bypass) requests based on header name match |
|PUT, POST| /request<br/>/`[ignore\|bypass]`<br/>/add/header/`{header}`=`{value}`  | Filter (ignore or bypass) requests where the given header name as well as the value matches, where value can be a regex (`bar.*`) or a glob (`bar*`). An invalid regex currently resets the connection. |
|PUT, POST| /request<br/>/`[ignore\|bypass]`<br/>/remove?uri=`{uri}`    | Remove a URI filter config (positive or negative, case-insensitive) |
|PUT, POST| /request<br/>/`[ignore\|bypass]`<br/>/remove/header<br/>/`{header}`    | Remove a header filter config |
|PUT, POST| /request<br/>/`[ignore\|bypass]`<br/>/remove/header<br/>/`{header}`=`{value}`    | Remove a header+value filter config |
|PUT, POST| /request<br/>/`[ignore\|bypass]`<br/>/set/status=`{status}` | Set status code to be returned for filtered URI requests (100-999, else `400 Invalid status`) |
|GET      |	/request<br/>/`[ignore\|bypass]`/status              | Get current ignore or bypass status code (plain text `Status for ignore: 200`) |
|PUT, POST| /request<br/>/`[ignore\|bypass]`/clear               | Remove all filter configs and reset the count |
|GET      |	/request<br/>/`[ignore\|bypass]`/count               | Get ignored or bypassed request count: `{"ignoredRequests": N}` (the key is `ignoredRequests` for bypass too) |
|GET      |	/request<br/>/`[ignore\|bypass]`                     | Get current ignore or bypass configs |


<details>
<summary>Request Filter (Ignore/Bypass) API Examples</summary>

```
#all APIs can be used for both ignore and bypass

curl -X POST localhost:8080/request/ignore/clear
curl -X POST localhost:8080/request/bypass/clear

#ignore all requests where URI has /foo prefix
curl -X PUT 'localhost:8080/request/ignore/add?uri=/foo.*'

#ignore all requests where URI has /foo prefix and contains bar somewhere
curl -X PUT 'localhost:8080/request/ignore/add?uri=/foo.*bar.*'

#ignore all requests where URI does not have /foo prefix
curl -X POST 'localhost:8080/request/ignore/add?uri=!/foo.*'

#ignore all requests that carry a header `foo` with value that has `bar` prefix
curl -X PUT 'localhost:8080/request/ignore/add/header/foo=bar*'

curl -X PUT 'localhost:8080/request/bypass/add/header/foo=bar*'

curl -X PUT 'localhost:8080/request/ignore/remove?uri=/bar'
curl -X PUT 'localhost:8080/request/bypass/remove?uri=/bar'
curl -X PUT 'localhost:8080/request/ignore/remove/header/foo=bar*'

#set status code to use for ignore and bypass requests
curl -X PUT localhost:8080/request/ignore/set/status=418
curl -X PUT localhost:8080/request/bypass/set/status=418
curl localhost:8080/request/ignore/status

curl localhost:8080/request/ignore/count

curl localhost:8080/request/ignore
curl localhost:8080/request/bypass

```

</details>

<details>
<summary>Ignore Result Example</summary>
<p>

Values of `uris`, `notUris` and `headers` are the compiled regexes; the `...Updates` fields hold the queued configuration that becomes active on the next check.

```
$ curl localhost:8080/request/ignore
{
  "uris": {
    "/foo.*": "(?i)^/foo.*$"
  },
  "notUris": {
    "!/keep.*": "(?i)^/keep.*$"
  },
  "headers": {
    "foo": {
      "bar*": "(?i)^bar(.*)?$"
    }
  },
  "uriUpdates": {
    "/foo.*": "(?i)^/foo.*$"
  },
  "notUriUpdates": {
    "!/keep.*": "(?i)^/keep.*$"
  },
  "headerUpdates": {
    "foo": {
      "bar*": "(?i)^bar(.*)?$"
    }
  },
  "status": 200,
  "filteredCount": 1,
  "pendingUpdates": false
}
```

</p>
</details>

## Request Validation

Validates the requests that match a criteria, captures values from them into [memory](../../memory/README.md) (and keeps the payload and the reason of those that are not valid there too), and responds to them. Validations are configured per port, in order, and are applied to traffic requests only: admin and goto-internal URIs are never validated. They apply to the requests that are answered by [response payloads](../response/payload/README.md) too.

#### APIs
###### <small>* These APIs can be invoked with prefix `/port={port}/...` to configure/read data of one port via another.</small>

|METHOD|URI|Description|
|---|---|---|
|POST, PUT | /request/validation/add    | Add the validation, or the list of validations, in the body (JSON or YAML). None is added unless all are valid (`400` otherwise, with the reason) |
|POST, PUT | /request/validation/clear  | Remove all the validations of the port |
|GET       | /request/validation        | Get the validations of the port, in the order that they are applied |

A validation has these (all optional, but one of `validate`, `capture`, `validResponse` and `invalidResponse` is needed):

* `match`: the requests that it applies to (all requests if it has none): `uriPrefix` (`{name}` is a variable), `headers` and `queries` (name to the value that has to be present, `{}` or `{name}` for any value), and `bodyRegexes` (keywords that have to be in the body, in the given order).
* `validate`: `headers` (`name`, `isPresent`, `valueIn`, `invert`) and `payload` (`isPresent`, `hasPaths`, `hasPathValues`, `invert`) validations, which all have to pass. `valueIn` values and the values of `hasPathValues` (`[path, value]`) are compared as they are, or as regexes that have to match all of the value. Paths are JSON paths of a JSON or YAML body, e.g. `.user.id`.
* `capture`: values to capture from the request: `headers` and `queries` (name to a pattern with `{name}` fillers, e.g. `Bearer {token}`), `bodyPaths` (`name={.json.path}`) and `bodyRegexes` (name to a regex, whose first group is captured). A `{name}` variable of the `uriPrefix` and a `{name}` value of a header or query in `match` are captured too.
* `validResponse`, `invalidResponse`: `statusCode`, `payload` and `contentType` of the response to send (the status is `200` and `400` if not given; the content type is JSON if the payload is).

The default response of an invalid request (when the validation has no `invalidResponse`) is a report of the conditions that the request failed, which the validation records as it validates it. Every condition that fails is reported, and not only the first one:

* `error` and `validation`: what it is, and the position (from 1) of the validation among those of the port (as listed by `GET /request/validation`) that the request failed.
* `failures`: for each condition that failed, the `type` (`header` or `payload`) and `index` (position, from 1, in `validate.headers` or `validate.payload`) of the validation it is of, the header `name` or the JSON `path`, the `condition` (`isPresent`, `valueIn`, `hasPaths`, `hasPathValues`, `format` for a payload that is not JSON or YAML when a path needs it, or `invert` for a validation that was to fail and did not), what was `expected` and what was found (`actual`) where there is something to tell, and the `reason` in a sentence.

For a request, the validations that match it are applied in the order that they were added, until one responds: if the request is valid, the `validResponse` is sent if there is one (and otherwise the next validation is applied); if it is not valid, the `invalidResponse` is sent if there is one, and otherwise the status is `400` with a JSON report of what it failed (see below). A request that no validation responds to goes on to the rest of the middlewares. When a validation that has a `capture` matches, the values it captures (if any) are stored in a new memory context of the port, named by a number and the time (e.g. `3-20261215T101500.123Z`), whether or not the request is valid. Contexts are not removed until the memory is cleared (`POST /memory/contexts/clear`, or when goto restarts), so a validation that captures from all requests grows the memory with each of them.

A request that is not valid is also recorded in memory, so that you can see what it was and why it was not valid, whether or not the validation has a `capture` or an `invalidResponse` (it is stored in the context of the captures of the request, if it has them, and in a new context of its own if not). These items are added to the context:

|Key|Value|
|---|---|
|`invalid.payload`|The body of the request, as it was received. A body of more than 64 KB (65536 bytes) is cut there (not in the middle of a character), with the note `... [cut: {kept} of {size} bytes are kept]` at the end (`{kept}` is 65536, or a few bytes less if the cut would be in the middle of a character).|
|`invalid.reason`|The reasons in a text: the `reason` of each of the conditions that failed, separated by `; `.|
|`invalid.failures`|The conditions that failed, as in the `failures` of the default response (a JSON list of the `type`, `index`, `name`, `path`, `condition`, `expected`, `actual` and `reason` of each).|
|`invalid.request`|The method and URI of the request, with its query, e.g. `POST /foo/123?a=b`.|
|`invalid.validation`|The position (from 1) of the validation that the request failed.|

A request that is valid, and has nothing to capture, is not recorded: it creates no context. Note that the stored payloads are the bodies of the requests as they are, and can have sensitive data, and that they stay in memory (up to 64 KB for each request that is not valid) until the [memory is cleared](../../memory/README.md#memory-apis) (or goto is restarted): a port that gets many requests that are not valid grows its memory with each of them. A validation does not need a `capture` for this to apply; one with only `validate` and the default response records the requests that it rejects.

<details>
<summary>Request Validation API Examples</summary>

```
curl -X POST localhost:8080/request/validation/add --data '
{
  "match": {"uriPrefix": "/foo/{bar}", "headers": {"X-Foo": "{foo}"}},
  "validate": {
    "headers": [{"name": "Authorization", "isPresent": true}],
    "payload": [{"hasPaths": [".items"], "hasPathValues": [[".type", "foo|bar"]]}]
  },
  "capture": {"headers": {"Authorization": "Bearer {token}"}, "bodyPaths": ["type={.type}"]},
  "invalidResponse": {"statusCode": 422, "payload": "{\"error\":\"invalid payload\"}"}
}'


# Runtime traffic for the validation above.

# 1. Matches and is valid.
#    - Matches: the URI starts with /foo/ (the segment after it is the variable `bar`, here 123) and the X-Foo header
#      is present (its value is the variable `foo`, here abc).
#    - Valid: the Authorization header is present, the body has the field `.items`, and `.type` is foo (it has to be
#      `foo` or `bar`, as a regex that matches all of the value).
#    - Captured, into a new memory context: bar=123, foo=abc, token=s3cr3t (Authorization without `Bearer `), type=foo.
#    - Response: there is no `validResponse`, so the request goes on through the rest of the middlewares, and is
#      answered as it would be without the validation (here, goto's default response that describes the request).
curl -i -X POST localhost:8080/foo/123 -H 'X-Foo: abc' -H 'Authorization: Bearer s3cr3t' \
  -H 'Content-Type: application/json' --data '{"type":"foo","items":[1,2]}'

# HTTP/1.1 200 OK
# Content-Type: application/json
#
# {
#   "Goto-Port": "8080",
#   "Request-Method": "POST",
#   "Request-URI": "/foo/123",
#   "headers": {
#     "Request-Authorization": ["Bearer s3cr3t"],
#     "Request-X-Foo": ["abc"],
#     ...
#   },
#   ...
# }


# 2. Matches, but the payload is not valid.
#    - Matches for the same reasons as the first request.
#    - Not valid: `.type` is baz, which is neither foo nor bar.
#    - Captured: the values of a request that matches are captured whether it is valid or not: bar=123, foo=abc,
#      token=s3cr3t, type=baz.
#    - Recorded as not valid: its payload, and the reason, are stored with the captured values (see the memory below).
#    - Response: the `invalidResponse` of the validation.
curl -i -X POST localhost:8080/foo/123 -H 'X-Foo: abc' -H 'Authorization: Bearer s3cr3t' \
  -H 'Content-Type: application/json' --data '{"type":"baz","items":[1,2]}'

# HTTP/1.1 422 Unprocessable Entity
# Content-Type: application/json
#
# {"error":"invalid payload"}


# 3. Matches, but the Authorization header is missing.
#    - Matches: X-Foo is present (foo=xyz), and the URI gives bar=456.
#    - Not valid: the header validation fails (the payload is fine: `.items` exists, even if it is empty, and `.type` is bar).
#    - Captured: bar=456, foo=xyz, type=bar. There is no token, as there is no Authorization header to capture it from.
#    - Recorded as not valid, as for the second request, with the header that is missing as the reason.
#    - Response: the `invalidResponse`, as for any other failure.
curl -i -X POST localhost:8080/foo/456 -H 'X-Foo: xyz' \
  -H 'Content-Type: application/json' --data '{"type":"bar","items":[]}'

# HTTP/1.1 422 Unprocessable Entity
# Content-Type: application/json
#
# {"error":"invalid payload"}


# 4. Does not match: the X-Foo header, which `match` requires, is missing.
#    - The validation does not apply: nothing is validated or captured, and no memory context is created.
#    - Response: the request is served as it would be without the validation, though it has no Authorization header
#      and the body would not have passed (here, the same default response as in the first request).
curl -i -X POST localhost:8080/foo/789 -H 'Content-Type: application/json' --data '{"type":"nope"}'

# HTTP/1.1 200 OK
# ...


# 5. Does not match: the URI does not start with /foo/. Nothing is validated or captured, as in the previous request.
curl -i -X POST localhost:8080/other/1 -H 'X-Foo: abc' --data '{"type":"nope"}'

# HTTP/1.1 200 OK
# ...


# What was stored: one context for each of the 3 requests that matched (the requests 1, 2 and 3), named by their
# number and the time (UTC). Requests 4 and 5 did not match, so they have none. The request 1 was valid, so it has only
# its captures. The requests 2 and 3 were not valid, so they have the payload that they had and the reasons for it too.
curl localhost:8080/memory/contexts/memory

# {
#   "1-20261216T064640.529Z": {
#     "context": "1-20261216T064640.529Z",
#     "items": {"bar": "123", "foo": "abc", "token": "s3cr3t", "type": "foo"}
#   },
#   "2-20261216T064640.531Z": {
#     "context": "2-20261216T064640.531Z",
#     "items": {
#       "bar": "123",
#       "foo": "abc",
#       "invalid.failures": "[{\"type\":\"payload\",\"index\":1,\"condition\":\"hasPathValues\",\"path\":\".type\",\"expected\":\"foo|bar\",\"actual\":\"baz\",\"reason\":\"payload field [.type] has value [baz], not [foo|bar]\"}]",
#       "invalid.payload": "{\"type\":\"baz\",\"items\":[1,2]}",
#       "invalid.reason": "payload field [.type] has value [baz], not [foo|bar]",
#       "invalid.request": "POST /foo/123",
#       "invalid.validation": "1",
#       "token": "s3cr3t",
#       "type": "baz"
#     }
#   },
#   "3-20261216T064640.532Z": {
#     "context": "3-20261216T064640.532Z",
#     "items": {
#       "bar": "456",
#       "foo": "xyz",
#       "invalid.failures": "[{\"type\":\"header\",\"index\":1,\"name\":\"Authorization\",\"condition\":\"isPresent\",\"expected\":\"present\",\"actual\":\"absent\",\"reason\":\"header [Authorization] is not present\"}]",
#       "invalid.payload": "{\"type\":\"bar\",\"items\":[]}",
#       "invalid.reason": "header [Authorization] is not present",
#       "invalid.request": "POST /foo/456",
#       "invalid.validation": "1",
#       "type": "bar"
#     }
#   }
# }
# (the real output has the default context too, which is empty, and the items are in one line)

# One value of a context, as text: why the request of the second context was not valid, and what it had sent.
curl localhost:8080/memory/context/2-20261216T064640.531Z/memory/get/invalid.reason
curl localhost:8080/memory/context/2-20261216T064640.531Z/memory/get/invalid.payload

# payload field [.type] has value [baz], not [foo|bar]
# {"type":"baz","items":[1,2]}


# Other responses, for validations that are configured differently.
#
# With `"validResponse": {"statusCode": 202, "payload": "{\"status\":\"accepted\"}"}` in the validation, the first
# request is answered by it, instead of going on through the middlewares:
#
#   HTTP/1.1 202 Accepted
#   Content-Type: application/json
#
#   {"status":"accepted"}
#
# Without an `invalidResponse`, a request that is not valid gets a 400 with a report of the conditions that it failed.
# For the second request (the value at `.type` is not one of those that are expected):
#
#   HTTP/1.1 400 Bad Request
#   Content-Type: application/json
#
#   {
#     "error": "Request validation failed",
#     "validation": 1,
#     "failures": [
#       {
#         "type": "payload",
#         "index": 1,
#         "condition": "hasPathValues",
#         "path": ".type",
#         "expected": "foo|bar",
#         "actual": "baz",
#         "reason": "payload field [.type] has value [baz], not [foo|bar]"
#       }
#     ]
#   }
#
# And for a request that has no Authorization header and no `.items` in the body, both conditions are reported:
#
#   {
#     "error": "Request validation failed",
#     "validation": 1,
#     "failures": [
#       {
#         "type": "header",
#         "index": 1,
#         "name": "Authorization",
#         "condition": "isPresent",
#         "expected": "present",
#         "actual": "absent",
#         "reason": "header [Authorization] is not present"
#       },
#       {
#         "type": "payload",
#         "index": 1,
#         "condition": "hasPaths",
#         "path": ".items",
#         "expected": "present",
#         "actual": "absent",
#         "reason": "payload has no field at [.items]"
#       }
#     ]
#   }
#
# The same is reported for a header whose value is not one of the `valueIn`, with the values that it has:
#
#   {"type": "header", "index": 1, "name": "X-Env", "condition": "valueIn", "expected": ["prod", "stage-[0-9]+"],
#    "actual": ["dev"], "reason": "header [X-Env] value [dev] is not one of [prod stage-[0-9]+]"}


curl localhost:8080/request/validation
curl -X POST localhost:8080/request/validation/clear
```

</details>

<details>
<summary>Request Validation with Response Payload Example</summary>

A request that fails the validation gets the failure response. A request that passes all the validations goes on through the middleware chain, and gets the [response payload](../response/payload/README.md) that is configured for it.

```
# 1. The validation. It applies to the requests whose URI starts with /orders:
#    - the X-Api-Key header has to be present
#    - the body (JSON or YAML) has to have `.customer.id` and `.items`, and `.type` has to be `standard` or `gift`
#    It captures the API key and the customer id, and has a response for the requests that fail it. It has no
#    `validResponse`, so the requests that pass it go on to the rest of the middlewares.
curl -X POST localhost:8080/request/validation/add --data '
{
  "match": {"uriPrefix": "/orders"},
  "validate": {
    "headers": [{"name": "X-Api-Key", "isPresent": true}],
    "payload": [{"hasPaths": [".customer.id", ".items"], "hasPathValues": [[".type", "standard|gift"]]}]
  },
  "capture": {"headers": {"X-Api-Key": "{apiKey}"}, "bodyPaths": ["customer={.customer.id}"]},
  "invalidResponse": {"statusCode": 422, "payload": "{\"error\":\"invalid order\"}"}
}'

# Added [1] validations to port [8080]


# 2. The response payload, for the same URI.
curl -X POST localhost:8080/response/payload/set/matches --data '
{
  "matches": [{"uriPrefix": "/orders"}],
  "payload": "{\"status\":\"accepted\",\"message\":\"order received\"}",
  "contentType": "application/json"
}'


# 3. A request that passes the validation: it has the key, and the body has the paths and a `.type` that is allowed.
#    The validation captures apiKey=k-123 and customer=c-42, and the request goes on and is served by the payload.
curl -i -X POST localhost:8080/orders -H 'X-Api-Key: k-123' -H 'Content-Type: application/json' \
  --data '{"type":"gift","customer":{"id":"c-42"},"items":[{"sku":"a1","qty":2}]}'

# HTTP/1.1 200 OK
# Content-Type: application/json
#
# {
#   "message": "order received",
#   "status": "accepted"
# }


# 4. A request that fails the validation: there is no X-Api-Key header.
#    The validation fails, so the request is answered by the `invalidResponse`, and never gets to the payload.
#    It captures customer=c-42, as the body has it, and there is no API key to capture.
curl -i -X POST localhost:8080/orders -H 'Content-Type: application/json' \
  --data '{"type":"gift","customer":{"id":"c-42"},"items":[{"sku":"a1","qty":2}]}'

# HTTP/1.1 422 Unprocessable Entity
# Content-Type: application/json
#
# {"error":"invalid order"}


# 5. A request that fails the validation of its body: `.type` is not one of the types, and there is no `.items`.
#    Answered by the `invalidResponse`, as for any other failure. It captures apiKey=k-123 and customer=c-43.
curl -i -X POST localhost:8080/orders -H 'X-Api-Key: k-123' -H 'Content-Type: application/json' \
  --data '{"type":"rush","customer":{"id":"c-43"}}'

# HTTP/1.1 422 Unprocessable Entity
# Content-Type: application/json
#
# {"error":"invalid order"}


# 6. A URI that the validation does not match is not validated, and is served as it is without it: here, by goto's
#    default response, as it has no payload. (A payload that matches it would be served.)
curl localhost:8080/health

# What was stored: a context for each of the requests that matched, whether they passed or not. The requests that failed
# (4 and 5) have the payload that they had in `invalid.payload`, and the reasons in `invalid.reason`, with their captures.
curl localhost:8080/memory/contexts/memory
```

Without the `invalidResponse`, the requests of 4 and 5 are answered with the [report of the failed conditions](#request-validation) instead of the `422`.

##### The same, in a startup config and with ctl

The validations are part of the HTTP config of a server port, next to its response payloads, and are the same as those of the API: `request.validations` takes the validations that `/request/validation/add` takes (a list of them, in YAML or JSON), and `response.payloads` the payloads that `/response/payload/set/matches` takes.

```yaml
http:
  servers:
  - port: 8080
    request:
      validations:
      - match:
          uriPrefix: /orders
        validate:
          headers:
          - name: X-Api-Key
            isPresent: true
          payload:
          - hasPaths: [".customer.id", ".items"]
            hasPathValues:
            - [".type", "standard|gift"]
        capture:
          headers:
            X-Api-Key: "{apiKey}"
          bodyPaths:
          - "customer={.customer.id}"
        invalidResponse:
          statusCode: 422
          payload: '{"error":"invalid order"}'
    response:
      payloads:
      - matches:
        - uriPrefix: /orders
        payload: '{"status":"accepted","message":"order received"}'
        contentType: application/json
```

* As a startup config (a file in a path of `--config`), goto loads it when it starts, and again when the file changes: the validations that the file added are replaced by those of the new version, and removed when the file is removed. Validations that the port got in another way (the API) are left alone.
* With ctl (`goto apply -f <file>`), the same file is sent to the APIs of the goto of the current context: the validations of each port in one call to `/port={port}/request/validation/add`, and then its payloads. (Known issue, not specific to validations: a response payload that is JSON text is escaped once more on its way through ctl, and is served with a backslash before each of its quotes. Use a startup config or the API for such payloads; validations are not affected.)
* The validations are loaded before the payloads, and if one of the validations of a port is not valid none of them is added (it is reported in the log), while the payloads are loaded all the same.
* A port with both behaves as in the example above: a request that passes the validations of the port is served by its payload, and one that fails them gets the failure response.

</details>
