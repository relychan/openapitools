// Copyright 2026 RelyChan Pte. Ltd
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package openapiclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pb33f/go-yaml"
	"github.com/relychan/openapitools/oaschema"
	"github.com/stretchr/testify/require"
)

type upstreamRequest struct {
	Count  int
	URI    string
	Header http.Header
	Body   string
}

// newUpstreamClient creates a client of a local server that records the last request.
// The spec must contain fields after the servers field.
func newUpstreamClient(
	t *testing.T,
	settings string,
	spec string,
	response string,
) (*ProxyClient, *upstreamRequest) {
	t.Helper()

	return newUpstreamClientWithOptions(t, settings, spec, response)
}

func newUpstreamClientWithOptions(
	t *testing.T,
	settings string,
	spec string,
	response string,
	options ...ClientOption,
) (*ProxyClient, *upstreamRequest) {
	t.Helper()

	received := &upstreamRequest{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*received = upstreamRequest{
			Count:  received.Count + 1,
			URI:    r.RequestURI,
			Header: r.Header.Clone(),
			Body:   string(body),
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(server.Close)

	var definition oaschema.OpenAPIResourceDefinition

	err := yaml.Unmarshal([]byte("settings: "+settings+`
spec:
  openapi: 3.1.0
  info: {title: test, version: "1"}
  servers: [{url: "`+server.URL+`"}]
`+spec), &definition)
	require.NoError(t, err)

	client, err := NewProxyClient(context.Background(), &definition, options...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })

	return client, received
}

func serveRegression(client *ProxyClient, method, target, body string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}

	request := httptest.NewRequest(method, target, reader)
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}

	writer := httptest.NewRecorder()
	client.ServeHTTP(writer, request)

	return writer
}

func TestRegression_ForwardRequestBody(t *testing.T) {
	client, received := newUpstreamClient(t, "{}", `
  paths:
    /json:
      post:
        requestBody: {content: {application/json: {schema: {type: object, properties: {id: {type: integer}}}}}}
    /undeclared:
      post: {}
    /custom:
      post:
        x-rely-proxy-action: {type: rest, request: {path: /renamed}}
      get:
        x-rely-proxy-action: {type: rest, request: {path: /renamed}}
    /multipart:
      post:
        requestBody: {content: {multipart/form-data: {schema: {type: object, properties: {name: {type: string}}}}}}
`, "{}")

	// The integer can not be represented by float64.
	const body = `{"id":9007199254740993}`

	for _, path := range []string{"/json", "/undeclared", "/custom"} {
		t.Run("serve_http"+path, func(t *testing.T) {
			writer := serveRegression(client, http.MethodPost, path, body)
			require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
			require.Equal(t, body, received.Body)
			require.Equal(t, "application/json", received.Header.Get("Content-Type"))
		})
	}

	t.Run("execute_map", func(t *testing.T) {
		_, _, err := client.Execute(t.Context(), http.MethodPost, "/json", nil, map[string]any{"id": 1})
		require.NoError(t, err)
		require.JSONEq(t, `{"id":1}`, received.Body)
		require.Equal(t, "application/json", received.Header.Get("Content-Type"))
	})

	t.Run("execute_reader", func(t *testing.T) {
		_, _, err := client.Execute(t.Context(), http.MethodPost, "/undeclared",
			http.Header{"Content-Type": []string{"text/csv"}}, strings.NewReader("a,b"))
		require.NoError(t, err)
		require.Equal(t, "a,b", received.Body)
		require.Equal(t, "text/csv", received.Header.Get("Content-Type"))
	})

	t.Run("multipart", func(t *testing.T) {
		writer := serveRegression(client, http.MethodPost, "/multipart", `{"name":"foo"}`)
		require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())

		_, params, err := mime.ParseMediaType(received.Header.Get("Content-Type"))
		require.NoError(t, err)

		form, err := multipart.NewReader(strings.NewReader(received.Body), params["boundary"]).ReadForm(1024)
		require.NoError(t, err)
		require.Equal(t, []string{"foo"}, form.Value["name"])
	})

	t.Run("no_body", func(t *testing.T) {
		writer := serveRegression(client, http.MethodGet, "/custom", "")
		require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
		require.Empty(t, received.Body)
	})

	t.Run("reject_trailing_data", func(t *testing.T) {
		count := received.Count
		writer := serveRegression(client, http.MethodPost, "/json", `{"id":1}{"id":"x"}`)
		require.Equal(t, http.StatusBadRequest, writer.Code)
		require.Equal(t, count, received.Count)
	})
}

func TestRegression_SecurityRequirements(t *testing.T) {
	const components = `
  components:
    securitySchemes:
      a: {type: http, scheme: bearer, x-rely-security-credentials: {apiKey: {value: token-a}}}
      b: {type: apiKey, in: header, name: X-Key, x-rely-security-credentials: {apiKey: {value: key-b}}}
      c: {type: apiKey, in: header, name: X-No-Credentials}
`

	testCases := []struct {
		Path string
		A    string
		B    string
	}{
		{Path: "/inherited", A: "Bearer token-a"},
		{Path: "/public"},
		{Path: "/unknown"},
		{Path: "/optional", B: "key-b"},
		{Path: "/and", A: "Bearer token-a", B: "key-b"},
		{Path: "/or", A: "Bearer token-a"},
		{Path: "/or-available", B: "key-b"},
		// Partial credentials are not sent if the requirement can not be fully satisfied.
		{Path: "/partial"},
	}

	client, received := newUpstreamClient(t, "{}", components+`
  security: [{a: []}]
  paths:
    /inherited: {get: {}}
    /public: {get: {security: []}}
    /unknown: {get: {security: [{other: []}]}}
    /optional: {get: {security: [{}, {b: []}]}}
    /and: {get: {security: [{a: [], b: []}]}}
    /or: {get: {security: [{a: []}, {b: []}]}}
    /or-available: {get: {security: [{a: [], c: []}, {b: []}]}}
    /partial: {get: {security: [{b: [], c: []}]}}
`, "{}")

	for _, tc := range testCases {
		t.Run(tc.Path, func(t *testing.T) {
			writer := serveRegression(client, http.MethodGet, tc.Path, "")
			require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
			require.Equal(t, tc.A, received.Header.Get("Authorization"))
			require.Equal(t, tc.B, received.Header.Get("X-Key"))
		})
	}

	t.Run("undeclared", func(t *testing.T) {
		client, received := newUpstreamClient(t, "{}", components+`
  paths:
    /: {get: {}}
`, "{}")

		writer := serveRegression(client, http.MethodGet, "/", "")
		require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
		require.Empty(t, received.Header.Get("Authorization"))
		require.Empty(t, received.Header.Get("X-Key"))
	})
}

func TestRegression_ValidateNumbers(t *testing.T) {
	client, received := newUpstreamClient(t, "{strict: true}", `
  paths:
    /items:
      post:
        requestBody:
          content:
            application/json:
              schema:
                type: object
                properties:
                  count: {type: integer, enum: [5, 6]}
                  price: {type: number, exclusiveMinimum: 0}
        responses:
          "200":
            description: ok
            content: {application/json: {schema: {type: object, properties: {id: {type: integer}}}}}
`, `{"id":1}`)

	writer := serveRegression(client, http.MethodPost, "/items", `{"count":5,"price":1}`)
	require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
	require.JSONEq(t, `{"id":1}`, writer.Body.String())
	require.Equal(t, 1, received.Count)

	for _, body := range []string{`{"count":5.5}`, `{"count":7}`, `{"price":0}`} {
		writer := serveRegression(client, http.MethodPost, "/items", body)
		require.Equal(t, http.StatusBadRequest, writer.Code, body)
	}

	require.Equal(t, 1, received.Count)
}

func TestRegression_RequestURLInjection(t *testing.T) {
	client, received := newUpstreamClient(t, "{}", `
  paths:
    /raw/{id}: {get: {}}
    /path/{id}:
      get:
        x-rely-proxy-action: {type: rest, request: {path: "/v2/{id}/x"}}
    /mapped:
      get:
        parameters: [{name: id, in: query, schema: {type: string}}]
        x-rely-proxy-action:
          type: rest
          request:
            path: "/v2/{id}"
            forwardAllQueryParams: false
            parameters: [{name: id, in: path, path: query.id}]
    /query/{id}:
      get:
        x-rely-proxy-action: {type: rest, request: {path: "/v2?fixed=1&id={id}"}}
    /original/{id}:
      get:
        x-rely-proxy-action: {type: rest, request: {forwardAllQueryParams: true}}
`, "{}")

	for _, target := range []string{
		"/raw/a%3Fadmin=true",
		"/raw/a%23b",
		"/path/a%3Fadmin=true%23",
		"/original/a%3Fadmin=true?q=1",
		"/mapped?id=a%2Fadmin",
		"/mapped?id=a%3Fadmin=true",
	} {
		t.Run("reject"+target, func(t *testing.T) {
			count := received.Count
			writer := serveRegression(client, http.MethodGet, target, "")
			require.Equal(t, http.StatusBadRequest, writer.Code, writer.Body.String())
			require.Equal(t, count, received.Count)
		})
	}

	for target, expected := range map[string]string{
		"/raw/a%20b":               "/raw/a%20b",
		"/raw/100%25?q=a%26b":      "/raw/100%25?q=a%26b",
		"/path/a%20b?q=1":          "/v2/a%20b/x?q=1",
		"/mapped?id=foo":           "/v2/foo",
		"/query/a%26admin=true%23": "/v2?fixed=1&id=a%26admin%3Dtrue%23",
	} {
		t.Run("allow"+target, func(t *testing.T) {
			writer := serveRegression(client, http.MethodGet, target, "")
			require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
			require.Equal(t, expected, received.URI)
		})
	}
}

func TestRegression_StreamRequestBody(t *testing.T) {
	const firstPart = 256 << 10

	received := make(chan struct{})
	size := make(chan int64, 1)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.CopyN(io.Discard, r.Body, firstPart)
		close(received)

		remain, _ := io.Copy(io.Discard, r.Body)
		size <- firstPart + remain
	}))
	defer server.Close()

	var definition oaschema.OpenAPIResourceDefinition

	require.NoError(t, yaml.Unmarshal([]byte(`
spec:
  openapi: 3.1.0
  info: {title: test, version: "1"}
  servers: [{url: "`+server.URL+`"}]
  paths:
    /: {post: {}}
`), &definition))

	client, err := NewProxyClient(t.Context(), &definition)
	require.NoError(t, err)

	defer client.Close()

	reader, writer := io.Pipe()

	go func() {
		_, _ = writer.Write([]byte(`"` + strings.Repeat("x", 2*firstPart)))

		// Finish the body only after the remote server received the first part.
		select {
		case <-received:
			_, _ = writer.Write([]byte(`"`))
			_ = writer.Close()
		case <-time.After(10 * time.Second):
			_ = writer.CloseWithError(errors.New("the request body is not streamed"))
		}
	}()

	request := httptest.NewRequest(http.MethodPost, "/", reader)
	request.Header.Set("Content-Type", "application/json")

	response := httptest.NewRecorder()
	client.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, int64(2*firstPart+2), <-size)
}

func TestRegression_LargeValidatedBody(t *testing.T) {
	client, received := newUpstreamClient(t, "{}", `
  paths:
    /:
      post:
        requestBody: {content: {application/json: {schema: {type: object, properties: {name: {type: string}}}}}}
`, "{}")

	body := `{"id":9007199254740993,"name":"` + strings.Repeat("x", 512<<10) + `"}`
	writer := serveRegression(client, http.MethodPost, "/", body)
	require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
	require.True(t, body == received.Body)
}

func TestRegression_StrictResponseKeepsLargeIntegers(t *testing.T) {
	client, _ := newUpstreamClient(t, "{strict: true}", `
  paths:
    /:
      get:
        responses:
          "200":
            description: ok
            content: {application/json: {schema: {type: object, properties: {id: {type: integer}}}}}
`, `{"id":9007199254740993}`)

	writer := serveRegression(client, http.MethodGet, "/", "")
	require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
	require.Equal(t, `{"id":9007199254740993}`, strings.TrimSpace(writer.Body.String()))
}

func TestRegression_EmptyChunkedBodyIsAbsent(t *testing.T) {
	client, received := newUpstreamClient(t, "{}", `
  paths:
    /required: {post: {requestBody: {required: true, content: {application/json: {}}}}}
    /optional: {post: {requestBody: {content: {application/json: {}}}}}
`, "{}")

	for path, status := range map[string]int{
		"/required": http.StatusBadRequest,
		"/optional": http.StatusOK,
	} {
		// The length of the body is unknown, so the server can not replace it with http.NoBody.
		request := httptest.NewRequest(http.MethodPost, path, io.MultiReader())
		request.Header.Set("Content-Type", "application/json")

		writer := httptest.NewRecorder()
		client.ServeHTTP(writer, request)
		require.Equal(t, status, writer.Code, path)
	}

	require.Equal(t, 1, received.Count)
}

func TestMaxRequestBodySize(t *testing.T) {
	const spec = `
  paths:
    /forward: {post: {}}
    /decode:
      post:
        requestBody: {content: {application/json: {schema: {type: string}}}}
`

	const limit = 100 << 10

	serve := func(client *ProxyClient, path string, size int, chunked bool) *httptest.ResponseRecorder {
		var body io.Reader = strings.NewReader(`"` + strings.Repeat("x", size-2) + `"`)
		if chunked {
			body = io.MultiReader(body)
		}

		request := httptest.NewRequest(http.MethodPost, path, body)
		request.Header.Set("Content-Type", "application/json")

		writer := httptest.NewRecorder()
		client.ServeHTTP(writer, request)

		return writer
	}

	client, received := newUpstreamClient(t, "{maxRequestBodySize: 102400}", spec, "{}")
	unlimited, _ := newUpstreamClient(t, "{}", spec, "{}")

	for _, path := range []string{"/forward", "/decode"} {
		for _, chunked := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/chunked=%t", path, chunked), func(t *testing.T) {
				writer := serve(client, path, limit, chunked)
				require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
				require.Len(t, received.Body, limit)

				count := received.Count
				writer = serve(client, path, limit+1, chunked)
				require.Equal(t, http.StatusRequestEntityTooLarge, writer.Code, writer.Body.String())
				require.Contains(t, writer.Body.String(), "102400 bytes")
				// The remote server must not receive a partial request.
				require.Equal(t, count, received.Count)

				writer = serve(unlimited, path, 10*limit, chunked)
				require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
			})
		}
	}

	t.Run("wrong_content_length", func(t *testing.T) {
		// For example, a middleware decompresses the body without updating the length.
		request := httptest.NewRequest(http.MethodPost, "/forward", strings.NewReader(strings.Repeat("1", 2*limit)))
		request.Header.Set("Content-Type", "application/json")
		request.ContentLength = 10

		writer := httptest.NewRecorder()
		client.ServeHTTP(writer, request)
		require.Equal(t, http.StatusRequestEntityTooLarge, writer.Code, writer.Body.String())
	})

	t.Run("real_server", func(t *testing.T) {
		server := httptest.NewServer(client)
		defer server.Close()

		resp, err := http.Post(server.URL+"/forward", "application/json",
			io.MultiReader(strings.NewReader(strings.Repeat("1", limit+1))))
		require.NoError(t, err)

		defer resp.Body.Close()

		require.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
		require.True(t, resp.Close)
	})

	t.Run("negative", func(t *testing.T) {
		_, err := NewProxyClient(t.Context(), &oaschema.OpenAPIResourceDefinition{
			Settings: &oaschema.OpenAPIResourceSettings{MaxRequestBodySize: -1},
		})
		require.ErrorIs(t, err, ErrInvalidMaxRequestBodySize)
	})
}
