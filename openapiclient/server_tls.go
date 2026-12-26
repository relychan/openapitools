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
	"fmt"
	"net/http"

	highv3 "github.com/pb33f/libopenapi/datamodel/high/v3"
	"github.com/relychan/gohttpc"
	"github.com/relychan/gohttpc/httpconfig"
	"github.com/relychan/goutils"
	"github.com/relychan/openapitools/oaschema"
)

// newServerHTTPClient returns the HTTP client of the server. If the server has a TLS config,
// it is a copy of the shared client whose TLS settings are replaced. Settings are not merged,
// so that the server never inherits certificates or insecureSkipVerify unexpectedly.
func (pc *ProxyClient) newServerHTTPClient(server *highv3.Server) (*http.Client, error) {
	rawTLS, exist := server.Extensions.Get(oaschema.XRelyServerTLS)
	if !exist || rawTLS == nil || rawTLS.Tag == goutils.YAMLNullTag {
		return pc.HTTPClient, nil
	}

	var config httpconfig.TLSConfig

	err := rawTLS.Decode(&config)
	if err != nil {
		return nil, fmt.Errorf("failed to decode %s from server: %w", oaschema.XRelyServerTLS, err)
	}

	transport, err := cloneHTTPTransport(pc.HTTPClient)
	if err != nil {
		return nil, err
	}

	tlsClient, err := httpconfig.NewHTTPClientFromConfig(
		&httpconfig.HTTPClientConfig{TLS: &config},
		gohttpc.NewClientOptions(),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to load %s: %w", oaschema.XRelyServerTLS, err)
	}

	tlsTransport, ok := tlsClient.Transport.(*http.Transport)
	if !ok {
		return nil, ErrServerTLSUnsupported
	}

	transport.TLSClientConfig = tlsTransport.TLSClientConfig
	// Custom TLS dialers ignore the TLS config.
	transport.DialTLSContext = nil
	transport.DialTLS = nil //nolint:staticcheck

	client := *pc.HTTPClient
	client.Transport = transport

	return &client, nil
}

// cloneHTTPTransport copies the transport of the client to keep its proxy, dialer and connection settings.
func cloneHTTPTransport(client *http.Client) (*http.Transport, error) {
	roundTripper := client.Transport
	if roundTripper == nil {
		roundTripper = http.DefaultTransport
	}

	transport, ok := roundTripper.(*http.Transport)
	if !ok {
		return nil, ErrServerTLSUnsupported
	}

	return transport.Clone(), nil
}
