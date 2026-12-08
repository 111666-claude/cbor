// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"testing"
)

// makeByteStringTestItem returns a definite-length byte string containing n zero bytes.
func makeByteStringTestItem(n int) []byte {
	var head []byte
	switch {
	case n < 24:
		head = []byte{byte(cborTypeByteString) | byte(n)}
	case n <= 0xff:
		head = []byte{byte(cborTypeByteString) | additionalInformationWith1ByteArgument, byte(n)}
	case n <= 0xffff:
		head = make([]byte, 3)
		head[0] = byte(cborTypeByteString) | additionalInformationWith2ByteArgument
		binary.BigEndian.PutUint16(head[1:], uint16(n))
	default:
		head = make([]byte, 5)
		head[0] = byte(cborTypeByteString) | additionalInformationWith4ByteArgument
		binary.BigEndian.PutUint32(head[1:], uint32(n))
	}
	return append(head, make([]byte, n)...)
}

func TestMaxItemBytesUnmarshal(t *testing.T) {
	// 5a00010000 followed by 65536 zero bytes, as required by the task.
	bigString := makeByteStringTestItem(65536)
	const bigStringSize = 5 + 65536 // 65541 encoded bytes

	indefString := append([]byte{0x5f}, bigString...)        // indefinite-length byte string head
	indefString = append(indefString, 0xff)                  // + break code
	const indefStringSize = 1 + bigStringSize + 1            // 65543
	nestedString := append([]byte{0x81}, bigString...)       // [h'...']
	const nestedStringSize = 1 + bigStringSize               // 65542
	taggedString := append([]byte{0xd8, 0x64}, bigString...) // 100(h'...')
	const taggedStringSize = 2 + bigStringSize               // 65543

	manySmallElements := append([]byte{0x98, 0x64}, make([]byte, 100)...) // [0, 0, ...] (100 elements)
	const manySmallElementsSize = 2 + 100                                 // 102

	testCases := []struct {
		name       string
		opts       DecOptions
		data       []byte
		wantErrMsg string // empty if no error is expected
	}{
		{
			name: "default options allow large item",
			opts: DecOptions{},
			data: bigString,
		},
		{
			name:       "definite-length byte string over budget",
			opts:       DecOptions{MaxItemBytes: 1024},
			data:       bigString,
			wantErrMsg: "cbor: exceeded max encoded size 1024 bytes for a CBOR data item",
		},
		{
			name: "definite-length byte string exactly at budget",
			opts: DecOptions{MaxItemBytes: bigStringSize},
			data: bigString,
		},
		{
			name:       "definite-length byte string one byte over budget",
			opts:       DecOptions{MaxItemBytes: bigStringSize - 1},
			data:       bigString,
			wantErrMsg: "cbor: exceeded max encoded size 65540 bytes for a CBOR data item",
		},
		{
			name:       "indefinite-length string over budget",
			opts:       DecOptions{MaxItemBytes: 1024},
			data:       indefString,
			wantErrMsg: "cbor: exceeded max encoded size 1024 bytes for a CBOR data item",
		},
		{
			name: "indefinite-length string exactly at budget",
			opts: DecOptions{MaxItemBytes: indefStringSize},
			data: indefString,
		},
		{
			name:       "indefinite-length string one byte over budget",
			opts:       DecOptions{MaxItemBytes: indefStringSize - 1},
			data:       indefString,
			wantErrMsg: "cbor: exceeded max encoded size 65542 bytes for a CBOR data item",
		},
		{
			name:       "nested container over budget",
			opts:       DecOptions{MaxItemBytes: nestedStringSize - 1},
			data:       nestedString,
			wantErrMsg: "cbor: exceeded max encoded size 65541 bytes for a CBOR data item",
		},
		{
			name: "nested container exactly at budget",
			opts: DecOptions{MaxItemBytes: nestedStringSize},
			data: nestedString,
		},
		{
			name:       "tagged item over budget",
			opts:       DecOptions{MaxItemBytes: taggedStringSize - 1},
			data:       taggedString,
			wantErrMsg: "cbor: exceeded max encoded size 65542 bytes for a CBOR data item",
		},
		{
			name: "tagged item exactly at budget",
			opts: DecOptions{MaxItemBytes: taggedStringSize},
			data: taggedString,
		},
		{
			// Container element bytes count towards the container's size.
			name:       "many small elements over budget",
			opts:       DecOptions{MaxItemBytes: manySmallElementsSize - 1},
			data:       manySmallElements,
			wantErrMsg: "cbor: exceeded max encoded size 101 bytes for a CBOR data item",
		},
		{
			name: "many small elements exactly at budget",
			opts: DecOptions{MaxItemBytes: manySmallElementsSize},
			data: manySmallElements,
		},
		{
			name: "small item at budget",
			opts: DecOptions{MaxItemBytes: 1},
			data: []byte{0x01},
		},
		{
			name:       "small item over budget",
			opts:       DecOptions{MaxItemBytes: 1},
			data:       []byte{0x18, 0x64}, // 100
			wantErrMsg: "cbor: exceeded max encoded size 1 bytes for a CBOR data item",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dm := mustDecMode(t, tc.opts)

			var v any
			err := dm.Unmarshal(tc.data, &v)
			if tc.wantErrMsg != "" {
				checkError[*MaxItemBytesError](t, "Unmarshal", err, tc.wantErrMsg)
				if v != nil {
					t.Errorf("Unmarshal stored %T for an item that exceeded the budget", v)
				}
			} else {
				checkNoError(t, "Unmarshal", err)
			}

			// Wellformed applies the same per-item budget.
			err = dm.Wellformed(tc.data)
			if tc.wantErrMsg != "" {
				checkError[*MaxItemBytesError](t, "Wellformed", err, tc.wantErrMsg)
			} else {
				checkNoError(t, "Wellformed", err)
			}
		})
	}
}

func TestMaxItemBytesUnmarshalFirstPerItem(t *testing.T) {
	// Each item is under the budget even though their total size is not.
	item := makeByteStringTestItem(600)
	data := append(append([]byte{}, item...), item...)
	data = append(data, 0x01) // trailing small item

	dm := mustDecMode(t, DecOptions{MaxItemBytes: 603})

	var v1 any
	rest, err := dm.UnmarshalFirst(data, &v1)
	checkNoError(t, "UnmarshalFirst", err)
	if len(rest) != len(item)+1 {
		t.Fatalf("UnmarshalFirst rest length = %d, want %d", len(rest), len(item)+1)
	}

	var v2 any
	rest, err = dm.UnmarshalFirst(rest, &v2)
	checkNoError(t, "UnmarshalFirst", err)
	if len(rest) != 1 {
		t.Fatalf("UnmarshalFirst rest length = %d, want 1", len(rest))
	}

	// Budget applies per item, not cumulatively.
	if err := dm.Unmarshal(data, &v1); err == nil {
		t.Fatalf("Unmarshal of multiple items should fail with extraneous data")
	} else if _, ok := err.(*ExtraneousDataError); !ok {
		t.Fatalf("Unmarshal returned %T, want *ExtraneousDataError", err)
	}
}

// itemBytesCountingReader returns data from a finite prefix followed by an
// endless stream of zero bytes, recording how many bytes were returned.
type itemBytesCountingReader struct {
	prefix []byte
	off    int
	zeros  int // number of zero bytes returned so far
	loops  int // number of Read calls
}

func (r *itemBytesCountingReader) Read(b []byte) (int, error) {
	r.loops++
	if r.off < len(r.prefix) {
		n := copy(b, r.prefix[r.off:])
		r.off += n
		return n, nil
	}
	r.zeros += len(b)
	return len(b), nil
}

// total returns the number of bytes returned by Read so far.
func (r *itemBytesCountingReader) total() int {
	return r.off + r.zeros
}

func TestDecoderMaxItemBytesDoesNotReadDeclaredLength(t *testing.T) {
	// 5a00010000 declares 65536 bytes of contents.  The decoder must reject
	// the item after reading only its head instead of buffering the declared
	// length.  The reader never ends, so reading the whole item would hang.
	r := &itemBytesCountingReader{prefix: []byte{0x5a, 0x00, 0x01, 0x00, 0x00}}
	dm := mustDecMode(t, DecOptions{MaxItemBytes: 1024})
	decoder := dm.NewDecoder(r)

	var v any
	err := decoder.Decode(&v)
	checkError[*MaxItemBytesError](t, "Decoder.Decode", err, "cbor: exceeded max encoded size 1024 bytes for a CBOR data item")

	// The decoder may prefetch up to its initial read size (512 bytes), but it
	// must not wait for the attacker-declared 65536 bytes of contents.
	if got := r.total(); got > 512 {
		t.Errorf("reader returned %d bytes before Decode failed, want <= 512", got)
	}
	if got := decoder.NumBytesRead(); got != 0 {
		t.Errorf("NumBytesRead() = %d, want 0", got)
	}
}

func TestDecoderMaxItemBytesBoundary(t *testing.T) {
	bigString := makeByteStringTestItem(65536)
	smallItem := []byte{0x61, 0x61} // "a"

	testCases := []struct {
		name          string
		maxItemBytes  int
		data          []byte
		wantErr       string // empty if the item is accepted
		wantBytesRead int
	}{
		{
			name:          "over budget item followed by small item",
			maxItemBytes:  1024,
			data:          append(append([]byte{}, bigString...), smallItem...),
			wantErr:       "cbor: exceeded max encoded size 1024 bytes for a CBOR data item",
			wantBytesRead: 0,
		},
		{
			name:          "item at budget followed by small item",
			maxItemBytes:  65541,
			data:          append(append([]byte{}, bigString...), smallItem...),
			wantBytesRead: 65541,
		},
	}

	for _, tc := range testCases {
		for _, r := range streamTestReaders {
			t.Run(tc.name+"/"+r.name, func(t *testing.T) {
				decoder := mustDecMode(t, DecOptions{MaxItemBytes: tc.maxItemBytes}).NewDecoder(r.newReader(tc.data))

				var v1 any
				err := decoder.Decode(&v1)
				if tc.wantErr != "" {
					checkError[*MaxItemBytesError](t, "Decode", err, tc.wantErr)

					// The decoder doesn't advance past an item that exceeds a
					// resource limit, so subsequent Decode and Skip calls
					// return the same error and never reach the next item.
					checkError[*MaxItemBytesError](t, "Decode after error", decoder.Decode(&v1), tc.wantErr)
					checkError[*MaxItemBytesError](t, "Skip after error", decoder.Skip(), tc.wantErr)

					if got := decoder.NumBytesRead(); got != tc.wantBytesRead {
						t.Errorf("NumBytesRead() = %d, want %d", got, tc.wantBytesRead)
					}
					return
				}

				checkNoError(t, "Decode", err)
				if got := decoder.NumBytesRead(); got != tc.wantBytesRead {
					t.Errorf("NumBytesRead() = %d, want %d", got, tc.wantBytesRead)
				}

				var v2 any
				err = decoder.Decode(&v2)
				checkUnmarshal(t, "Decode second item", v2, err, "a")
				if got := decoder.NumBytesRead(); got != len(tc.data) {
					t.Errorf("NumBytesRead() = %d, want %d", got, len(tc.data))
				}
			})
		}
	}
}

func TestDecoderMaxItemBytesSkip(t *testing.T) {
	small := makeByteStringTestItem(100) // 101 encoded bytes
	big := makeByteStringTestItem(65536)
	data := append(append(append([]byte{}, small...), big...), 0x01)

	for _, r := range streamTestReaders {
		t.Run(r.name, func(t *testing.T) {
			decoder := mustDecMode(t, DecOptions{MaxItemBytes: 1024}).NewDecoder(r.newReader(data))

			// Skip applies the same per-item budget.
			err := decoder.Skip()
			checkNoError(t, "Skip first item", err)

			err = decoder.Skip()
			checkError[*MaxItemBytesError](t, "Skip oversized item", err, "cbor: exceeded max encoded size 1024 bytes for a CBOR data item")
			if got := decoder.NumBytesRead(); got != len(small) {
				t.Errorf("NumBytesRead() = %d, want %d", got, len(small))
			}

			// The oversized item is still current, so Decode also fails with
			// the same error instead of skipping ahead.
			var v any
			checkError[*MaxItemBytesError](t, "Decode after Skip error", decoder.Decode(&v), "cbor: exceeded max encoded size 1024 bytes for a CBOR data item")
			if got := decoder.NumBytesRead(); got != len(small) {
				t.Errorf("NumBytesRead() = %d, want %d", got, len(small))
			}
		})
	}
}

func TestMaxItemBytesErrorType(t *testing.T) {
	dm := mustDecMode(t, DecOptions{MaxItemBytes: 1})
	err := dm.Unmarshal([]byte{0x18, 0x64}, new(any))
	checkError[*MaxItemBytesError](t, "Unmarshal", err, "cbor: exceeded max encoded size 1 bytes for a CBOR data item")

	var e *MaxItemBytesError
	if !errors.As(err, &e) {
		t.Errorf("Unmarshal returned %T, want *MaxItemBytesError", err)
	}
	if e.maxItemBytes != 1 {
		t.Errorf("MaxItemBytesError.maxItemBytes = %d, want 1", e.maxItemBytes)
	}

	// errors.As finds the error through wrapping.
	wrapped := fmt.Errorf("wrapped: %w", err)
	if !errors.As(wrapped, &e) || e.maxItemBytes != 1 {
		t.Errorf("errors.As didn't find *MaxItemBytesError in wrapped error")
	}
}

var _ io.Reader = (*itemBytesCountingReader)(nil)
