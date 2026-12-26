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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func writeMockJSON(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	assert.NoError(t, json.NewEncoder(w).Encode(value))
}

// newJSONPlaceholderServer creates a local server with the same responses as https://jsonplaceholder.typicode.com.
func newJSONPlaceholderServer(t *testing.T) *httptest.Server {
	t.Helper()

	mux := http.NewServeMux()

	mux.HandleFunc("GET /albums", func(w http.ResponseWriter, _ *http.Request) {
		albums := make([]map[string]any, 100)

		for i := range albums {
			albums[i] = map[string]any{"userId": i/10 + 1, "id": i + 1, "title": "album"}
		}

		writeMockJSON(t, w, albums)
	})

	mux.HandleFunc("GET /posts/1", func(w http.ResponseWriter, _ *http.Request) {
		writeMockJSON(t, w, map[string]any{
			"userId": 1,
			"id":     1,
			"title":  "sunt aut facere repellat provident occaecati excepturi optio reprehenderit",
			"body":   "quia et suscipit\nsuscipit recusandae consequuntur expedita et cum\nreprehenderit molestiae ut ut quas totam\nnostrum rerum est autem sunt rem eveniet architecto",
		})
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return server
}

// newRickAndMortyServer creates a local GraphQL server with the same responses as https://rickandmortyapi.com/graphql.
func newRickAndMortyServer(t *testing.T) *httptest.Server {
	t.Helper()

	mux := http.NewServeMux()

	mux.HandleFunc("POST /graphql", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}

		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&body)) {
			w.WriteHeader(http.StatusBadRequest)

			return
		}

		switch {
		case strings.Contains(body.Query, "query GetCharacters"):
			writeMockJSON(t, w, map[string]any{
				"data": map[string]any{
					"characters": map[string]any{
						"info":    map[string]any{"count": 1},
						"results": []any{map[string]any{"name": "Morty Smith"}},
					},
				},
			})
		case strings.Contains(body.Query, "query Character("):
			// The variable must be resolved from the request path.
			assert.Equal(t, map[string]any{"id": "1"}, body.Variables)

			writeMockJSON(t, w, map[string]any{
				"data": map[string]any{
					"character": map[string]any{"id": "1", "name": "Rick Sanchez"},
				},
			})
		default:
			assert.Fail(t, "unexpected GraphQL query", body.Query)
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return server
}
