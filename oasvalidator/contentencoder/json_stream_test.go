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

package contentencoder

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWriteJSON_SameAsStandardEncoder(t *testing.T) {
	value := map[string]any{
		"b": []any{1.0, 1.5, 1e21, int64(math.MaxInt64), nil, true},
		"a": "<html> & \u2028",
		"c": map[string]any(nil),
	}

	var expected, actual bytes.Buffer

	require.NoError(t, json.NewEncoder(&expected).Encode(value))
	require.NoError(t, WriteJSON(&actual, value))
	require.Equal(t, expected.String(), actual.String())
}

func TestNewJSONReader(t *testing.T) {
	t.Run("small", func(t *testing.T) {
		reader, err := NewJSONReader(map[string]any{"a": 1})
		require.NoError(t, err)
		require.IsType(t, &bytes.Reader{}, reader)
	})

	t.Run("invalid", func(t *testing.T) {
		_, err := NewJSONReader(math.NaN())
		require.Error(t, err)
	})

	value := []any{strings.Repeat("a", maxBufferedBodySize), strings.Repeat("b", maxBufferedBodySize)}
	expected, err := json.Marshal(value)
	require.NoError(t, err)

	t.Run("large_replay", func(t *testing.T) {
		reader, err := NewJSONReader(value)
		require.NoError(t, err)

		seeker, ok := reader.(io.ReadSeekCloser)
		require.True(t, ok)

		// Restart in the middle of the document, then after the end.
		_, err = io.CopyN(io.Discard, seeker, 1000)
		require.NoError(t, err)

		for range 2 {
			_, err = seeker.Seek(0, io.SeekStart)
			require.NoError(t, err)

			actual, err := io.ReadAll(seeker)
			require.NoError(t, err)
			require.True(t, bytes.Equal(expected, actual))
		}

		require.NoError(t, seeker.Close())
		_, err = seeker.Read(make([]byte, 1))
		require.ErrorIs(t, err, io.ErrClosedPipe)

		_, err = seeker.Seek(1, io.SeekStart)
		require.Error(t, err)
	})
}

func TestNewBodyReader(t *testing.T) {
	for _, size := range []int{0, 10, maxBufferedBodySize, maxBufferedBodySize + 1, 3 * maxBufferedBodySize} {
		content := strings.Repeat("a", size)

		reader, err := NewBodyReader(strings.NewReader(content))
		require.NoError(t, err)

		_, isBuffered := reader.(*bytes.Reader)
		require.Equal(t, size <= maxBufferedBodySize, isBuffered)

		actual, err := io.ReadAll(reader)
		require.NoError(t, err)
		require.True(t, content == string(actual))
	}
}
