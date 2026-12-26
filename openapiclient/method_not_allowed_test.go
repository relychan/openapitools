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
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/relychan/goutils/httperror"
	"github.com/relychan/openapitools/openapiclient/handler/proxyhandler"
	"github.com/stretchr/testify/require"
)

func TestMethodNotAllowed(t *testing.T) {
	client, received := newUpstreamClient(t, "{basePath: /api}", `
  paths:
    /pets: {post: {}, get: {}}
    /pets/{id}: {get: {}}
    /pets/{id:[0-9]+}: {put: {}}
    /pets/{id}.json: {patch: {}}
    /pets/mine: {delete: {}}
    /files/*: {get: {}}
    /files/a: {post: {}}
    /empty: {}
    /search?q={q}: {get: {}}
`, "{}")

	for _, tc := range []struct {
		method string
		target string
		status int
		allow  string
	}{
		{http.MethodDelete, "/api/pets", http.StatusMethodNotAllowed, "GET, POST"},
		{http.MethodDelete, "/api/pets/", http.StatusMethodNotAllowed, "GET, POST"},
		{http.MethodHead, "/api/pets", http.StatusMethodNotAllowed, "GET, POST"},
		{http.MethodOptions, "/api/pets", http.StatusMethodNotAllowed, "GET, POST"},
		{http.MethodPost, "/api/pets/a", http.StatusMethodNotAllowed, "GET"},
		{http.MethodPost, "/api/pets/1", http.StatusMethodNotAllowed, "GET, PUT"},
		{http.MethodPost, "/api/pets/a.json", http.StatusMethodNotAllowed, "GET, PATCH"},
		{http.MethodPost, "/api/pets/mine", http.StatusMethodNotAllowed, "DELETE, GET"},
		{http.MethodPut, "/api/files/a", http.StatusMethodNotAllowed, "GET, POST"},
		{http.MethodPut, "/api/files/b/c", http.StatusMethodNotAllowed, "GET"},
		{http.MethodPost, "/api/search?q=1", http.StatusMethodNotAllowed, "GET"},
		// less specific routes are still used
		{http.MethodGet, "/api/pets/mine", http.StatusOK, ""},
		{http.MethodGet, "/api/files/a", http.StatusOK, ""},
		{http.MethodGet, "/api/empty", http.StatusNotFound, ""},
		{http.MethodGet, "/api/pets/1/x", http.StatusNotFound, ""},
		{http.MethodGet, "/api/unknown", http.StatusNotFound, ""},
		{http.MethodDelete, "/pets", http.StatusNotFound, ""},
	} {
		t.Run(tc.method+tc.target, func(t *testing.T) {
			count := received.Count

			writer := serveRegression(client, tc.method, tc.target, "")
			require.Equal(t, tc.status, writer.Code, writer.Body.String())
			require.Equal(t, tc.allow, writer.Header().Get("Allow"))

			if tc.status == http.StatusOK {
				return
			}

			require.Equal(t, count, received.Count)

			requestURL, err := url.Parse(tc.target)
			require.NoError(t, err)

			recorder := httptest.NewRecorder()

			_, err = client.Stream(t.Context(), recorder, proxyhandler.NewRequest(tc.method, requestURL, http.Header{}, nil))
			require.Error(t, err)
			require.Equal(t, tc.status, recorder.Code)
			require.Equal(t, tc.allow, recorder.Header().Get("Allow"))

			_, _, err = client.Execute(t.Context(), tc.method, tc.target, nil, nil)

			var httpErr *httperror.HTTPError

			require.ErrorAs(t, err, &httpErr)
			require.Equal(t, tc.status, httpErr.Status)

			if tc.allow != "" {
				require.Contains(t, httpErr.Detail, tc.allow)
			}
		})
	}
}
