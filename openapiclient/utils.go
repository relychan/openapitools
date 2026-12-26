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
	"fmt"
	"html"
	"net/http"
	"slices"

	"github.com/hasura/goenvconf"
	highv3 "github.com/pb33f/libopenapi/datamodel/high/v3"
	"github.com/relychan/goutils/httperror"
	"github.com/relychan/goutils/httpheader"
	"github.com/relychan/openapitools/oasvalidator"
	"github.com/relychan/openapitools/oasvalidator/contentdecoder"
	"github.com/relychan/openapitools/oasvalidator/contentencoder"
	"github.com/relychan/openapitools/openapiclient/handler/proxyhandler"
	"github.com/relychan/openapitools/openapiclient/internal"
)

func writeErrorResponse(writer http.ResponseWriter, status int, err error) {
	tracingWriter, ok := writer.(tracingResponseWriter)
	if ok && tracingWriter.BytesWritten() > 0 {
		// The writer were already written. Do not write again.
		return
	}

	writer.Header()[httpheader.ContentType] = []string{httpheader.ContentTypeJSON}
	writer.WriteHeader(status)

	writeErr := json.NewEncoder(writer).Encode(err)
	if writeErr == nil {
		return
	}

	if ok && tracingWriter.BytesWritten() > 0 {
		// The writer were already written. Do not write again.
		return
	}

	_, _ = fmt.Fprintf(
		writer,
		`{"title":"Internal Server Error","detail":"%s"}`,
		html.EscapeString(writeErr.Error()),
	)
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

		err := httperror.NewBadRequestError()
		err.Detail = "request body is required"

		writeErrorResponse(writer, err.Status, err)

		return nil, err
	}

	originalContentType := httpheader.GetHeaderValue(request.Header, httpheader.ContentType)
	if canHTTPMethodHaveBody(request.Method) && !httpheader.IsContentTypeJSON(originalContentType) {
		err := newUnsupportedContentTypeError(request.URL.Path, originalContentType)

		writeErrorResponse(writer, err.Status, err)

		return nil, err
	}

	var (
		body any
		err  error
	)

	if pc.canForwardRequestBody(route) {
		body, err = contentencoder.NewBodyReader(request.Body)
	} else {
		body, err = contentdecoder.DecodeExactJSON(request.Body)
	}

	if err != nil {
		respErr := httperror.NewBadRequestError(httperror.ValidationError{
			Detail: err.Error(),
			Code:   oasvalidator.ErrCodeRequestBodyError,
		})
		respErr.Detail = "failed to decode request"

		writeErrorResponse(writer, respErr.Status, respErr)

		return nil, respErr
	}

	return body, nil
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
