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

package resthandler

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"strings"

	"github.com/pb33f/libopenapi/datamodel/high/base"
	highv3 "github.com/pb33f/libopenapi/datamodel/high/v3"
	"github.com/relychan/gohttpc"
	"github.com/relychan/goutils"
	"github.com/relychan/goutils/httperror"
	"github.com/relychan/goutils/httpheader"
	"github.com/relychan/openapitools/oaschema"
	"github.com/relychan/openapitools/oasvalidator"
	"github.com/relychan/openapitools/oasvalidator/contentencoder"
	"github.com/relychan/openapitools/oasvalidator/parameter"
	"github.com/relychan/openapitools/openapiclient/handler/proxyhandler"
)

func (re *RESTfulHandler) prepareRequest(
	ctx context.Context,
	request *proxyhandler.Request,
	options *proxyhandler.ProxyHandleOptions,
) (*gohttpc.RequestWithClient, error) {
	if re.customRequest == nil || re.customRequest.IsZero() {
		err := validateRequestPath(request.Path())
		if err != nil {
			return nil, err
		}

		req := options.NewRequest(request.Method(), request.URL())

		err = re.setOriginalBody(req, request)
		if err != nil {
			return nil, err
		}

		return req, nil
	}

	return re.transformRequest(ctx, request, options)
}

func (re *RESTfulHandler) transformRequest( //nolint:gocognit,cyclop,funlen
	ctx context.Context,
	request *proxyhandler.Request,
	options *proxyhandler.ProxyHandleOptions,
) (*gohttpc.RequestWithClient, error) {
	requestPath := request.Path()
	method := request.Method()

	if re.customRequest.Method != "" {
		method = re.customRequest.Method
	}

	rawRequestData := request.ToMap()
	hasQueryParam := false

	var resolvedRequestURL *url.URL

	if re.customRequest.Path != "" {
		resolvedRequestPath, err := re.evaluateRequestPath(
			re.customRequest.Path,
			request,
			rawRequestData,
		)
		if err != nil {
			return nil, err
		}

		resolvedRequestURL, err = goutils.ParseRelativeURI(resolvedRequestPath)
		if err != nil {
			return nil, err
		}
	} else {
		err := validateRequestPath(requestPath)
		if err != nil {
			return nil, err
		}

		resolvedRequestURL = &url.URL{
			Path: requestPath,
		}
	}

	req := options.NewRequest(method, resolvedRequestURL.Path)
	// Query values are encoded without escaping, so they must be escaped here.
	queryValues := escapeQueryValues(resolvedRequestURL.Query())

	for _, param := range re.customRequest.Parameters {
		switch param.In {
		case oaschema.InHeader:
			rawValue, err := param.Evaluate(rawRequestData)
			if err != nil {
				respErr := httperror.NewBadRequestError(httperror.ValidationError{
					Code:      oasvalidator.ErrCodeRequestTransformError,
					Detail:    err.Error(),
					Parameter: param.Name,
					Location:  oaschema.HeaderKey,
				})
				respErr.Detail = "failed to transform request header"

				return nil, respErr
			}

			if rawValue != nil {
				value := parameter.EncodeHeader(&param.Parameter, rawValue)
				req.Header().Set(param.Name, value)
			}
		case oaschema.InQuery:
			hasQueryParam = true

			value, err := param.Evaluate(rawRequestData)
			if err != nil {
				respErr := httperror.NewBadRequestError(httperror.ValidationError{
					Code:      oasvalidator.ErrCodeRequestTransformError,
					Detail:    err.Error(),
					Parameter: param.Name,
				})
				respErr.Detail = "failed to transform request query parameter"

				return nil, respErr
			}

			parameter.SetQueryParam(queryValues, &param.Parameter, value)
		default:
		}
	}

	// Forward all query params if forwardAllQueryParams is true
	// or null and there is no query param in the parameters list.
	rawQueryParams := request.Query()

	if len(rawQueryParams) > 0 &&
		(!hasQueryParam && re.customRequest.ForwardAllQueryParams == nil) ||
		(re.customRequest.ForwardAllQueryParams != nil && *re.customRequest.ForwardAllQueryParams) {
		for key, values := range rawQueryParams {
			escapedKey := url.QueryEscape(key)
			if !queryValues.Has(key) && !queryValues.Has(escapedKey) {
				for _, value := range values {
					escapedValue := url.QueryEscape(value)
					queryValues.Add(escapedKey, escapedValue)
				}
			}
		}
	}

	if len(queryValues) > 0 {
		// The HTTP client escapes the path. Do not use url.URL.String() to avoid escaping it twice.
		req.SetURL(
			resolvedRequestURL.Path + "?" + parameter.EncodeQueryValuesUnescape(queryValues),
		)
	}

	newBody := request.Body()

	var err error

	if re.customRequest.Body != nil {
		newBody, err = re.customRequest.Body.Transform(ctx, rawRequestData)
		if err != nil {
			respErr := httperror.NewBadRequestError(httperror.ValidationError{
				Code:   oasvalidator.ErrCodeRequestTransformError,
				Detail: err.Error(),
			})
			respErr.Detail = "failed to transform request body"

			return nil, respErr
		}
	}

	contentType := re.getDestinedContentType(request)

	reader, ok := newBody.(io.Reader)
	if ok && reader != nil {
		req.Header()[httpheader.ContentType] = []string{contentType}
		req.SetBody(reader)

		return req, nil
	}

	if re.customRequest.Body == nil {
		err = re.setOriginalBody(req, request)
	} else {
		err = re.setEncodedBody(req, contentType, newBody)
	}

	if err != nil {
		return nil, err
	}

	return req, nil
}

// setOriginalBody forwards the request body to the remote service without transformation.
func (re *RESTfulHandler) setOriginalBody(
	req *gohttpc.RequestWithClient,
	request *proxyhandler.Request,
) error {
	contentType := re.getDestinedContentType(request)

	reader, ok := request.Body().(io.Reader)
	if ok && reader != nil {
		// The reader is not encoded, so the content type of the client describes it best.
		originalContentType := httpheader.GetHeaderValue(request.Header(), httpheader.ContentType)
		if originalContentType != "" {
			contentType = originalContentType
		}

		req.Header()[httpheader.ContentType] = []string{contentType}
		req.SetBody(reader)

		return nil
	}

	if request.Body() == nil {
		return nil
	}

	return re.setEncodedBody(req, contentType, request.Body())
}

// setEncodedBody encodes the body by content type and sets it to the request.
func (re *RESTfulHandler) setEncodedBody(
	req *gohttpc.RequestWithClient,
	contentType string,
	body any,
) error {
	var (
		bodyReader  io.Reader
		encodedBody []byte
		err         error
	)

	switch {
	case httpheader.IsContentTypeJSON(contentType):
		bodyReader, err = contentencoder.NewJSONReader(body)
	case httpheader.IsContentTypeMultipartForm(contentType):
		media := &highv3.MediaType{}

		if re.request != nil {
			media.Encoding = re.request.Encoding

			if re.request.Schema != nil {
				media.Schema = base.CreateSchemaProxy(re.request.Schema)
			}
		}

		// The encoder returns the content type with the boundary.
		encodedBody, contentType, err = contentencoder.EncodeMultipartForm(body, nil, media)
		bodyReader = bytes.NewReader(encodedBody)
	default:
		encodedBody, err = contentencoder.Encode(contentType, body, re.request)
		bodyReader = bytes.NewReader(encodedBody)
	}

	if err != nil {
		errDetail, ok := errors.AsType[*httperror.ValidationError](err)
		if !ok {
			errDetail = &httperror.ValidationError{
				Detail: err.Error(),
				Code:   oasvalidator.ErrCodeRequestTransformError,
			}
		}

		respErr := httperror.NewBadRequestError(*errDetail)
		respErr.Detail = "failed to encode request body"

		return respErr
	}

	req.Header()[httpheader.ContentType] = []string{contentType}
	req.SetBody(bodyReader)

	return nil
}

// Get the destined content type, fallback to application/json if it does not exist.
func (re *RESTfulHandler) getDestinedContentType(request *proxyhandler.Request) string {
	if re.request != nil && re.request.ContentType != "" {
		return re.request.ContentType
	}

	contentType := httpheader.GetHeaderValue(request.Header(), httpheader.ContentType)
	if contentType != "" {
		return contentType
	}

	return httpheader.ContentTypeJSON
}

func (re *RESTfulHandler) evaluateRequestPath(
	requestPath string,
	request *proxyhandler.Request,
	rawRequestData map[string]any,
) (string, error) {
	pathTemplate, queryTemplate, hasQuery := strings.Cut(requestPath, "?")

	result, err := oasvalidator.ReplaceURLTemplate(pathTemplate, func(key string) (string, error) {
		value, err := re.evaluateRequestPathParam(key, request, rawRequestData)
		if err != nil {
			return "", err
		}

		return value, validatePathParam(key, value)
	})
	if err != nil || !hasQuery {
		return result, err
	}

	query, err := oasvalidator.ReplaceURLTemplate(queryTemplate, func(key string) (string, error) {
		value, err := re.evaluateRequestPathParam(key, request, rawRequestData)

		return url.QueryEscape(value), err
	})
	if err != nil {
		return "", err
	}

	return result + "?" + query, nil
}

// evaluateRequestPathParam resolves the raw value of a variable in the custom request path.
func (re *RESTfulHandler) evaluateRequestPathParam(
	key string,
	request *proxyhandler.Request,
	rawRequestData map[string]any,
) (string, error) {
	for _, param := range re.customRequest.Parameters {
		if param.Name != key {
			continue
		}

		value, err := param.Evaluate(rawRequestData)
		if err != nil {
			respErr := httperror.NewBadRequestError(httperror.ValidationError{
				Detail:    err.Error(),
				Pointer:   "/" + param.Name,
				Parameter: key,
				Code:      oasvalidator.ErrCodeInvalidRequestURL,
			})
			respErr.Detail = "failed to evaluate variable"

			return "", respErr
		}

		return goutils.ToString(value), nil
	}

	// fallback to get the parameter from the original request path.
	value, ok := request.URLParams()[key]
	if ok {
		return goutils.ToString(value), nil
	}

	respErr := httperror.NewBadRequestError(httperror.ValidationError{
		Detail:    "the parameter can not be resolved",
		Parameter: key,
		Code:      oasvalidator.ErrCodeInvalidURLParam,
	})
	respErr.Detail = "failed to evaluate request path"

	return "", respErr
}

// validateRequestPath rejects decoded paths that change the structure of the remote URL.
// The HTTP client accepts an unescaped path and splits it at these characters.
func validateRequestPath(path string) error {
	if !strings.ContainsAny(path, "?#") {
		return nil
	}

	return newInvalidRequestPathError("", "the request path must not contain '?' or '#'")
}

// validatePathParam rejects characters that OpenAPI does not allow in path parameter values.
func validatePathParam(name string, value string) error {
	if !strings.ContainsAny(value, "/?#") {
		return nil
	}

	return newInvalidRequestPathError(name, "the path parameter must not contain '/', '?' or '#'")
}

func newInvalidRequestPathError(name string, detail string) error {
	respErr := httperror.NewBadRequestError(httperror.ValidationError{
		Detail:    detail,
		Parameter: name,
		Code:      oasvalidator.ErrCodeInvalidURLParam,
	})
	respErr.Detail = "invalid request path"

	return respErr
}

func escapeQueryValues(values url.Values) url.Values {
	result := make(url.Values, len(values))

	for key, items := range values {
		for _, item := range items {
			result.Add(url.QueryEscape(key), url.QueryEscape(item))
		}
	}

	return result
}
