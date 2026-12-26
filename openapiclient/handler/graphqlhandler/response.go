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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/buger/jsonparser"
	"github.com/relychan/goutils"
	"github.com/relychan/goutils/httperror"
	"github.com/relychan/goutils/httpheader"
	"github.com/relychan/openapitools/oasvalidator"
	"github.com/relychan/openapitools/oasvalidator/contentdecoder"
	"github.com/relychan/openapitools/oasvalidator/contentencoder"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// handleTransformResponse reads the upstream response body, evaluates any GraphQL errors
// and maps them to HTTP status codes, then applies any configured body transformation.
// Returns the (possibly transformed) response body or an error.
func (ge *GraphQLHandler) handleTransformResponse(
	ctx context.Context,
	resp *http.Response,
) (any, error) {
	ctx, span := tracer.Start(
		ctx,
		"handle_transform_response",
		trace.WithSpanKind(trace.SpanKindInternal),
	)
	defer span.End()

	responseBody, err := contentdecoder.DecodeJSON(resp.Body)
	if err != nil {
		span.SetStatus(codes.Error, "failed to decode response body")
		span.RecordError(err)

		return nil, newGraphQLResponseEncodeError(
			oasvalidator.ErrCodeResponseTransformError,
			err,
		)
	}

	var (
		status   int
		gqlError *httperror.ValidationError
	)

	if ge.customResponse.HTTPErrorCode != nil || len(ge.customResponse.HTTPErrors) > 0 {
		status, gqlError = ge.evaluateDecodedGraphQLError(responseBody)
	}

	if gqlError != nil {
		span.SetStatus(codes.Error, "failed to evaluate graphql error")
		span.RecordError(gqlError)

		return nil, gqlError
	}

	if status >= http.StatusBadRequest {
		resp.StatusCode = status

		httpError := httperror.HTTPError{
			Status: status,
			Title:  http.StatusText(status),
			Detail: "Received errors from the remote server",
		}

		extensions, ok := responseBody.(map[string]any)
		if !ok {
			return nil, &httpError
		}

		return nil, goutils.NewHTTPErrorWithExtensions(httpError, extensions)
	}

	if ge.customResponse.Body == nil || ge.customResponse.Body.IsZero() {
		span.SetStatus(codes.Ok, "")

		return responseBody, nil
	}

	transformedBody, err := ge.customResponse.Body.Transform(ctx, responseBody)
	if err != nil {
		span.SetStatus(codes.Error, "failed to transform response body")
		span.RecordError(err)

		return responseBody, newGraphQLResponseEncodeError(
			oasvalidator.ErrCodeResponseTransformError,
			err,
		)
	}

	span.SetStatus(codes.Ok, "")

	return transformedBody, nil
}

// writeTransformResponse is the streaming counterpart of handleTransformResponse: it evaluates
// GraphQL errors, writes error or success payloads directly to the ResponseWriter, and applies
// any configured body transformation before writing the final content-typed response.
func (ge *GraphQLHandler) writeTransformResponse(
	ctx context.Context,
	resp *http.Response,
	writer http.ResponseWriter,
) (any, error) {
	ctx, span := tracer.Start(
		ctx,
		"write_transform_response",
		trace.WithSpanKind(trace.SpanKindInternal),
	)
	defer span.End()

	if ge.customResponse.Body != nil && !ge.customResponse.Body.IsZero() {
		return ge.writeTransformedBody(ctx, span, resp, writer)
	}

	// The body is not transformed. Keep the raw bytes only, without decoding the whole document.
	status, rawBody, gqlError := ge.evaluateGraphQLError(resp)
	if gqlError != nil {
		message := "failed to evaluate graphql error"

		span.SetStatus(codes.Error, message)
		span.RecordError(gqlError)

		err := httperror.NewHTTPError(status, message)
		err.Errors = []httperror.ValidationError{*gqlError}

		return nil, err
	}

	if status >= http.StatusBadRequest {
		resp.StatusCode = status

		writer.Header()[httpheader.ContentType] = []string{httpheader.ContentTypeJSON}
		writer.WriteHeader(status)

		_, err := writer.Write(rawBody)
		if err != nil {
			span.SetStatus(codes.Error, "failed to write graphql error")
			span.RecordError(err)

			return nil, newGraphQLResponseEncodeError(
				oasvalidator.ErrCodeResponseTransformError,
				err,
			)
		}

		return nil, nil
	}

	contentType := ge.customResponse.ContentType
	if contentType == "" {
		contentType = httpheader.ContentTypeJSON
	}

	writer.Header()[httpheader.ContentType] = []string{contentType}
	writer.WriteHeader(resp.StatusCode)

	_, err := writer.Write(rawBody)
	if err != nil {
		span.SetStatus(codes.Error, "failed to write graphql response")
		span.RecordError(err)

		return nil, newGraphQLResponseEncodeError(
			oasvalidator.ErrCodeResponseTransformError,
			err,
		)
	}

	span.SetStatus(codes.Ok, "")

	return nil, nil
}

// writeTransformedBody decodes the response from the stream, evaluates GraphQL errors
// and writes the transformed body. The raw response is not kept in memory.
func (ge *GraphQLHandler) writeTransformedBody(
	ctx context.Context,
	span trace.Span,
	resp *http.Response,
	writer http.ResponseWriter,
) (any, error) {
	responseBody, err := contentdecoder.DecodeExactJSON(resp.Body)

	goutils.CloseResponse(resp)

	if err != nil {
		span.SetStatus(codes.Error, "failed to decode response body")
		span.RecordError(err)

		return nil, newGraphQLResponseEncodeError(
			oasvalidator.ErrCodeResponseTransformError,
			err,
		)
	}

	status, gqlError := ge.evaluateDecodedGraphQLError(responseBody)
	if gqlError != nil {
		message := "failed to evaluate graphql error"

		span.SetStatus(codes.Error, message)
		span.RecordError(gqlError)

		respErr := httperror.NewHTTPError(http.StatusInternalServerError, message)
		respErr.Errors = []httperror.ValidationError{*gqlError}

		return nil, respErr
	}

	if status >= http.StatusBadRequest {
		resp.StatusCode = status

		writer.Header()[httpheader.ContentType] = []string{httpheader.ContentTypeJSON}
		writer.WriteHeader(status)

		err := contentencoder.WriteJSON(writer, responseBody)
		if err != nil {
			span.SetStatus(codes.Error, "failed to write graphql error")
			span.RecordError(err)

			return nil, newGraphQLResponseEncodeError(
				oasvalidator.ErrCodeResponseTransformError,
				err,
			)
		}

		return nil, nil
	}

	transformedBody, err := ge.customResponse.Body.Transform(ctx, responseBody)
	if err != nil {
		span.SetStatus(codes.Error, "failed to transform response body")
		span.RecordError(err)

		return nil, newGraphQLResponseEncodeError(
			oasvalidator.ErrCodeResponseTransformError,
			err,
		)
	}

	contentType := ge.customResponse.ContentType
	if contentType == "" {
		contentType = httpheader.ContentTypeJSON
	}

	// Encode the body before writing the response header,
	// so encoding errors can still be returned as an error response.
	// Only the first part of a large JSON body is checked because the rest is streamed.
	bodyReader, encodedContentType, err := contentencoder.NewReader(
		contentType,
		transformedBody,
		nil,
		nil,
	)
	if err != nil {
		span.SetStatus(codes.Error, "failed to encode response body")
		span.RecordError(err)

		return transformedBody, newGraphQLResponseEncodeError(
			oasvalidator.ErrCodeResponseEncodeBodyError,
			err,
		)
	}

	writer.Header()[httpheader.ContentType] = []string{encodedContentType}
	writer.WriteHeader(resp.StatusCode)

	err = contentencoder.CopyAndClose(writer, bodyReader)
	if err != nil {
		// The response header was written. The error can't be sent to the client anymore.
		span.SetStatus(codes.Error, "failed to write response body")
		span.RecordError(err)

		respError := newGraphQLResponseEncodeError(oasvalidator.ErrCodeWriteResponseError, err)

		return transformedBody, respError
	}

	span.SetStatus(codes.Ok, "")

	return transformedBody, nil
}

// evaluateGraphQLError reads the response body and inspects the "errors" field.
// It returns the appropriate HTTP status code (based on httpErrorCode / httpErrors rules),
// the raw body bytes, and a non-nil ErrorDetail if a parsing failure occurred.
// A status < 400 with nil error means no actionable GraphQL error was found.
func (ge *GraphQLHandler) evaluateGraphQLError(
	resp *http.Response,
) (int, []byte, *httperror.ValidationError) {
	rawBytes, err := io.ReadAll(resp.Body)

	goutils.CatchWarnErrorFunc(resp.Body.Close)

	if err != nil {
		respErr := &httperror.ValidationError{
			Detail: err.Error(),
			Code:   oasvalidator.ErrCodeRemoteServerError,
		}

		return http.StatusInternalServerError, nil, respErr
	}

	rawErrors, fieldType, _, err := jsonparser.Get(rawBytes, "errors")
	if err != nil {
		if err == jsonparser.KeyPathNotFoundError || //nolint:err113,errorlint
			errors.Is(err, jsonparser.KeyPathNotFoundError) {
			return http.StatusOK, rawBytes, nil
		}

		respErr := &httperror.ValidationError{
			Detail: err.Error(),
			Code:   oasvalidator.ErrCodeRemoteServerError,
		}

		return http.StatusInternalServerError, nil, respErr
	}

	if fieldType == jsonparser.Null || bytes.Equal(rawErrors, []byte("[]")) {
		return http.StatusOK, rawBytes, nil
	}

	if fieldType != jsonparser.Array {
		err := &httperror.ValidationError{
			Detail: "Invalid errors in GraphQL response. Expected an array, got: " + fieldType.String(),
			Code:   oasvalidator.ErrCodeRemoteServerError,
		}

		return http.StatusInternalServerError, nil, err
	}

	if len(ge.customResponse.HTTPErrors) == 0 {
		return ge.evaluateErrorStatus(nil), rawBytes, nil
	}

	// Evaluate rules against the whole GraphQL response object, e.g. errors[0].extensions.code == 'NOT_FOUND'.
	var gqlResponse any

	err = json.Unmarshal(rawBytes, &gqlResponse)
	if err != nil {
		respErr := &httperror.ValidationError{
			Detail: err.Error(),
			Code:   oasvalidator.ErrCodeRemoteServerError,
		}

		return http.StatusInternalServerError, nil, respErr
	}

	return ge.evaluateErrorStatus(gqlResponse), rawBytes, nil
}

// evaluateDecodedGraphQLError is the counterpart of evaluateGraphQLError for decoded responses.
func (ge *GraphQLHandler) evaluateDecodedGraphQLError(
	responseBody any,
) (int, *httperror.ValidationError) {
	body, ok := responseBody.(map[string]any)
	if !ok || body["errors"] == nil {
		return http.StatusOK, nil
	}

	gqlErrors, ok := body["errors"].([]any)
	if !ok {
		return http.StatusInternalServerError, &httperror.ValidationError{
			Detail: fmt.Sprintf(
				"Invalid errors in GraphQL response. Expected an array, got: %T",
				body["errors"],
			),
			Code: oasvalidator.ErrCodeRemoteServerError,
		}
	}

	if len(gqlErrors) == 0 {
		return http.StatusOK, nil
	}

	return ge.evaluateErrorStatus(body), nil
}

// evaluateErrorStatus finds the HTTP status of GraphQL errors by the configured rules.
// Rules are evaluated against the whole GraphQL response object.
func (ge *GraphQLHandler) evaluateErrorStatus(gqlResponse any) int {
	for _, rule := range ge.customResponse.HTTPErrors {
		for _, expr := range rule.Expressions {
			result, err := expr.Search(gqlResponse)
			if err != nil {
				continue
			}

			if isEvaluatedError(result) {
				return rule.Status
			}
		}
	}

	if ge.customResponse.HTTPErrorCode != nil && *ge.customResponse.HTTPErrorCode >= 200 {
		return *ge.customResponse.HTTPErrorCode
	}

	return http.StatusOK
}
