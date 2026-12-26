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
	"testing"

	"github.com/stretchr/testify/require"
)

// Many documents put a query string or a fragment in the path to tell operations apart.
// They must be loaded, and the requests must be routed by the path only.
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

// The path without a query string or fragment is the most general one, so it wins in any order.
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
		second + ", " + first: "/second",
	} {
		client, received := newUpstreamClient(t, "{}", "\n  paths: {"+paths+"}\n", "{}")

		writer := serveRegression(client, http.MethodGet, "/pets", "")
		require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
		require.Equal(t, expected, received.URI, paths)
	}
}
