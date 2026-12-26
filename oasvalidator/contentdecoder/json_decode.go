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

package contentdecoder

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// maxSafeInteger is the largest integer that float64 represents without losing precision.
const maxSafeInteger = 1 << 53

// Accept the same documents as encoding/json. Do not use json.DefaultOptionsV1,
// which reads the whole value into memory before decoding it.
var decodeOptions = jsonv2.JoinOptions(
	jsontext.AllowDuplicateNames(true),
	jsontext.AllowInvalidUTF8(true),
)

var exactIntegerOptions = jsonv2.JoinOptions(
	decodeOptions,
	jsonv2.WithUnmarshalers(jsonv2.UnmarshalFromFunc(unmarshalExactInteger)),
)

// DecodeJSON decodes an arbitrary JSON from a reader stream.
// The input is decoded incrementally and is not buffered in memory.
func DecodeJSON(r io.Reader) (any, error) {
	var result any

	err := jsonv2.UnmarshalDecode(jsontext.NewDecoder(r, decodeOptions), &result)
	if err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}

	return result, nil
}

// DecodeExactJSON decodes a JSON document that will be encoded again. It differs from DecodeJSON:
//   - Integers that float64 can not represent are decoded to int64 or uint64 to keep their values.
//   - Trailing data after the document is rejected.
func DecodeExactJSON(r io.Reader) (any, error) {
	var result any

	err := jsonv2.UnmarshalRead(r, &result, exactIntegerOptions)
	if err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}

	return result, nil
}

// UnmarshalJSON unmarshals an arbitrary JSON from bytes.
func UnmarshalJSON(b []byte) (any, error) {
	var result any

	err := json.Unmarshal(b, &result)
	if err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}

	return result, nil
}

func unmarshalExactInteger(decoder *jsontext.Decoder, result *any) error {
	if decoder.PeekKind() != '0' {
		return errors.ErrUnsupported
	}

	rawValue, err := decoder.ReadValue()
	if err != nil {
		return err
	}

	str := string(rawValue)

	intValue, err := strconv.ParseInt(str, 10, 64)
	if err == nil && (intValue > maxSafeInteger || intValue < -maxSafeInteger) {
		*result = intValue

		return nil
	}

	if err != nil {
		uintValue, err := strconv.ParseUint(str, 10, 64)
		if err == nil {
			*result = uintValue

			return nil
		}
	}

	floatValue, err := strconv.ParseFloat(str, 64)
	if err != nil {
		return err
	}

	*result = floatValue

	return nil
}
