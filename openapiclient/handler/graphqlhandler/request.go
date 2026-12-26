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

package graphqlhandler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/relychan/gohttpc"
	"github.com/relychan/goutils"
	"github.com/relychan/goutils/httperror"
	"github.com/relychan/goutils/httpheader"
	"github.com/relychan/openapitools/oasvalidator"
	"github.com/relychan/openapitools/oasvalidator/contentencoder"
	"github.com/relychan/openapitools/openapiclient/handler/proxyhandler"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const acceptContentTypes = httpheader.ContentTypeJSON + ", application/graphql-response+json"

// handleRequest sets OpenTelemetry span attributes, prepares and executes the HTTP request,
// and validates the upstream response status and body before returning.
func (ge *GraphQLHandler) handleRequest(
	ctx context.Context,
	request *proxyhandler.Request,
	graphqlPayload *GraphQLRequestBody,
	options *proxyhandler.ProxyHandleOptions,
) (*http.Response, error) {
	span := trace.SpanFromContext(ctx)

	span.SetAttributes(
		attribute.String("graphql.operation.name", ge.operationName),
		attribute.String("graphql.operation.type", string(ge.operation)),
		attribute.String("graphql.query", ge.query),
	)

	req, err := ge.prepareRequest(ctx, request, graphqlPayload, options)
	if err != nil {
		ge.printLog(
			ctx,
			request,
			graphqlPayload,
			nil,
			nil,
			err,
		)

		return nil, err
	}

	resp, err := req.Execute(ctx)
	if err != nil {
		ge.printLog(
			ctx,
			request,
			graphqlPayload,
			resp,
			nil,
			err,
		)

		return resp, err
	}

	span.SetAttributes(attribute.Int("http.response.original_status", resp.StatusCode))

	if resp.StatusCode >= http.StatusBadRequest {
		var detail string

		if resp.Body != nil && resp.Body != http.NoBody {
			msgBytes, err := io.ReadAll(resp.Body)

			goutils.CatchWarnErrorFunc(resp.Body.Close)

			if err != nil {
				detail = err.Error()
			} else {
				detail = string(msgBytes)
			}
		}

		err := httperror.NewHTTPError(resp.StatusCode, detail)

		ge.printLog(
			ctx,
			request,
			graphqlPayload,
			resp,
			nil,
			err,
		)

		return resp, err
	}

	if resp.Body == nil || resp.Body == http.NoBody {
		errorDetail := httperror.ValidationError{
			Detail: "graphql response must be a valid JSON object",
			Code:   oasvalidator.ErrCodeGraphQLResponseEmpty,
		}

		ge.printLog(
			ctx,
			request,
			graphqlPayload,
			resp,
			nil,
			&errorDetail,
		)

		respErr := httperror.NewServerError(errorDetail)
		respErr.Detail = "failed to encode graphql response"

		return resp, respErr
	}

	return resp, nil
}

// prepareRequest evaluates custom headers and variables, sets the Accept header,
// and delegates to prepareRequestPOST or prepareRequestGET based on the configured method.
func (ge *GraphQLHandler) prepareRequest(
	ctx context.Context,
	request *proxyhandler.Request,
	graphqlPayload *GraphQLRequestBody,
	options *proxyhandler.ProxyHandleOptions,
) (*gohttpc.RequestWithClient, error) {
	rawRequestData := request.ToMap()

	variables, err := ge.resolveRequestVariables(request, rawRequestData)
	if err != nil {
		ge.printLog(
			ctx,
			request,
			graphqlPayload,
			nil,
			nil,
			err,
		)

		return nil, err
	}

	graphqlPayload.Variables = variables

	graphqlPayload.Extensions, err = ge.resolveRequestExtensions(rawRequestData)
	if err != nil {
		ge.printLog(
			ctx,
			request,
			graphqlPayload,
			nil,
			nil,
			err,
		)

		return nil, err
	}

	req := options.NewRequest(ge.method, ge.url)
	reqHeader := req.Header()

	for key, header := range ge.headers {
		value, err := header.EvaluateString(rawRequestData)
		if err != nil {
			respErr := httperror.NewBadRequestError(httperror.ValidationError{
				Detail:  err.Error(),
				Pointer: "/headers/" + key,
			})
			respErr.Detail = "failed to evaluate header"

			ge.printLog(
				ctx,
				request,
				graphqlPayload,
				nil,
				nil,
				err,
			)

			return nil, respErr
		}

		if value != nil && *value != "" {
			reqHeader.Set(key, *value)
		}
	}

	reqHeader[httpheader.Accept] = []string{acceptContentTypes}

	if ge.method == http.MethodPost {
		reqHeader[httpheader.ContentType] = []string{httpheader.ContentTypeJSON}

		return ge.prepareRequestPOST(ctx, request, req, graphqlPayload)
	}

	return ge.prepareRequestGET(ctx, request, req, graphqlPayload)
}

// prepareRequestGET encodes the GraphQL query, operationName, variables, and extensions
// as URL query parameters per the GraphQL-over-HTTP GET specification.
func (ge *GraphQLHandler) prepareRequestGET(
	ctx context.Context,
	request *proxyhandler.Request,
	req *gohttpc.RequestWithClient,
	graphqlPayload *GraphQLRequestBody,
) (*gohttpc.RequestWithClient, error) {
	reqURL, err := goutils.ParseRelativeURI(ge.url)
	if err != nil {
		respErr := httperror.NewServerError(httperror.ValidationError{
			Detail:  err.Error(),
			Pointer: "/url",
		})
		respErr.Detail = "failed to parse request URL"

		ge.printLog(
			ctx,
			request,
			graphqlPayload,
			nil,
			nil,
			err,
		)

		return nil, respErr
	}

	// encode GraphQL request fields as URL queries for HTTP GET requests
	queryValues := reqURL.Query()
	queryValues.Set("query", ge.query)

	if ge.operationName != "" {
		queryValues.Set("operationName", ge.operationName)
	}

	// Each of the variables and extensions parameters, if used, MUST be encoded as a JSON string.
	if len(graphqlPayload.Variables) > 0 {
		jsonVariables, err := json.Marshal(graphqlPayload.Variables)
		if err != nil {
			respErr := httperror.NewServerError(httperror.ValidationError{
				Detail:  err.Error(),
				Pointer: "/variables",
			})
			respErr.Detail = "failed to encode request variables"

			ge.printLog(
				ctx,
				request,
				graphqlPayload,
				nil,
				nil,
				err,
			)

			return nil, respErr
		}

		queryValues.Set("variables", string(jsonVariables))
	}

	if len(graphqlPayload.Extensions) > 0 {
		jsonExtensions, err := json.Marshal(graphqlPayload.Extensions)
		if err != nil {
			respErr := httperror.NewServerError(httperror.ValidationError{
				Detail:  err.Error(),
				Pointer: "/extensions",
			})
			respErr.Detail = "failed to encode request extensions"

			ge.printLog(
				ctx,
				request,
				graphqlPayload,
				nil,
				nil,
				err,
			)

			return nil, respErr
		}

		queryValues.Set("extensions", string(jsonExtensions))
	}

	reqURL.RawQuery = queryValues.Encode()

	req.SetURL(reqURL.String())

	return req, nil
}

// prepareRequestPOST JSON-encodes the GraphQL payload (query, operationName, variables, extensions)
// and sets it as the request body.
func (ge *GraphQLHandler) prepareRequestPOST(
	ctx context.Context,
	request *proxyhandler.Request,
	req *gohttpc.RequestWithClient,
	graphqlPayload *GraphQLRequestBody,
) (*gohttpc.RequestWithClient, error) {
	graphqlPayload.Query = ge.query
	graphqlPayload.OperationName = ge.operationName

	reader, err := contentencoder.NewJSONReader(graphqlPayload)
	if err != nil {
		respErr := httperror.NewBadRequestError(httperror.ValidationError{
			Detail:  err.Error(),
			Pointer: "/body",
		})
		respErr.Detail = "failed to encode body"

		ge.printLog(
			ctx,
			request,
			graphqlPayload,
			nil,
			nil,
			err,
		)

		return nil, respErr
	}

	req.SetBody(reader)

	return req, nil
}

// resolveRequestVariables builds the GraphQL variables map by resolving each variable
// in priority order: proxy config mapping, request body (for "body"), path/query params,
// then the query string. String values are coerced to the declared GraphQL scalar type.
func (ge *GraphQLHandler) resolveRequestVariables(
	request *proxyhandler.Request,
	rawRequestData map[string]any,
) (map[string]any, error) {
	results := make(map[string]any)

	if len(ge.variableDefinitions) == 0 {
		return results, nil
	}

	urlParams := request.URLParams()
	queryParams := request.QueryParams()

	for _, varDef := range ge.variableDefinitions {
		// Resolve graphql variables. Variables are resolved in order:
		// - In proxy config.
		// - In request parameters, query and body.
		// - Default value in config.
		variable, ok := ge.variables[varDef.Variable]
		if ok {
			value, err := variable.Evaluate(rawRequestData)
			if err != nil {
				respErr := httperror.NewBadRequestError(httperror.ValidationError{
					Detail:  err.Error(),
					Pointer: "/variables/" + varDef.Variable,
				})
				respErr.Detail = "failed to select value of variable"

				return nil, respErr
			}

			if value != nil {
				typedValue, err := convertVariableTypeFromUnknownValue(varDef, value)
				if err != nil {
					respErr := httperror.NewBadRequestError(httperror.ValidationError{
						Detail:  err.Error(),
						Pointer: "/variables/" + varDef.Variable,
					})
					respErr.Detail = "failed to evaluate value of variable"

					return nil, respErr
				}

				results[varDef.Variable] = typedValue
			} else {
				results[varDef.Variable] = value
			}

			continue
		}

		if varDef.Variable == "body" {
			results[varDef.Variable] = request.Body()

			continue
		}

		param, ok := urlParams[varDef.Variable]
		if ok && param != "" {
			typedParam, err := convertVariableTypeFromUnknownValue(varDef, param)
			if err != nil {
				respErr := httperror.NewBadRequestError(httperror.ValidationError{
					Detail:  err.Error(),
					Pointer: "/variables/" + varDef.Variable,
				})
				respErr.Detail = "failed to evaluate the type of variable"

				return nil, respErr
			}

			results[varDef.Variable] = typedParam

			continue
		}

		queryValue, ok := queryParams[varDef.Variable]
		if ok {
			typedValue, err := convertVariableTypeFromParam(varDef, queryValue)
			if err != nil {
				respErr := httperror.NewBadRequestError(httperror.ValidationError{
					Detail:  err.Error(),
					Pointer: "/variables/" + varDef.Variable,
				})
				respErr.Detail = "failed to evaluate the type of variable"

				return nil, respErr
			}

			results[varDef.Variable] = typedValue
		}
	}

	return results, nil
}

// resolveRequestExtensions evaluates each configured extension entry against the request data
// and returns the resolved extensions map.
func (ge *GraphQLHandler) resolveRequestExtensions(
	rawRequestData map[string]any,
) (map[string]any, error) {
	results := make(map[string]any)

	for key, extension := range ge.extensions {
		value, err := extension.Evaluate(rawRequestData)
		if err != nil {
			respErr := httperror.NewBadRequestError(httperror.ValidationError{
				Detail:  err.Error(),
				Pointer: "/extensions/" + key,
			})
			respErr.Detail = "failed to select value of extension"

			return nil, respErr
		}

		results[key] = value
	}

	return results, nil
}
