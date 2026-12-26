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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRequiredCookies(t *testing.T) {
	testCases := []struct {
		name      string
		parameter string
		cookie    string
		status    int
	}{
		{"required_none", "required: true, schema: {type: string}", "", http.StatusBadRequest},
		{"required_other", "required: true, schema: {type: string}", "a=b", http.StatusBadRequest},
		{"required_present", "required: true, schema: {type: string}", "session=x", http.StatusOK},
		{"required_invalid", "required: true, schema: {type: integer}", "session=x", http.StatusBadRequest},
		{"required_object", "required: true, schema: {type: object, properties: {a: {type: string}}}", "", http.StatusBadRequest},
		{"required_content_none", "required: true, content: {application/json: {schema: {type: integer}}}", "", http.StatusBadRequest},
		{"required_content_other", "required: true, content: {application/json: {schema: {type: integer}}}", "a=b", http.StatusBadRequest},
		{"required_content_present", "required: true, content: {application/json: {schema: {type: integer}}}", "session=1", http.StatusOK},
		{"optional_none", "schema: {type: string}", "", http.StatusOK},
		{"optional_other", "schema: {type: string}", "a=b", http.StatusOK},
		{"optional_content_none", "content: {application/json: {schema: {type: integer}}}", "", http.StatusOK},
		{"optional_content_other", "content: {application/json: {schema: {type: integer}}}", "a=b", http.StatusOK},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client, received := newUpstreamClient(t, "{}", `
  paths:
    /x: {get: {parameters: [{name: session, in: cookie, `+tc.parameter+`}]}}
`, "{}")

			request := httptest.NewRequest(http.MethodGet, "/x", nil)
			if tc.cookie != "" {
				request.Header.Set("Cookie", tc.cookie)
			}

			writer := httptest.NewRecorder()
			client.ServeHTTP(writer, request)
			require.Equal(t, tc.status, writer.Code, writer.Body.String())

			if tc.status != http.StatusOK {
				require.Contains(t, writer.Body.String(), "session")
				require.Zero(t, received.Count)
			}
		})
	}
}

func TestNotSchema(t *testing.T) {
	testCases := []struct {
		name    string
		schema  string
		valid   []string
		invalid []string
	}{
		{"type", "{not: {type: string}}", []string{"1", "null", "{}", "[]"}, []string{`"x"`}},
		{"integer", "{not: {type: integer}}", []string{"1.5", `"1"`}, []string{"1"}},
		{
			"null", `{type: object, properties: {a: {not: {type: "null"}}}}`,
			[]string{`{"a":1}`, "{}"},
			[]string{`{"a":null}`},
		},
		{"enum", "{type: string, not: {enum: [a, b]}}", []string{`"c"`}, []string{`"a"`, "1"}},
		{"enum_container", "{not: {enum: [a]}}", []string{"{}", "[]", "1"}, []string{`"a"`}},
		{"const", "{type: integer, not: {const: 0}}", []string{"1"}, []string{"0"}},
		{"pattern", "{type: string, not: {pattern: ^x-}}", []string{`"y"`}, []string{`"x-y"`}},
		{"range", "{type: number, not: {minimum: 1, maximum: 5}}", []string{"0", "6"}, []string{"1", "5"}},
		{"required", "{type: object, not: {required: [a, b]}}", []string{"{}", `{"a":1}`}, []string{`{"a":1,"b":2}`}},
		{
			"nested", "{type: object, properties: {a: {not: {type: string}}}}",
			[]string{`{"a":1}`, "{}"},
			[]string{`{"a":"x"}`},
		},
		{
			"property_value", "{not: {required: [role], properties: {role: {const: admin}}}}",
			[]string{`{"role":"user"}`, "{}"},
			[]string{`{"role":"admin"}`},
		},
		{"items", "{type: array, items: {not: {type: string}}}", []string{"[1]", "[]"}, []string{`[1,"a"]`}},
		{"double_not", "{not: {not: {type: string}}}", []string{`"x"`}, []string{"1"}},
		{"any_of", "{not: {anyOf: [{type: string}, {type: integer}]}}", []string{"1.5"}, []string{"1", `"a"`}},
		{
			"all_of", "{allOf: [{not: {const: 1}}, {not: {const: 2}}], not: {const: 3}}",
			[]string{"4"},
			[]string{"1", "2", "3"},
		},
		{
			"one_of", "{type: object, oneOf: [{required: [a], not: {required: [b]}}, {required: [b]}]}",
			[]string{`{"a":1}`, `{"a":1,"b":1}`, `{"b":1}`},
			[]string{"{}"},
		},
		{"empty", "{not: {}}", nil, []string{"1", "{}"}},
		// Rules which aren't validated must not reject valid values.
		{"if", "{not: {if: {type: string}, then: {minLength: 9}}}", []string{`"a"`}, nil},
		{"contains", "{not: {type: array, contains: {type: string}}}", []string{"[1]"}, nil},
		{"property_names", "{not: {propertyNames: {maxLength: 1}}}", []string{`{"aaa":1}`}, nil},
		{"nested_contains", "{not: {properties: {a: {contains: {type: string}}}}}", []string{`{"a":[1]}`}, nil},
		{"untyped_items", "{not: {items: {const: 1}}}", []string{"[2]"}, nil},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newUpstreamClient(t, "{}", `
  paths:
    /x: {post: {requestBody: {content: {application/json: {schema: `+tc.schema+`}}}}}
`, "{}")

			for _, body := range tc.valid {
				writer := serveRegression(client, http.MethodPost, "/x", body)
				require.Equal(t, http.StatusOK, writer.Code, "%s: %s", body, writer.Body)
			}

			for _, body := range tc.invalid {
				writer := serveRegression(client, http.MethodPost, "/x", body)
				require.Equal(t, http.StatusBadRequest, writer.Code, "%s: %s", body, writer.Body)
			}
		})
	}
}

func TestNotSchema_Recursive(t *testing.T) {
	client, _ := newUpstreamClient(t, "{}", `
  paths:
    /x: {post: {requestBody: {content: {application/json: {schema: {not: {$ref: "#/components/schemas/Tree"}}}}}}}
  components:
    schemas:
      Tree:
        type: object
        required: [name]
        properties: {children: {type: array, items: {$ref: "#/components/schemas/Tree"}}}
`, "{}")

	writer := serveRegression(client, http.MethodPost, "/x", `{"name":"a","children":[{"name":"b"}]}`)
	require.Equal(t, http.StatusBadRequest, writer.Code, writer.Body.String())

	writer = serveRegression(client, http.MethodPost, "/x", `{"name":"a","children":[{}]}`)
	require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
}

func TestNotSchema_Parameter(t *testing.T) {
	client, _ := newUpstreamClient(t, "{}", `
  paths:
    /x/{id}:
      get:
        parameters:
          - {name: id, in: path, required: true, schema: {type: string, not: {enum: [me]}}}
          - {name: q, in: query, schema: {type: integer, not: {const: 0}}}
          - {name: X-H, in: header, schema: {type: string, not: {pattern: "^a"}}}
`, "{}")

	for target, status := range map[string]int{
		"/x/1?q=1": http.StatusOK,
		"/x/me":    http.StatusBadRequest,
		"/x/1?q=0": http.StatusBadRequest,
	} {
		writer := serveRegression(client, http.MethodGet, target, "")
		require.Equal(t, status, writer.Code, "%s: %s", target, writer.Body)
	}

	for header, status := range map[string]int{"b": http.StatusOK, "ab": http.StatusBadRequest} {
		request := httptest.NewRequest(http.MethodGet, "/x/1", strings.NewReader(""))
		request.Header.Set("X-H", header)

		writer := httptest.NewRecorder()
		client.ServeHTTP(writer, request)
		require.Equal(t, status, writer.Code, "%s: %s", header, writer.Body)
	}
}
