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
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pb33f/go-yaml"
	"github.com/relychan/openapitools/oaschema"
	"github.com/stretchr/testify/require"
)

func TestMixedPathSegments(t *testing.T) {
	// Each operation responds with its name and parameters in the upstream path.
	operation := func(pattern, upstream string) string {
		return `"` + pattern + `": {get: {x-rely-proxy-action: {type: rest, request: {path: "` + upstream + `"}}}}`
	}

	paths := []string{
		operation("/a/{id}", "/plain/{id}"),
		operation("/a/{id}.json", "/json/{id}"),
		operation("/a/{id}.min.json", "/min/{id}"),
		operation("/a/index.json", "/index"),
		operation("/a/{id}.json/raw", "/json-raw/{id}"),
		operation("/v{version}/users/{id}", "/version/{version}/{id}"),
		operation("/repos/{owner}-{repo}", "/repo/{owner}/{repo}"),
		operation("/files/{name}.{ext}", "/file/{name}/{ext}"),
		operation("/odata/Users('{id}')", "/odata/{id}"),
		operation("/jobs/{id}:cancel", "/cancel/{id}"),
		operation("/n/{id}.x", "/any/{id}"),
		operation("/n/{id:^(a|[0-9]{2})$}.x", "/regexp/{id}"),
		operation("/n/{x:(a)(b)}-{y:c?}.y", "/groups/{x}/{y}"),
		operation("/q/{id}.json?full=/x", "/full/{id}"),
		operation("/q/{id}.json", "/short/{id}"),
		operation("/open/x{id", "/open"),
	}

	client, received := newUpstreamClient(
		t, "{}", "\n  paths: {"+strings.Join(paths, ", ")+"}\n", "{}",
	)

	for target, expected := range map[string]string{
		"/a/1":                "/plain/1",
		"/a/1.xml":            "/plain/1.xml",
		"/a/.json":            "/plain/.json",
		"/a/1xjson":           "/plain/1xjson",
		"/a/1.json":           "/json/1",
		"/a/1.json/":          "/json/1",
		"/a/1.min.json":       "/min/1",
		"/a/index.json":       "/index",
		"/a/1.json/raw":       "/json-raw/1",
		"/a/1.min.json/raw":   "/json-raw/1.min",
		"/v2/users/3":         "/version/2/3",
		"/repos/foo-bar":      "/repo/foo/bar",
		"/files/a.tar.gz":     "/file/a.tar/gz",
		"/odata/Users('5')":   "/odata/5",
		"/jobs/7:cancel":      "/cancel/7",
		"/n/12.x":             "/regexp/12",
		"/n/a.x":              "/regexp/a",
		"/n/123.x":            "/any/123",
		"/n/ab-c.y":           "/groups/ab/c",
		"/q/1.json?full=%2Fx": "/full/1?full=%2Fx",
		"/q/1.json":           "/short/1",
		"/a/b%20c.json":       "/json/b%20c",
	} {
		t.Run(target, func(t *testing.T) {
			writer := serveRegression(client, http.MethodGet, target, "")
			require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
			require.Equal(t, expected, received.URI)
		})
	}

	for _, target := range []string{"/v/users/3", "/x2/users/3", "/repos/foo", "/jobs/7", "/a/1.json/other", "/a/1%2F2.json"} {
		t.Run("not_found"+target, func(t *testing.T) {
			writer := serveRegression(client, http.MethodGet, target, "")
			require.Equal(t, http.StatusNotFound, writer.Code, writer.Body.String())
		})
	}
}

// Parameters in mixed segments are validated with their schemas.
func TestMixedPathSegments_Validation(t *testing.T) {
	client, received := newUpstreamClient(t, "{}", `
  paths:
    /a/{id}.json:
      get:
        parameters: [{name: id, in: path, required: true, schema: {type: integer}}]
`, "{}")

	writer := serveRegression(client, http.MethodGet, "/a/abc.json", "")
	require.Equal(t, http.StatusBadRequest, writer.Code, writer.Body.String())
	require.Zero(t, received.Count)

	writer = serveRegression(client, http.MethodGet, "/a/12.json", "")
	require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
	require.Equal(t, "/a/12.json", received.URI)
}

func TestDocumentWithoutPaths(t *testing.T) {
	swaggerPath := filepath.Join(t.TempDir(), "swagger.yaml")

	require.NoError(t, os.WriteFile(swaggerPath, []byte(`
swagger: "2.0"
info: {title: test, version: "1"}
host: localhost
schemes: [http]
`), 0o600))

	for name, config := range map[string]string{
		"openapi": `spec: {openapi: 3.1.0, info: {title: test, version: "1"}, servers: [{url: "http://localhost"}]}`,
		"null":    `spec: {openapi: 3.1.0, info: {title: test, version: "1"}, servers: [{url: "http://localhost"}], paths: null}`,
		"swagger": "ref: " + swaggerPath,
	} {
		t.Run(name, func(t *testing.T) {
			var definition oaschema.OpenAPIResourceDefinition

			require.NoError(t, yaml.Unmarshal([]byte(config), &definition))

			client, err := NewProxyClient(t.Context(), &definition)
			require.NoError(t, err)

			defer func() { _ = client.Close() }()

			writer := serveRegression(client, http.MethodGet, "/pets", "")
			require.Equal(t, http.StatusNotFound, writer.Code)
		})
	}
}
