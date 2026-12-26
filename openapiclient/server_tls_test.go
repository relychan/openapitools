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
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/pb33f/go-yaml"
	"github.com/relychan/openapitools/oaschema"
	"github.com/stretchr/testify/require"
)

func newTLSUpstream(t *testing.T, config *tls.Config) (*httptest.Server, string) {
	t.Helper()

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Client-Certs", string(rune('0'+len(r.TLS.PeerCertificates))))
		_, _ = w.Write([]byte("{}"))
	}))
	server.TLS = config
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)

	return server, encodePEM("CERTIFICATE", server.Certificate().Raw)
}

func encodePEM(blockType string, content []byte) string {
	return base64.StdEncoding.EncodeToString(
		pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: content}),
	)
}

func newServerTLSClient(
	t *testing.T,
	settings string,
	servers string,
	options ...ClientOption,
) (*ProxyClient, error) {
	t.Helper()

	var definition oaschema.OpenAPIResourceDefinition

	require.NoError(t, yaml.Unmarshal([]byte("settings: "+settings+`
spec:
  openapi: 3.1.0
  info: {title: test, version: "1"}
  servers: [`+servers+`]
  paths: {/x: {get: {}}}
`), &definition))

	client, err := NewProxyClient(t.Context(), &definition, options...)
	if err == nil {
		t.Cleanup(func() { _ = client.Close() })
	}

	return client, err
}

func TestServerTLS(t *testing.T) {
	upstream, ca := newTLSUpstream(t, nil)

	const (
		insecure = "{http: {tls: {insecureSkipVerify: {value: true}}}}"
		empty    = "{}"
	)

	trusted := "{url: '" + upstream.URL + "', x-rely-server-tls: {rootCAPem: [{value: " + ca + "}]}}"

	for _, tc := range []struct {
		name     string
		settings string
		server   string
		ok       bool
	}{
		{"no_config", empty, "{url: '" + upstream.URL + "'}", false},
		{"null", empty, "{url: '" + upstream.URL + "', x-rely-server-tls: null}", false},
		{"null_inherits_settings", insecure, "{url: '" + upstream.URL + "', x-rely-server-tls: null}", true},
		{"trusted_ca", empty, trusted, true},
		{"wrong_server_name", empty, trusted[:len(trusted)-2] + ", serverName: {value: wrong.test}}}", false},
		// The TLS config of the server isn't merged with settings.
		{"replaces_settings", insecure, "{url: '" + upstream.URL + "', x-rely-server-tls: {minVersion: '1.2'}}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := newServerTLSClient(t, tc.settings, tc.server)
			require.NoError(t, err)

			writer := serveRegression(client, http.MethodGet, "/x", "")
			require.Equal(t, tc.ok, writer.Code == http.StatusOK, writer.Body.String())
		})
	}
}

func TestServerTLS_ClientCertificate(t *testing.T) {
	upstream, ca := newTLSUpstream(t, &tls.Config{ClientAuth: tls.RequireAnyClientCert}) //nolint:gosec

	key, err := x509.MarshalPKCS8PrivateKey(upstream.TLS.Certificates[0].PrivateKey)
	require.NoError(t, err)

	client, err := newServerTLSClient(t, "{}", "{url: '"+upstream.URL+"', x-rely-server-tls: {rootCAPem: [{value: "+ca+
		"}], certificates: [{certPem: {value: "+ca+"}, keyPem: {value: "+encodePEM("PRIVATE KEY", key)+"}}]}}")
	require.NoError(t, err)

	response, _, err := client.Execute(t.Context(), http.MethodGet, "/x", nil, nil)
	require.NoError(t, err)
	require.Equal(t, "1", response.Header.Get("X-Client-Certs"))
	require.Equal(t, 2, response.ProtoMajor)
}

// The TLS config applies to its server only.
func TestServerTLS_MultipleServers(t *testing.T) {
	upstream, ca := newTLSUpstream(t, nil)

	client, err := newServerTLSClient(t, "{}", "{url: '"+upstream.URL+"', x-rely-server-tls: {rootCAPem: [{value: "+ca+
		"}]}}, {url: '"+upstream.URL+"'}")
	require.NoError(t, err)

	statuses := map[bool]int{}

	for range 4 {
		writer := serveRegression(client, http.MethodGet, "/x", "")
		statuses[writer.Code == http.StatusOK]++
	}

	require.Equal(t, map[bool]int{true: 2, false: 2}, statuses)
}

func TestServerTLS_CustomHTTPClient(t *testing.T) {
	upstream, ca := newTLSUpstream(t, nil)
	server := "{url: '" + upstream.URL + "', x-rely-server-tls: {rootCAPem: [{value: " + ca + "}]}}"

	var dialCount atomic.Int32

	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialCount.Add(1)

			return new(net.Dialer).DialContext(ctx, network, addr)
		},
	}

	client, err := newServerTLSClient(t, "{}", server, WithHTTPClient(&http.Client{Transport: transport}))
	require.NoError(t, err)

	writer := serveRegression(client, http.MethodGet, "/x", "")
	require.Equal(t, http.StatusOK, writer.Code, writer.Body.String())
	require.Equal(t, int32(1), dialCount.Load())
	// The transport of the caller must not be modified.
	require.Nil(t, transport.TLSClientConfig)

	client, err = newServerTLSClient(t, "{}", server, WithHTTPClient(&http.Client{}))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, serveRegression(client, http.MethodGet, "/x", "").Code)

	_, err = newServerTLSClient(t, "{}", server, WithHTTPClient(&http.Client{
		Transport: roundTripFunc(http.DefaultTransport.RoundTrip),
	}))
	require.ErrorIs(t, err, ErrServerTLSUnsupported)
}

func TestServerTLS_Invalid(t *testing.T) {
	for name, config := range map[string]string{
		"type":        "abc",
		"version":     "{minVersion: '9'}",
		"certificate": "{rootCAPem: [{value: abc}]}",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := newServerTLSClient(t, "{}", "{url: 'https://localhost', x-rely-server-tls: "+config+"}")
			require.ErrorContains(t, err, "x-rely-server-tls")
			require.ErrorContains(t, err, "https://localhost")
		})
	}
}
