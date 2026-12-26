# AGENTS.md

## Project Overview

`github.com/relychan/openapitools` — a Go library providing OpenAPI-aware HTTP proxy client capabilities. Three main packages:

- **`oaschema`** — parses OpenAPI 3.0 / Swagger 2.0 resource definitions, handles JSON/YAML unmarshaling, converts Swagger 2.0 → OpenAPI 3.0, and merges spec overlays.
- **`oasvalidator`** — validates operations, parameters, schemas and content types at load time (`ValidateOperation` → `oaschema.Operation`), validates values against schemas at runtime (strict mode), and encodes/decodes bodies and parameters.
- **`openapiclient`** — builds a proxy client from an `oaschema.OpenAPIResourceDefinition`: HTTP client, weighted round-robin load balancer, trie-based route matching, and per-operation handlers (REST, GraphQL).

The `jsonschema/generator/` subdirectory is a **separate Go module** (`go.mod`) that generates `jsonschema/openapitools.schema.json` from the `oaschema` Go types.

## Development Commands

```bash
make test          # go test -v -race -timeout 3m -coverpkg=./... -coverprofile=coverage.out ./...
make lint          # golangci-lint run
make lint-fix      # golangci-lint run --fix
make format        # gofmt -w -s .
make vulncheck     # govulncheck for both modules
make build-jsonschema  # regenerate jsonschema/openapitools.schema.json (uses Go workspaces)
```

## Code Style & Linting

Configured in `.golangci.yml` — all linters enabled by default with these key settings:

- **Line length**: 200 characters max (lll)
- **Cyclomatic complexity**: 20 max (cyclop)
- **Cognitive complexity**: 40 min (gocognit)
- **Function length**: 140 lines / 50 statements (funlen)
- **Nesting complexity**: 10 min (nestif)
- **Max public structs per package**: 10 (revive)

Disabled linters: `varnamelen`, `exhaustruct`, `wrapcheck`, `wsl`, `mnd`, `gochecknoglobals`, `nilnil`, `contextcheck`, `tagalign`, `tagliatelle`, `ireturn`, `recvcheck`.

Formatters in use: `gci`, `gofmt`, `gofumpt`, `goimports`, `golines`.

Banned packages: `math/rand` (use `math/rand/v2`), `github.com/pkg/errors` (use stdlib `errors`).

Test files (`*_test.go`) are excluded from linter checks.

## Architecture Notes

### Package layout

```
oaschema/                        # OpenAPI schema parsing
  resource.go                    # OpenAPIResourceDefinition (Ref + Spec fields)
  config.go                      # OpenAPIResourceSettings (HTTP config, headers, health check)
  enum.go                        # Extension name constants, security/encoding enums
  error.go                       # Error constants for encoding/decoding stages
  resource_v2.go                 # Swagger 2.0 → OpenAPI 3.0 conversion
  operation.go                   # Operation, RequestBody, MediaType — validated operation model (output of oasvalidator)
  parser.go / overlay.go         # Spec parsing and overlay (patch) application
  utils.go                       # Spec building/merging utilities

oasvalidator/                    # Load-time spec validation and runtime value validation
  operation.go                   # ValidateOperation() — resolves $refs, validates parameters, request body and success responses
  parameter.go / schema.go       # Parameter definition and schema validation
  validation.go                  # ValidateValue() and typed validators used in strict mode
  utils.go                       # ValidateContentType() (request bodies), ValidateResponseContentType() (responses)
  contentdecoder/                # Body decoders by content type (JSON, XML, text, data URI; binary → []byte fallback)
  contentencoder/                # Body encoders (JSON, XML, multipart, URL-encoded, text, binary)
  parameter/                     # Path, query, header, cookie parameter encoding/decoding

openapiclient/
  client.go                      # ProxyClient struct — Execute(), Stream(), Metadata(), Close()
  execute.go                     # Execute() and Stream() with OpenTelemetry tracing
  metadata.go                    # BuildMetadataTree() — populates trie at init time
  option.go                      # ClientOption functional options
  utils.go                       # newRequest(), writeErrorResponse(), parseServerURL()
  types.go                       # Error vars, tracingResponseWriter, tracer
  handler/
    handler.go                   # NewProxyHandler() factory — selects handler by extension type
    proxyhandler/
      handler.go                 # ProxyHandler interface: Type(), Handle(), Stream()
      types.go                   # Request, ProxyHandleOptions, RequestTemplateData, credential types
      security.go                # OpenAPIAuthenticator — manages security schemes
    resthandler/
      handler.go                 # RESTfulHandler implementation
      config.go                  # ProxyRESTfulRequestConfig; ProxyActionTypeREST constant
      request.go / response.go   # Request/response building, transformation and strict-mode response validation
    graphqlhandler/
      handler.go                 # GraphQLHandler implementation
      config.go                  # GraphQL-specific configuration (ProxyGraphQLActionConfig, ProxyGraphQLRequestConfig, ProxyCustomGraphQLResponseConfig)
      request.go                 # GraphQL request construction
      response.go                # GraphQL response evaluation — JMESPath-based error mapping, HTTP status resolution
      utils.go                   # ValidateGraphQLString, type conversions, error utilities
  internal/
    tree.go                      # Trie-based route matching
    types.go                     # Route, MethodHandler, Node structs; routing error types

jsonschema/generator/            # Separate Go module — generates openapitools.schema.json
```

### Route matching

`openapiclient/internal/tree.go` implements a trie with five node types, matched in this order: static, mixed (`{id}.json`, `v{id}`, `{a}-{b}`; see `internal/mixed.go`), regexp (`{id:[0-9]+}`), parameter (`{id}`), and catch-all (`*`). Among mixed segments, the one with the most static text wins; ambiguous values are split greedily. `metadata.go` populates the tree from OpenAPI path/method definitions at client init time.

If the path matches but the method doesn't, the client returns a `405` that lists the methods of every matching route, also in the `Allow` header of `ServeHTTP()` and `Stream()`. `HEAD` and `OPTIONS` aren't added automatically.

Document paths may contain a query string or fragment (`/pets?type=dog`, `/#Action=List`). Operations with the same method and path are told apart by the documented query (`internal/query.go`): `?type=dog` needs that value, `?uploads` and `?uploadId={id}` need the parameter with any value. The operation with the most matching conditions wins. If none matches, the default is the path without a suffix, then a fragment-only path, then the first query path in the document. Fragments are never sent by clients, so operations that differ only by fragment are skipped with a warning. Values sent by clients are different: `resthandler` still rejects a decoded `?` or `#` in the request path, because `gohttpc` would split the upstream URL there.

### Operation validation & content types

`openapiclient/internal/method.go` calls `oasvalidator.ValidateOperation()` for every operation at client init; any validation error fails loading the whole resource. Only the first `200`/`201`/`204` response with content (else `default`) is kept in `oaschema.Operation.Responses`, keyed by the spec's media type.

Request and response content types are validated differently:
- **Request bodies** use `ValidateContentType()` — only types the proxy can encode (JSON, XML, text, multipart); JSON is preferred.
- **Responses** use `ValidateResponseContentType()` — any well-formed media type, including binary (`image/png`, `application/pdf`) and ranges (`image/*`, `*/*`), since undecodable bodies pass through as `[]byte`.

At runtime, `resthandler.findResponseMediaType()` matches the upstream `Content-Type` against response keys: exact → same base type → `type/*` range → `*/*`.

### Value validation limits

`not` (`oasvalidator/not.go`) is enforced only if every keyword in its schema is validated by this package. `if`, `contains`, `propertyNames`, `prefixItems`, `dependentSchemas` and `unevaluated*` are ignored by `ValidateValue()`, so negating them would reject valid values. When adding support for one of them, remove it from `hasUnvalidatedRules()`.

Cookie parameters are validated by `ServeHTTP` only. `Execute()` and `Stream()` don't parse cookies.

### Request body size limit

`settings.maxRequestBodySize` (bytes, unlimited if zero or unset) limits bodies received by `ServeHTTP`; larger requests get a `413`. `Execute()` and `Stream()` are not limited because the caller provides the body. Bodies of unknown length are read up to the limit before the upstream request starts: `gohttpc` records a failed request body as an upstream failure, so aborting a stream could open the circuit breaker of a healthy server.

### Response content type

`ServeHTTP()` and `Stream()` always send `X-Content-Type-Options: nosniff`. If the upstream response has a body but no `Content-Type`, REST responses are sent as `application/octet-stream`. Never leave the header unset: `net/http` would guess it and may serve the body as HTML (XSS).

### Handler dispatch

Each OpenAPI operation gets exactly one handler, selected by the `x-rely-proxy-action` extension type field:
- No extension → REST handler (`resthandler`)
- `type: graphql` → GraphQL handler (`graphqlhandler`)

### Client options

`openapiclient/option.go` provides functional options for `ProxyClient`:
- `WithHTTPClient()`, `WithTimeout()`, `WithRetry()`, `WithAuthenticator()`
- `WithUserAgent()`, `WithGetEnvFunc()`
- `WithTraceHighCardinalityPath()`, `WithMetricHighCardinalityPath()`
- `WithCustomAttributesFunc()`, `EnableClientTrace()`
- `AllowTraceRequestHeaders()`, `AllowTraceResponseHeaders()`

### OpenAPI extensions

| Extension                       | Scope            | Purpose                                               |
| ------------------------------- | ---------------- | ----------------------------------------------------- |
| `x-rely-server-weight`          | server object    | Weighted round-robin weight                           |
| `x-rely-server-headers`         | server object    | Per-server injected headers                           |
| `x-rely-proxy-action`           | operation object | Handler config (REST params, GraphQL query/variables) |
| `x-rely-server-tls`             | server object    | TLS configuration, replaces `settings.http.tls`       |
| `x-rely-security-credentials`   | operation object | Per-operation credential overrides                    |
| `x-rely-oauth2-token-url-env`   | security scheme  | Env var for OAuth2 token URL                          |
| `x-rely-oauth2-refresh-url-env` | security scheme  | Env var for OAuth2 refresh URL                        |

`x-rely-server-tls` has the same fields as `settings.http.tls` and replaces it entirely for that server (nothing is merged). The other transport settings (proxy, dialer, timeouts) are copied from the shared HTTP client. Loading fails with `ErrServerTLSUnsupported` if `WithHTTPClient()` has a transport that isn't `*http.Transport`. OAuth2 token requests use the shared client, not the TLS config of a server.

### GraphQL handler configuration

`ProxyGraphQLActionConfig` (set via `x-rely-proxy-action` with `type: graphql`) has two sub-configs:

**`ProxyGraphQLRequestConfig`** — upstream request shape:
- `URL` — override request URL
- `Method` — `GET` or `POST` (default: `POST`)
- `Headers` — per-header JMESPath expressions for request transformation
- `Query` — GraphQL query string (required)
- `Variables` — JMESPath-mapped GraphQL variables
- `Extensions` — JMESPath-mapped GraphQL extensions

**`ProxyCustomGraphQLResponseConfig`** — response error mapping:
- `HTTPErrorCode` — default HTTP status to return when GraphQL `errors` field is present (400–599)
- `HTTPErrors` — `map[string][]string`: maps HTTP status code (string key) → one or more JMESPath expressions evaluated against GraphQL error objects; first matching expression wins, rules evaluated in ascending status-code order
- `Body` — optional `TemplateTransformerConfig` for response body transformation

### Error handling

All errors returned from `Execute` are [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) `httperror.HTTPError` values. Internal errors use `fmt.Errorf("context: %w", err)`. `writeErrorResponse()` checks `tracingResponseWriter.BytesWritten()` to avoid writing a response twice.

### Observability

OpenTelemetry tracing (`go.opentelemetry.io/otel`) is integrated at the `Execute` level and within handlers. Span names: `"Proxy"` (execute), handler spans inherit from context. Structured logging via `log/slog` with `gotel.GetLogger(ctx)`.
