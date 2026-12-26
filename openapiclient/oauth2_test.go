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
	"encoding/base64"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func newTokenHandler(count *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		count.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"secret-token","token_type":"Bearer","expires_in":3600}`))
	}
}

func oauth2Spec(tokenURL string, location string) string {
	return `
  paths: {/x: {get: {security: [{oauth: []}]}}}
  components:
    securitySchemes:
      oauth:
        type: oauth2
` + location + `
        flows:
          clientCredentials:
            tokenUrl: ` + tokenURL + `
            scopes: {}
            x-rely-security-credentials: {clientId: {value: id}, clientSecret: {value: secret}}
`
}

// Token requests must trust the certificate authority in settings.http.tls.
func TestOAuth2TokenRequest_TLS(t *testing.T) {
	var count atomic.Int32

	tokenServer := httptest.NewTLSServer(newTokenHandler(&count))
	defer tokenServer.Close()

	caPem := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: tokenServer.Certificate().Raw,
	}))

	client, received := newUpstreamClient(
		t,
		"{http: {tls: {rootCAPem: [{value: "+caPem+"}]}}}",
		oauth2Spec(tokenServer.URL+"/token", ""),
		"{}",
	)

	for range 2 {
		writer := serveRegression(client, http.MethodGet, "/x", "")
		require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
		require.Equal(t, "Bearer secret-token", received.Header.Get("Authorization"))
	}

	require.Equal(t, int32(1), count.Load())
}

// roundTripFunc sends every request to a function, the same as a transport with a custom proxy.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (rt roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return rt(req)
}

func TestOAuth2TokenRequest_ClientOption(t *testing.T) {
	var count, transportCount atomic.Int32

	tokenServer := httptest.NewServer(newTokenHandler(&count))
	defer tokenServer.Close()

	client, received := newUpstreamClientWithOptions(
		t, "{}", oauth2Spec(tokenServer.URL+"/token", ""), "{}",
		WithHTTPClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			transportCount.Add(1)

			return http.DefaultTransport.RoundTrip(req)
		})}),
	)

	writer := serveRegression(client, http.MethodGet, "/x", "")
	require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
	require.Equal(t, "Bearer secret-token", received.Header.Get("Authorization"))
	require.Equal(t, int32(1), count.Load())
	// the token request and the upstream request
	require.Equal(t, int32(2), transportCount.Load())
}

func TestOAuth2TokenLocation(t *testing.T) {
	var count atomic.Int32

	tokenServer := httptest.NewServer(newTokenHandler(&count))
	defer tokenServer.Close()

	for i, tc := range []struct {
		location string
		uri      string
		header   string
		value    string
	}{
		{"", "/x", "Authorization", "Bearer secret-token"},
		{"        in: header\n        name: X-Token", "/x", "X-Token", "Bearer secret-token"},
		{"        name: X-Token\n        scheme: Token", "/x", "X-Token", "Token secret-token"},
		{"        in: query\n        name: access_token", "/x?access_token=secret-token", "Authorization", ""},
		{"        in: cookie\n        name: session", "/x", "Cookie", "session=secret-token"},
	} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			client, received := newUpstreamClient(t, "{}", oauth2Spec(tokenServer.URL, tc.location), "{}")

			writer := serveRegression(client, http.MethodGet, "/x", "")
			require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
			require.Equal(t, tc.uri, received.URI)
			require.Equal(t, tc.value, received.Header.Get(tc.header))
		})
	}
}
