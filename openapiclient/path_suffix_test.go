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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Many documents put a query string or a fragment in the path to tell operations apart.
// They must be loaded and routed.
func TestDocumentPathWithQueryOrFragment(t *testing.T) {
	testCases := []struct {
		name   string
		paths  string
		method string
		target string
	}{
		{"static_query", `{"/pets?type=dog": {get: {}}}`, http.MethodGet, "/pets?type=dog"},
		{"static_fragment", `{"/pets#dogs": {get: {}}}`, http.MethodGet, "/pets"},
		{"root_query", `{"/?Action=List": {get: {}}}`, http.MethodGet, "/?Action=List"},
		{"root_fragment", `{"/#Action=List": {get: {}}}`, http.MethodGet, "/?Action=List"},
		{"root_fragments", `{"/#Action=List": {get: {}}, "/#Action=Get": {get: {}}}`, http.MethodGet, "/?Action=Get"},
		{"trailing_slash", `{"/pets/?type=dog": {get: {}}}`, http.MethodGet, "/pets/?type=dog"},
		{"same_static_path", `{"/pets?type=dog": {get: {}}, "/pets?type=cat": {get: {}}}`, http.MethodGet, "/pets?type=cat"},
		{"other_method", `{"/pets": {get: {}}, "/pets#create": {get: {}, post: {}}}`, http.MethodPost, "/pets"},
		{"param_query", `{"/pets/{id}?uploads": {get: {}}}`, http.MethodGet, "/pets/1?uploads="},
		{"param_fragment", `{"/pets/{id}#uploads": {get: {}}, "/pets/{id}": {get: {}}}`, http.MethodGet, "/pets/1"},
		{"param_trailing_slash", `{"/pets/{id}/?a=b": {get: {}}}`, http.MethodGet, "/pets/1/?a=b"},
		{"param_query_slash", `{"/pets/{id}?next=/a/b": {get: {}}}`, http.MethodGet, "/pets/1?next=%2Fa%2Fb"},
		{"param_query_template", `{"/pets/{id}?limit={limit}": {get: {}}}`, http.MethodGet, "/pets/1?limit=2"},
		{"regexp_query", `{"/pets/{id:[0-9]?[0-9]}?a=/b": {get: {}}}`, http.MethodGet, "/pets/12?a=%2Fb"},
		{"wildcard", `{"/files/*?a=b": {get: {}}, "/files/*": {get: {}}}`, http.MethodGet, "/files/x?a=b"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client, received := newUpstreamClient(t, "{}", "\n  paths: "+tc.paths+"\n", "{}")

			writer := serveRegression(client, tc.method, tc.target, "")
			require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
			require.Equal(t, tc.target, received.URI)
		})
	}
}

// The most general path is the default in any order.
func TestDocumentPathWithQueryOrFragment_Precedence(t *testing.T) {
	const (
		plain  = `"/pets": {get: {x-rely-proxy-action: {type: rest, request: {path: /plain}}}}`
		first  = `"/pets#first": {get: {x-rely-proxy-action: {type: rest, request: {path: /first}}}}`
		second = `"/pets?second": {get: {x-rely-proxy-action: {type: rest, request: {path: /second}}}}`
	)

	for paths, expected := range map[string]string{
		plain + ", " + first:  "/plain",
		first + ", " + plain:  "/plain",
		first + ", " + second: "/first",
		second + ", " + first: "/first",
	} {
		client, received := newUpstreamClient(t, "{}", "\n  paths: {"+paths+"}\n", "{}")

		writer := serveRegression(client, http.MethodGet, "/pets", "")
		require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
		require.Equal(t, expected, received.URI, paths)
	}
}

func TestDocumentPathWithQuery_Match(t *testing.T) {
	operation := func(pattern, name string) string {
		return `"` + pattern + `": {get: {x-rely-proxy-action: {type: rest, request: {path: /` + name +
			`, forwardAllQueryParams: false}}}}`
	}

	s3 := []string{
		operation("/{key}?uploadId={id}", "parts"),
		operation("/{key}?partNumber={n}&uploadId={id}", "part"),
		operation("/{key}?uploads", "uploads"),
		operation("/{key}?list-type=2", "v2"),
		operation("/{key}?list-type", "any-type"),
		operation("/{key}", "plain"),
	}

	pets := []string{
		operation("/pets?type=dog", "dog"),
		operation("/pets?type=cat#cats", "cat"),
		operation("/pets?type=big%20cat", "big-cat"),
	}

	testCases := []struct {
		name     string
		paths    []string
		target   string
		expected string
	}{
		{"any_value", s3, "/a?uploadId=1", "/parts"},
		{"most_conditions", s3, "/a?uploadId=1&partNumber=2", "/part"},
		{"no_value", s3, "/a?uploads", "/uploads"},
		{"empty_value", s3, "/a?uploads=", "/uploads"},
		{"exact_value", s3, "/a?list-type=2", "/v2"},
		{"other_value", s3, "/a?list-type=3", "/any-type"},
		{"partial", s3, "/a?partNumber=2", "/plain"},
		{"unknown_query", s3, "/a?foo=bar", "/plain"},
		{"no_query", s3, "/a", "/plain"},
		{"first", pets, "/pets?type=dog", "/dog"},
		{"second", pets, "/pets?type=cat&limit=1", "/cat"},
		{"repeated", pets, "/pets?type=bird&type=cat", "/cat"},
		{"escaped", pets, "/pets?type=big+cat", "/big-cat"},
		{"fallback", pets, "/pets?type=bird", "/dog"},
		{
			"wildcard",
			[]string{operation("/files/*", "all"), operation("/files/*?raw", "raw")},
			"/files/x?raw", "/raw",
		},
		{
			"trailing_slash",
			[]string{operation("/pets/?a=1", "one"), operation("/pets?a=2", "two")},
			"/pets?a=2", "/two",
		},
		{
			"regexp",
			[]string{operation("/x/{id:[0-9]?}#a", "fragment"), operation("/x/{id:[0-9]?}", "plain")},
			"/x/1", "/plain",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client, received := newUpstreamClient(
				t, "{}", "\n  paths: {"+strings.Join(tc.paths, ", ")+"}\n", "{}",
			)

			writer := serveRegression(client, http.MethodGet, tc.target, "")
			require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
			require.Equal(t, tc.expected, received.URI)

			_, _, err := client.Execute(t.Context(), http.MethodGet, tc.target, nil, nil)
			require.NoError(t, err)
			require.Equal(t, tc.expected, received.URI)
		})
	}
}
