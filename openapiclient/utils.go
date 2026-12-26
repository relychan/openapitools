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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/hasura/goenvconf"
	"github.com/hasura/gotel"
	highv3 "github.com/pb33f/libopenapi/datamodel/high/v3"
	"github.com/relychan/goutils/httperror"
	"github.com/relychan/goutils/httpheader"
	"github.com/relychan/openapitools/oasvalidator"
	"github.com/relychan/openapitools/oasvalidator/contentdecoder"
	"github.com/relychan/openapitools/oasvalidator/contentencoder"
	"github.com/relychan/openapitools/openapiclient/handler/proxyhandler"
	"github.com/relychan/openapitools/openapiclient/internal"
)

func writeErrorResponse(ctx context.Context, writer http.ResponseWriter, status int, err error) {
	if isResponseWritten(writer) {
		// The response was already (partially) written. Do not write again.
		gotel.GetLogger(ctx).ErrorContext(
			ctx,
			"failed to proxy the request after the response was written",
			slog.String("error", err.Error()),
		)

		return
	}

	if status < 100 || status > 999 {
		status = http.StatusInternalServerError
	}

	body, encodeErr := json.Marshal(err)
	if encodeErr != nil {
		status = http.StatusInternalServerError

		body = []byte(fallbackErrorResponseBody)

		gotel.GetLogger(ctx).ErrorContext(
			ctx,
			"failed to encode the error response",
			slog.String("error", encodeErr.Error()),
		)
	}

	writer.Header()[httpheader.ContentType] = []string{httpheader.ContentTypeJSON}
	writer.WriteHeader(status)

	_, _ = writer.Write(append(body, '\n'))
}

// setNoSniffHeader prevents browsers from guessing the content type of the response,
// so that a response which is not HTML is never rendered as HTML.
func setNoSniffHeader(writer http.ResponseWriter) {
	writer.Header().Set("X-Content-Type-Options", "nosniff")
}

// writeRouteErrorResponse writes the error of a request without any matching route.
func (pc *ProxyClient) writeRouteErrorResponse(
	ctx context.Context,
	writer http.ResponseWriter,
	request *proxyhandler.Request,
	err *httperror.HTTPError,
) {
	if err.Status == http.StatusMethodNotAllowed {
		requestPath := request.Path()

		if pc.settings != nil {
			requestPath, _ = trimBasePath(requestPath, pc.settings.BasePath)
		}

		// RFC 9110 requires the Allow header in 405 responses.
		writer.Header().Set("Allow", strings.Join(pc.node.AllowedMethods(requestPath), ", "))
	}

	writeErrorResponse(ctx, writer, err.Status, err)
}

const fallbackErrorResponseBody = `{"title":"Internal Server Error","status":500,"detail":"failed to encode the error response"}`

func isResponseWritten(writer http.ResponseWriter) bool {
	if tw, ok := writer.(headerTrackingResponseWriter); ok && tw.HeaderWritten() {
		return true
	}

	tw, ok := writer.(tracingResponseWriter)

	return ok && tw.BytesWritten() > 0
}

// parse server url from static string or environment variables.
func parseServerURL(server *highv3.Server, getEnv goenvconf.GetEnvFunc) (string, error) {
	serverURL, err := oasvalidator.ReplaceURLTemplate(server.URL, func(s string) (string, error) {
		var variable *highv3.ServerVariable

		envVar := goenvconf.NewEnvStringVariable(s)

		if server.Variables != nil {
			variable, _ = server.Variables.Get(*envVar.Variable)
			if variable != nil {
				envVar.Value = &variable.Default
			}
		}

		part, err := envVar.GetCustom(getEnv)
		if err != nil {
			return "", err
		}

		if variable != nil && len(variable.Enum) > 0 && !slices.Contains(variable.Enum, part) {
			return "", goenvconf.NewParseEnvFailedError(fmt.Sprintf(
				"value of environment variable %s must be in %v, got %q",
				*envVar.Variable,
				variable.Enum,
				part),
				"")
		}

		return part, nil
	})
	if err != nil {
		return "", err
	}

	return serverURL, nil
}

func (pc *ProxyClient) parseHTTPRequestBody(
	route *internal.Route,
	writer http.ResponseWriter,
	request *http.Request,
) (any, *httperror.HTTPError) {
	if request.Body == nil || request.Body == http.NoBody {
		if !route.IsRequestBodyRequired() {
			return nil, nil
		}

		err := newRequestBodyRequiredError(request.URL.Path)

		writeErrorResponse(request.Context(), writer, err.Status, err)

		return nil, err
	}

	originalContentType := httpheader.GetHeaderValue(request.Header, httpheader.ContentType)
	if canHTTPMethodHaveBody(request.Method) && !httpheader.IsContentTypeJSON(originalContentType) {
		err := newUnsupportedContentTypeError(request.URL.Path, originalContentType)

		writeErrorResponse(request.Context(), writer, err.Status, err)

		return nil, err
	}

	body, err := pc.readRequestBody(route, request)
	if err != nil {
		respErr := newRequestBodyError(request.URL.Path, err)

		writeErrorResponse(request.Context(), writer, respErr.Status, respErr)

		return nil, respErr
	}

	return body, nil
}

// limitRequestBody makes reads of the request body fail if it is larger than the configured size.
func (pc *ProxyClient) limitRequestBody(writer http.ResponseWriter, request *http.Request) {
	limit := pc.maxRequestBodySize()
	if limit > 0 && request.Body != nil && request.Body != http.NoBody {
		request.Body = http.MaxBytesReader(writer, request.Body, limit)
	}
}

// maxRequestBodySize returns the maximum size of request bodies. It is unlimited if the value is not positive.
func (pc *ProxyClient) maxRequestBodySize() int64 {
	if pc.settings == nil {
		return 0
	}

	return pc.settings.MaxRequestBodySize
}

func (pc *ProxyClient) readRequestBody(route *internal.Route, request *http.Request) (any, error) {
	limit := pc.maxRequestBodySize()
	if limit > 0 && request.ContentLength > limit {
		return nil, &http.MaxBytesError{Limit: limit}
	}

	if !pc.canForwardRequestBody(route) {
		return contentdecoder.DecodeExactJSON(request.Body)
	}

	// The length is unknown. Read the body, up to the limit, before sending it to the remote server.
	// If an oversized body were aborted while streaming, the HTTP client would record it as a failure
	// of the remote server, so clients could open the circuit breaker of a healthy server.
	if limit > 0 && request.ContentLength < 0 {
		rawBody, err := io.ReadAll(request.Body)
		if err != nil || len(rawBody) == 0 {
			return nil, err
		}

		return bytes.NewReader(rawBody), nil
	}

	return newForwardedBody(request.Body)
}

// newForwardedBody returns nil if the body is empty, e.g. a chunked request without data,
// so it is handled as an absent body.
func newForwardedBody(requestBody io.Reader) (any, error) {
	reader, err := contentencoder.NewBodyReader(requestBody)
	if err != nil {
		return nil, err
	}

	buffer, ok := reader.(*bytes.Reader)
	if ok && buffer.Len() == 0 {
		return nil, nil
	}

	return reader, nil
}

// canForwardRequestBody checks if the request body can be streamed to the remote server without decoding,
// because there is nothing to validate or transform.
func (pc *ProxyClient) canForwardRequestBody(route *internal.Route) bool {
	if pc.settings != nil && pc.settings.Strict {
		return false
	}

	requestBody := route.Method.Operation.RequestBody
	if requestBody != nil && requestBody.Content != nil && requestBody.Content.Schema != nil {
		return false
	}

	forwarder, ok := route.Method.Handler.(proxyhandler.RequestBodyForwarder)

	return ok && forwarder.CanForwardJSONBody()
}

func newRequestBodyError(urlPath string, err error) *httperror.HTTPError {
	maxBytesErr, ok := errors.AsType[*http.MaxBytesError](err)
	if ok {
		return newRequestBodyTooLargeError(urlPath, maxBytesErr.Limit)
	}

	respErr := httperror.NewBadRequestError(httperror.ValidationError{
		Detail: err.Error(),
		Code:   oasvalidator.ErrCodeRequestBodyError,
	})
	respErr.Detail = "failed to decode request"

	return respErr
}

func newRequestBodyTooLargeError(urlPath string, limit int64) *httperror.HTTPError {
	err := httperror.NewHTTPError(
		http.StatusRequestEntityTooLarge,
		fmt.Sprintf("The request body must not exceed %d bytes", limit),
	)
	err.Code = "413-01"
	err.Instance = urlPath

	return err
}

func newRequestBodyRequiredError(urlPath string) *httperror.HTTPError {
	err := httperror.NewBadRequestError(httperror.ValidationError{
		Code:     oasvalidator.ErrCodeRequestBodyError,
		Detail:   "request body is required",
		Location: "body",
	})
	err.Detail = "request body is required"
	err.Instance = urlPath

	return err
}

func newUnsupportedContentTypeError(
	urlPath string,
	contentType string,
) *httperror.HTTPError {
	statusCode := http.StatusUnsupportedMediaType
	err := httperror.NewHTTPError(
		statusCode,
		"Unsupported Content-Type "+contentType+". Expected application/json only.",
	)
	err.Code = "415-01"
	err.Instance = urlPath

	return err
}

func canHTTPMethodHaveBody(method string) bool {
	return method != http.MethodGet &&
		method != http.MethodDelete &&
		method != http.MethodConnect &&
		method != http.MethodOptions &&
		method != http.MethodHead
}
