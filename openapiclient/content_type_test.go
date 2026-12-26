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
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/relychan/openapitools/openapiclient/handler/proxyhandler"
	"github.com/stretchr/testify/require"
)

// Responses without a content type must not be served as HTML.
func TestResponseContentTypeIsNotGuessed(t *testing.T) {
	const body = "<html><script>alert(1)</script></html>"

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType := r.URL.Query().Get("type")
		if contentType == "" {
			// A nil value prevents net/http from guessing the content type of the upstream.
			w.Header()["Content-Type"] = nil
		} else {
			w.Header().Set("Content-Type", contentType)
		}

		_, _ = io.WriteString(w, body)
	}))
	defer upstream.Close()

	client, err := newServerTLSClient(t, "{}", "{url: '"+upstream.URL+"'}")
	require.NoError(t, err)

	// A real server is required because it guesses missing content types.
	servers := map[string]http.Handler{
		"serve_http": client,
		"stream": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = client.Stream(r.Context(), w, proxyhandler.NewRequest(r.Method, r.URL, r.Header, nil))
		}),
	}

	for name, handler := range servers {
		t.Run(name, func(t *testing.T) {
			proxy := httptest.NewServer(handler)
			defer proxy.Close()

			for _, tc := range []struct {
				target      string
				status      int
				contentType string
			}{
				{"/x", http.StatusOK, "application/octet-stream"},
				{"/x?type=text/html", http.StatusOK, "text/html"},
				{"/x?type=application/json", http.StatusOK, "application/json"},
				{"/" + url.PathEscape("<script>alert(1)</script>"), http.StatusNotFound, "application/json"},
			} {
				response, err := http.Get(proxy.URL + tc.target) //nolint:noctx
				require.NoError(t, err)

				content, err := io.ReadAll(response.Body)
				require.NoError(t, err)
				require.NoError(t, response.Body.Close())

				require.Equal(t, tc.status, response.StatusCode)
				require.Equal(t, tc.contentType, response.Header.Get("Content-Type"), tc.target)
				require.Equal(t, "nosniff", response.Header.Get("X-Content-Type-Options"))

				if tc.status == http.StatusOK {
					require.Equal(t, body, string(content))
				} else {
					require.NotContains(t, string(content), "<script>")
				}
			}
		})
	}
}
