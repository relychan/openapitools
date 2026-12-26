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

// Package openapiclient implements a client to proxy requests to external services.
package openapiclient

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/hasura/goenvconf"
	highv3 "github.com/pb33f/libopenapi/datamodel/high/v3"
	"github.com/relychan/gohttpc"
	"github.com/relychan/gohttpc/httpconfig"
	"github.com/relychan/gohttpc/loadbalancer"
	"github.com/relychan/gohttpc/loadbalancer/roundrobin"
	"github.com/relychan/openapitools/oaschema"
	"github.com/relychan/openapitools/openapiclient/handler/proxyhandler"
	"github.com/relychan/openapitools/openapiclient/internal"
)

// ProxyClient helps manage and execute REST and GraphQL APIs from the API document.
type ProxyClient struct {
	clientOptions

	lbClient       *loadbalancer.LoadBalancerClient
	node           *internal.Node
	settings       *oaschema.OpenAPIResourceSettings
	defaultHeaders map[string]string
	authenticators *proxyhandler.OpenAPIAuthenticator
}

// NewProxyClient creates a proxy client from the API document.
func NewProxyClient(
	ctx context.Context,
	metadata *oaschema.OpenAPIResourceDefinition,
	options ...ClientOption,
) (*ProxyClient, error) {
	if metadata == nil {
		return nil, ErrMetadataRequired
	}

	if metadata.Settings != nil && metadata.Settings.MaxRequestBodySize < 0 {
		return nil, ErrInvalidMaxRequestBodySize
	}

	client := &ProxyClient{
		defaultHeaders: map[string]string{},
		settings:       metadata.Settings,
	}

	err := client.init(ctx, metadata, options)
	if err != nil {
		return nil, err
	}

	return client, nil
}

// Settings returns the inner settings of the resource.
func (pc *ProxyClient) Settings() *oaschema.OpenAPIResourceSettings {
	return pc.settings
}

// Close method performs cleanup and closure activities on the client instance.
func (pc *ProxyClient) Close() error {
	var err error

	if pc.lbClient != nil {
		err = pc.lbClient.Close()
	}

	if pc.HTTPClient != nil {
		pc.HTTPClient.CloseIdleConnections()
	}

	return err
}

func (pc *ProxyClient) init(
	ctx context.Context,
	metadata *oaschema.OpenAPIResourceDefinition,
	clientOpts []ClientOption,
) error {
	spec, warnings, err := metadata.Build(ctx)
	if err != nil {
		return err
	}

	if len(warnings) > 0 {
		slog.WarnContext(ctx,
			"warnings happened when building metadata",
			slog.Any("warnings", warnings),
		)
	}

	err = pc.initOptions(clientOpts)
	if err != nil {
		return err
	}

	err = pc.initServers(spec)
	if err != nil {
		return err
	}

	err = pc.initDefaultHeaders()
	if err != nil {
		return err
	}

	getEnv := pc.GetEnvFunc()

	authOptions := pc.HTTPClientAuthenticatorOptions
	authOptions.GetEnv = getEnv

	// Token requests use the HTTP client of the API, so that its TLS and transport settings apply.
	if authOptions.HTTPClient == nil {
		authOptions.HTTPClient = pc.HTTPClient
	}

	pc.authenticators, err = proxyhandler.NewOpenAPIv3AuthenticatorWithOptions(
		spec,
		&authOptions,
	)
	if err != nil {
		return err
	}

	node, err := BuildMetadataTree(spec, getEnv)
	if err != nil {
		return err
	}

	pc.node = node

	return nil
}

func (pc *ProxyClient) initDefaultHeaders() error {
	if pc.settings == nil {
		return nil
	}

	getEnv := pc.GetEnvFunc()

	for key, envValue := range pc.settings.Headers {
		value, err := envValue.GetCustom(getEnv)
		if err != nil {
			return fmt.Errorf("failed to load header %s: %w", key, err)
		}

		if value != "" {
			pc.defaultHeaders[key] = value
		}
	}

	return nil
}

func (pc *ProxyClient) initServers(spec *highv3.Document) error {
	if len(spec.Servers) == 0 {
		return ErrServerURLRequired
	}

	var (
		err                error
		healthCheckBuilder *loadbalancer.HTTPHealthCheckPolicyBuilder
	)

	if pc.settings != nil &&
		pc.settings.HealthCheck != nil &&
		pc.settings.HealthCheck.HTTP != nil {
		healthCheckBuilder, err = pc.settings.HealthCheck.HTTP.ToPolicyBuilder()
		if err != nil {
			return err
		}
	} else {
		healthCheckBuilder = loadbalancer.NewHTTPHealthCheckPolicyBuilder()
	}

	hosts := make([]*loadbalancer.Host, 0, len(spec.Servers))

	for _, server := range spec.Servers {
		host, err := pc.initServer(server, healthCheckBuilder)
		if err != nil {
			return err
		}

		if host != nil {
			hosts = append(hosts, host)
		}
	}

	if len(hosts) == 0 {
		return ErrNoAvailableServer
	}

	wrr, err := roundrobin.NewWeightedRoundRobin(hosts)
	if err != nil {
		return err
	}

	pc.lbClient = loadbalancer.NewLoadBalancerClientWithOptions(wrr, pc.clientOptions)

	return nil
}

func (pc *ProxyClient) initServer(
	server *highv3.Server,
	healthCheckBuilder *loadbalancer.HTTPHealthCheckPolicyBuilder,
) (*loadbalancer.Host, error) {
	getEnv := pc.GetEnvFunc()

	serverURL, err := parseServerURL(server, getEnv)
	if err != nil {
		return nil, err
	}

	if serverURL == "" {
		return nil, nil
	}

	httpClient, err := pc.newServerHTTPClient(server)
	if err != nil {
		return nil, fmt.Errorf("server %s: %w", serverURL, err)
	}

	host, err := loadbalancer.NewHost(
		httpClient,
		serverURL,
		loadbalancer.WithHTTPHealthCheckPolicyBuilder(healthCheckBuilder),
	)
	if err != nil {
		return nil, err
	}

	if server.Name != "" {
		host.SetName(server.Name)
	}

	rawWeight, exist := server.Extensions.Get(oaschema.XRelyServerWeight)
	if exist && rawWeight != nil {
		var weight int32

		err := rawWeight.Decode(&weight)
		if err != nil {
			return nil, fmt.Errorf("failed to decode weight from server: %w", err)
		}

		if weight > 1 {
			host.SetWeight(weight)
		}
	}

	rawHeaders, exist := server.Extensions.Get(oaschema.XRelyServerHeaders)
	if exist && rawHeaders != nil {
		headerEnvs := map[string]goenvconf.EnvString{}

		err := rawHeaders.Decode(&headerEnvs)
		if err != nil {
			return nil, fmt.Errorf("failed to decode headers from server: %w", err)
		}

		if len(headerEnvs) > 0 {
			headers := make(map[string]string)

			for key, header := range headerEnvs {
				value, err := header.GetCustom(getEnv)
				if err != nil {
					return nil, fmt.Errorf("failed to get header %s: %w", key, err)
				}

				if value != "" {
					headers[key] = value
				}
			}

			host.SetHeaders(headers)
		}
	}

	return host, nil
}

func (pc *ProxyClient) initOptions(options []ClientOption) error {
	var httpConfig *httpconfig.HTTPClientConfig

	if pc.settings != nil && pc.settings.HTTP != nil {
		httpConfig = pc.settings.HTTP
	}

	// Resolve the GetEnv function from client options first so that it is applied
	// when loading the HTTP settings (e.g. authentication credentials from environment variables).
	probeOptions := clientOptions{
		ClientOptions: gohttpc.NewClientOptions(),
	}

	applyClientOptions(&probeOptions, options)

	var baseOptions []gohttpc.ClientOption

	if probeOptions.ClientOptions != nil && probeOptions.GetEnv != nil {
		baseOptions = append(baseOptions, gohttpc.WithGetEnvFunc(probeOptions.GetEnv))
	}

	baseClientOptions, err := httpconfig.NewClientOptionsFromConfig(httpConfig, baseOptions...)
	if err != nil {
		return err
	}

	clientOpts := clientOptions{
		ClientOptions: baseClientOptions,
	}

	// Client options take precedence over the HTTP settings.
	applyClientOptions(&clientOpts, options)

	if clientOpts.HTTPClient == nil {
		clientOpts.HTTPClient, err = httpconfig.NewHTTPClientFromConfig(
			&httpconfig.HTTPClientConfig{},
			clientOpts.ClientOptions,
		)
		if err != nil {
			return err
		}
	}

	pc.clientOptions = clientOpts

	return nil
}

func applyClientOptions(clientOpts *clientOptions, options []ClientOption) {
	for _, opt := range options {
		if opt == nil {
			continue
		}

		opt(clientOpts)
	}
}
