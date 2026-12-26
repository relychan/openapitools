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
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"sync"
)

// maxBufferedBodySize is the maximum size of request bodies that are kept in memory.
// Buffered bodies are sent with the Content-Length header and can be replayed on redirects.
const maxBufferedBodySize = 64 << 10

var (
	errBufferFull      = errors.New("the buffer is full")
	errUnsupportedSeek = errors.New("the JSON reader can only seek to the start")
)

// WriteJSON encodes the value to the writer incrementally, without buffering the whole document.
// The output is the same as the encoder of encoding/json.
func WriteJSON(writer io.Writer, value any) error {
	err := marshalJSON(writer, value)
	if err != nil {
		return err
	}

	_, err = writer.Write([]byte{'\n'})

	return err
}

// NewJSONReader creates a reader of the JSON encoded value. Small documents are buffered.
// Large documents are encoded while they are read, so the value must not be modified until then.
func NewJSONReader(value any) (io.Reader, error) {
	buffer := &limitedBuffer{}

	err := marshalJSON(buffer, value)
	if buffer.exceeded {
		return &jsonReader{value: value}, nil
	}

	if err != nil {
		return nil, err
	}

	return bytes.NewReader(buffer.Bytes()), nil
}

// NewBodyReader buffers the content if it is small. Otherwise the remaining content is streamed.
func NewBodyReader(reader io.Reader) (io.Reader, error) {
	buffer := new(bytes.Buffer)

	_, err := io.CopyN(buffer, reader, maxBufferedBodySize+1)
	if errors.Is(err, io.EOF) {
		return bytes.NewReader(buffer.Bytes()), nil
	}

	if err != nil {
		return nil, err
	}

	return io.MultiReader(buffer, reader), nil
}

func marshalJSON(writer io.Writer, value any) error {
	return jsonv2.MarshalWrite(writer, value, json.DefaultOptionsV1())
}

// limitedBuffer fails if the content is larger than maxBufferedBodySize.
type limitedBuffer struct {
	bytes.Buffer

	exceeded bool
}

// Write implements io.Writer.
func (lb *limitedBuffer) Write(data []byte) (int, error) {
	if lb.Len()+len(data) > maxBufferedBodySize {
		lb.exceeded = true

		return 0, errBufferFull
	}

	return lb.Buffer.Write(data)
}

// jsonReader encodes the value while it is read. It implements io.Seeker so that the HTTP client
// can restart the encoding on retries instead of buffering the body.
type jsonReader struct {
	value any
	mutex sync.Mutex
	pipe  *io.PipeReader
}

var _ io.ReadSeekCloser = (*jsonReader)(nil)

// Read implements io.Reader.
func (jr *jsonReader) Read(data []byte) (int, error) {
	return jr.start().Read(data)
}

// Seek implements io.Seeker. Only seeking to the start is supported.
func (jr *jsonReader) Seek(offset int64, whence int) (int64, error) {
	if offset != 0 || whence != io.SeekStart {
		return 0, errUnsupportedSeek
	}

	err := jr.Close()

	jr.mutex.Lock()
	defer jr.mutex.Unlock()

	jr.pipe = nil

	return 0, err
}

// Close stops the encoding.
func (jr *jsonReader) Close() error {
	jr.mutex.Lock()
	defer jr.mutex.Unlock()

	if jr.pipe == nil {
		// Reads must fail after closing, even if the encoding has not started.
		jr.pipe, _ = io.Pipe()
	}

	return jr.pipe.Close()
}

func (jr *jsonReader) start() *io.PipeReader {
	jr.mutex.Lock()
	defer jr.mutex.Unlock()

	if jr.pipe == nil {
		reader, writer := io.Pipe()
		jr.pipe = reader

		go func() {
			// The encoding is stopped by the write error if the reader is closed.
			_ = writer.CloseWithError(marshalJSON(writer, jr.value))
		}()
	}

	return jr.pipe
}
