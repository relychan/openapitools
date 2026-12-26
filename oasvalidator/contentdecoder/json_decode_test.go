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
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDecodeExactJSON(t *testing.T) {
	result, err := DecodeExactJSON(strings.NewReader(
		`{"a":[1,-1.5,9007199254740992,9007199254740993,-9223372036854775808,18446744073709551615],"b":{"c":null}}`,
	))
	require.NoError(t, err)
	require.Equal(t, map[string]any{
		"a": []any{
			float64(1), -1.5, float64(9007199254740992), int64(9007199254740993),
			int64(math.MinInt64), uint64(math.MaxUint64),
		},
		"b": map[string]any{"c": nil},
	}, result)

	for _, input := range []string{"", `{"a":1`, `{"a":1}{}`, `{a}`, "1e999"} {
		_, err := DecodeExactJSON(strings.NewReader(input))
		require.ErrorContains(t, err, "invalid JSON", input)
	}
}

func TestDecodeJSON_AlwaysFloat(t *testing.T) {
	result, err := DecodeJSON(strings.NewReader(`[1,9007199254740993]`))
	require.NoError(t, err)
	require.Equal(t, []any{float64(1), float64(9007199254740992)}, result)
}
