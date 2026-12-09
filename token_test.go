// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"bytes"
	"errors"
	"io"
	"math"
	"reflect"
	"strings"
	"testing"
)

// chunkReader returns at most n bytes per Read call.
type chunkReader struct {
	data []byte
	n    int
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := r.n
	if n > len(r.data) {
		n = len(r.data)
	}
	if n > len(p) {
		n = len(p)
	}
	copy(p, r.data[:n])
	r.data = r.data[n:]
	return n, nil
}

func collectTokens(t *testing.T, tr *TokenReader) []Token {
	t.Helper()
	var tokens []Token
	for {
		tok, err := tr.Next()
		if err == io.EOF {
			return tokens
		}
		if err != nil {
			t.Fatalf("Next() returned unexpected error: %v", err)
		}
		tokens = append(tokens, tok)
	}
}

func tokensEqual(a, b Token) bool {
	if a.Type != b.Type || a.Len != b.Len || a.IsKey != b.IsKey {
		return false
	}
	return reflect.DeepEqual(a.Value, b.Value)
}

func assertTokens(t *testing.T, got []Token, want []Token) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d tokens %v, want %d tokens %v", len(got), got, len(want), want)
	}
	for i := range want {
		if !tokensEqual(got[i], want[i]) {
			t.Errorf("token %d: got %+v (value %#v), want %+v (value %#v)", i, got[i], got[i].Value, want[i], want[i].Value)
		}
	}
}

// TestTokenReaderDefiniteMap verifies the event sequence for
// a2 61 61 01 61 62 82 02 03, i.e. {"a": 1, "b": [2, 3]}.
func TestTokenReaderDefiniteMap(t *testing.T) {
	data := []byte{0xa2, 0x61, 0x61, 0x01, 0x61, 0x62, 0x82, 0x02, 0x03}
	tr := NewTokenReader(bytes.NewReader(data))

	want := []Token{
		{Type: TokenTypeMapStart, Len: 2},
		{Type: TokenTypeString, Value: "a", IsKey: true},
		{Type: TokenTypeUint, Value: uint64(1)},
		{Type: TokenTypeString, Value: "b", IsKey: true},
		{Type: TokenTypeArrayStart, Len: 2},
		{Type: TokenTypeUint, Value: uint64(2)},
		{Type: TokenTypeUint, Value: uint64(3)},
		{Type: TokenTypeArrayEnd},
		{Type: TokenTypeMapEnd},
	}
	assertTokens(t, collectTokens(t, tr), want)

	// Reading past the end keeps returning io.EOF.
	for range 2 {
		if _, err := tr.Next(); err != io.EOF {
			t.Fatalf("Next() after end of stream = %v, want io.EOF", err)
		}
	}
}

// TestTokenReaderIndefiniteArrayByteByByte feeds 9f 01 62 68 69 ff
// (_ [1, "hi"]) one byte at a time and expects the complete event sequence
// followed by io.EOF.
func TestTokenReaderIndefiniteArrayByteByByte(t *testing.T) {
	data := []byte{0x9f, 0x01, 0x62, 0x68, 0x69, 0xff}
	tr := NewTokenReader(&chunkReader{data: data, n: 1})

	want := []Token{
		{Type: TokenTypeArrayStart, Len: -1},
		{Type: TokenTypeUint, Value: uint64(1)},
		{Type: TokenTypeString, Value: "hi"},
		{Type: TokenTypeArrayEnd},
	}
	assertTokens(t, collectTokens(t, tr), want)

	// After the complete array, the end-of-stream sentinel is still readable.
	if _, err := tr.Next(); err != io.EOF {
		t.Fatalf("Next() after complete array = %v, want io.EOF", err)
	}
}

// TestTokenReaderShortReads verifies that arbitrarily short reads never
// deliver an incomplete scalar.
func TestTokenReaderShortReads(t *testing.T) {
	// {"key": "a 100-byte text string", "n": 1000000}
	text := strings.Repeat("x", 100)
	data := []byte{0xa2, 0x63, 'k', 'e', 'y', 0x78, 0x64}
	data = append(data, text...)
	data = append(data, 0x61, 'n', 0x1a, 0x00, 0x0f, 0x42, 0x40)

	for _, chunkSize := range []int{1, 2, 3, 7, 64} {
		tr := NewTokenReader(&chunkReader{data: data, n: chunkSize})
		want := []Token{
			{Type: TokenTypeMapStart, Len: 2},
			{Type: TokenTypeString, Value: "key", IsKey: true},
			{Type: TokenTypeString, Value: text},
			{Type: TokenTypeString, Value: "n", IsKey: true},
			{Type: TokenTypeUint, Value: uint64(1000000)},
			{Type: TokenTypeMapEnd},
		}
		assertTokens(t, collectTokens(t, tr), want)
	}
}

func TestTokenReaderTruncated(t *testing.T) {
	testCases := []struct {
		name string
		data []byte
	}{
		{"head argument", []byte{0x18}},                      // uint8 argument missing
		{"8-byte argument", []byte{0x1b, 0x00, 0x00}},        // uint64 argument truncated
		{"text string body", []byte{0x63, 0x61}},             // 3-byte text string, 1 byte available
		{"byte string body", []byte{0x58, 0x10, 0x01, 0x02}}, // 16-byte byte string, 2 bytes available
		{"definite array content", []byte{0x82, 0x01}},       // 2-element array, 1 element available
		{"definite map content", []byte{0xa1, 0x61, 0x61}},   // map pair missing value
		{"indefinite array unterminated", []byte{0x9f, 0x01}},
		{"indefinite string unterminated", []byte{0x5f, 0x41, 0x01}},
		{"tag content", []byte{0xc1}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tr := NewTokenReader(bytes.NewReader(tc.data))
			for {
				_, err := tr.Next()
				if err == nil {
					continue
				}
				if err != io.ErrUnexpectedEOF {
					t.Fatalf("Next() error = %v, want io.ErrUnexpectedEOF", err)
				}
				// Error is sticky.
				if _, err := tr.Next(); err != io.ErrUnexpectedEOF {
					t.Fatalf("Next() after error = %v, want io.ErrUnexpectedEOF", err)
				}
				break
			}
		})
	}
}

func TestTokenReaderEOFAtBoundary(t *testing.T) {
	// Empty stream and stream ending exactly at an item boundary return io.EOF.
	for _, data := range [][]byte{{}, {0x01}, {0x82, 0x01, 0x02}} {
		tr := NewTokenReader(bytes.NewReader(data))
		for {
			_, err := tr.Next()
			if err == nil {
				continue
			}
			if err != io.EOF {
				t.Fatalf("Next() on %x = %v, want io.EOF", data, err)
			}
			break
		}
	}
}

func TestTokenReaderIllegalBreak(t *testing.T) {
	testCases := []struct {
		name string
		data []byte
	}{
		{"break at top level", []byte{0xff}},
		{"break in definite array", []byte{0x81, 0xff}},
		{"break in definite map", []byte{0xa1, 0xff}},
		{"break after odd item in indefinite map", []byte{0xbf, 0x61, 0x61, 0xff}},
		{"break after complete item", []byte{0x01, 0xff}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tr := NewTokenReader(bytes.NewReader(tc.data))
			for {
				_, err := tr.Next()
				if err == nil {
					continue
				}
				var syntaxErr *SyntaxError
				if !errors.As(err, &syntaxErr) {
					t.Fatalf("Next() error = %v (%T), want *SyntaxError", err, err)
				}
				if !strings.Contains(err.Error(), "unexpected \"break\" code") {
					t.Fatalf("Next() error = %q, want unexpected break code error", err)
				}
				break
			}
		})
	}
}

func TestTokenReaderMaxNestedLevels(t *testing.T) {
	dm, err := DecOptions{MaxNestedLevels: 4}.DecMode()
	if err != nil {
		t.Fatal(err)
	}

	// 5 levels of nested arrays: 84 81 81 81 81 00
	data := []byte{0x84, 0x81, 0x81, 0x81, 0x81, 0x00}
	tr := dm.NewTokenReader(bytes.NewReader(data))
	for {
		_, err := tr.Next()
		if err == nil {
			continue
		}
		var nestedErr *MaxNestedLevelError
		if !errors.As(err, &nestedErr) {
			t.Fatalf("Next() error = %v (%T), want *MaxNestedLevelError", err, err)
		}
		break
	}
}

func TestTokenReaderContainerSizeLimits(t *testing.T) {
	dm, err := DecOptions{MaxArrayElements: 16, MaxMapPairs: 16}.DecMode()
	if err != nil {
		t.Fatal(err)
	}

	// Definite-length array of 17 elements.
	data := append([]byte{0x91}, bytes.Repeat([]byte{0x00}, 17)...)
	tr := dm.NewTokenReader(bytes.NewReader(data))
	if _, err := tr.Next(); err == nil {
		t.Fatal("Next() on oversized definite array returned no error")
	} else {
		var arrErr *MaxArrayElementsError
		if !errors.As(err, &arrErr) {
			t.Fatalf("Next() error = %v (%T), want *MaxArrayElementsError", err, err)
		}
	}

	// Indefinite-length array of 17 elements.
	data = append([]byte{0x9f}, bytes.Repeat([]byte{0x00}, 17)...)
	data = append(data, 0xff)
	tr = dm.NewTokenReader(bytes.NewReader(data))
	for {
		_, err := tr.Next()
		if err == nil {
			continue
		}
		var arrErr *MaxArrayElementsError
		if !errors.As(err, &arrErr) {
			t.Fatalf("Next() error = %v (%T), want *MaxArrayElementsError", err, err)
		}
		break
	}

	// Definite-length map of 17 pairs.
	data = []byte{0xb1}
	tr = dm.NewTokenReader(bytes.NewReader(data))
	if _, err := tr.Next(); err == nil {
		t.Fatal("Next() on oversized definite map returned no error")
	} else {
		var mapErr *MaxMapPairsError
		if !errors.As(err, &mapErr) {
			t.Fatalf("Next() error = %v (%T), want *MaxMapPairsError", err, err)
		}
	}
}

func TestTokenReaderTokenSizeOverflow(t *testing.T) {
	// Text string with length 2^64-1.
	data := []byte{0x7b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	tr := NewTokenReader(bytes.NewReader(data))
	if _, err := tr.Next(); err == nil {
		t.Fatal("Next() on oversized text string returned no error")
	} else if !strings.Contains(err.Error(), "too large") {
		t.Fatalf("Next() error = %q, want length overflow error", err)
	}

	// Array with length 2^64-1.
	data = []byte{0x9b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	tr = NewTokenReader(bytes.NewReader(data))
	if _, err := tr.Next(); err == nil {
		t.Fatal("Next() on oversized array returned no error")
	} else if !strings.Contains(err.Error(), "too large") {
		t.Fatalf("Next() error = %q, want length overflow error", err)
	}
}

func TestTokenReaderIndefiniteLengthForbidden(t *testing.T) {
	dm, err := DecOptions{IndefLength: IndefLengthForbidden}.DecMode()
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{{0x9f, 0xff}, {0xbf, 0xff}, {0x5f, 0xff}, {0x7f, 0xff}} {
		tr := dm.NewTokenReader(bytes.NewReader(data))
		if _, err := tr.Next(); err == nil {
			t.Fatalf("Next() on %x returned no error", data)
		} else {
			var indefErr *IndefiniteLengthError
			if !errors.As(err, &indefErr) {
				t.Fatalf("Next() on %x error = %v (%T), want *IndefiniteLengthError", data, err, err)
			}
		}
	}
}

func TestTokenReaderTagsForbidden(t *testing.T) {
	dm, err := DecOptions{TagsMd: TagsForbidden}.DecMode()
	if err != nil {
		t.Fatal(err)
	}
	tr := dm.NewTokenReader(bytes.NewReader([]byte{0xc1, 0x00}))
	if _, err := tr.Next(); err == nil {
		t.Fatal("Next() on tag returned no error")
	} else {
		var tagsErr *TagsMdError
		if !errors.As(err, &tagsErr) {
			t.Fatalf("Next() error = %v (%T), want *TagsMdError", err, err)
		}
	}
}

func TestTokenReaderIndefiniteContainersAndStrings(t *testing.T) {
	// {_ "a": 1, "b": [_ 2, 3]}
	data := []byte{0xbf, 0x61, 0x61, 0x01, 0x61, 0x62, 0x9f, 0x02, 0x03, 0xff, 0xff}
	tr := NewTokenReader(bytes.NewReader(data))
	want := []Token{
		{Type: TokenTypeMapStart, Len: -1},
		{Type: TokenTypeString, Value: "a", IsKey: true},
		{Type: TokenTypeUint, Value: uint64(1)},
		{Type: TokenTypeString, Value: "b", IsKey: true},
		{Type: TokenTypeArrayStart, Len: -1},
		{Type: TokenTypeUint, Value: uint64(2)},
		{Type: TokenTypeUint, Value: uint64(3)},
		{Type: TokenTypeArrayEnd},
		{Type: TokenTypeMapEnd},
	}
	assertTokens(t, collectTokens(t, tr), want)

	// Indefinite-length byte and text strings are assembled into one token.
	// [_ (_ h'0102' h'030405'), (_ "hi" "a")]
	data = []byte{0x9f, 0x5f, 0x42, 0x01, 0x02, 0x43, 0x03, 0x04, 0x05, 0xff, 0x7f, 0x62, 0x68, 0x69, 0x61, 0x61, 0xff, 0xff}
	tr = NewTokenReader(bytes.NewReader(data))
	want = []Token{
		{Type: TokenTypeArrayStart, Len: -1},
		{Type: TokenTypeBytes, Value: []byte{1, 2, 3, 4, 5}},
		{Type: TokenTypeString, Value: "hia"},
		{Type: TokenTypeArrayEnd},
	}
	assertTokens(t, collectTokens(t, tr), want)
}

func TestTokenReaderScalarsAndTags(t *testing.T) {
	// [0, -1, -18446744073709551616, h'', false, true, null, undefined,
	//  simple(16), 0.5, 1.1, 1.0e300, 1(2), 55799(3)]
	data := []byte{
		0x8e,
		0x00,                                                 // 0
		0x20,                                                 // -1
		0x3b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, // -18446744073709551616
		0x40,             // h''
		0xf4,             // false
		0xf5,             // true
		0xf6,             // null
		0xf7,             // undefined
		0xf0,             // simple(16)
		0xf9, 0x38, 0x00, // 0.5
		0xfa, 0x3f, 0x8c, 0xcc, 0xcd, // 1.1
		0xfb, 0x7e, 0x37, 0xe4, 0x3c, 0x88, 0x00, 0x75, 0x9c, // 1.0e300
		0xc1, 0x02, // 1(2)
		0xd9, 0xd9, 0xf7, 0x03, // 55799(3)
	}
	tr := NewTokenReader(bytes.NewReader(data))
	tokens := collectTokens(t, tr)

	if len(tokens) != 1+13+2+2 {
		t.Fatalf("got %d tokens %v", len(tokens), tokens)
	}
	if tokens[0].Type != TokenTypeArrayStart || tokens[0].Len != 14 {
		t.Fatalf("token 0 = %+v, want ArrayStart(14)", tokens[0])
	}
	if tokens[1].Type != TokenTypeUint || tokens[1].Value != uint64(0) {
		t.Fatalf("token 1 = %+v, want Uint(0)", tokens[1])
	}
	if tokens[2].Type != TokenTypeNegInt || tokens[2].Value != int64(-1) {
		t.Fatalf("token 2 = %+v, want NegInt(-1)", tokens[2])
	}
	if tokens[3].Type != TokenTypeNegInt {
		t.Fatalf("token 3 = %+v, want NegInt", tokens[3])
	}
	if s, ok := tokens[3].Value.(interface{ String() string }); !ok || s.String() != "-18446744073709551616" {
		t.Fatalf("token 3 value = %#v, want -18446744073709551616", tokens[3].Value)
	}
	if tokens[4].Type != TokenTypeBytes || !reflect.DeepEqual(tokens[4].Value, []byte{}) {
		t.Fatalf("token 4 = %+v (%#v), want Bytes([])", tokens[4], tokens[4].Value)
	}
	if tokens[5].Type != TokenTypeBool || tokens[5].Value != false {
		t.Fatalf("token 5 = %+v, want Bool(false)", tokens[5])
	}
	if tokens[6].Type != TokenTypeBool || tokens[6].Value != true {
		t.Fatalf("token 6 = %+v, want Bool(true)", tokens[6])
	}
	if tokens[7].Type != TokenTypeNil {
		t.Fatalf("token 7 = %+v, want Nil", tokens[7])
	}
	if tokens[8].Type != TokenTypeUndefined {
		t.Fatalf("token 8 = %+v, want Undefined", tokens[8])
	}
	if tokens[9].Type != TokenTypeSimple || tokens[9].Value != SimpleValue(16) {
		t.Fatalf("token 9 = %+v, want Simple(16)", tokens[9])
	}
	if tokens[10].Type != TokenTypeFloat || tokens[10].Value != 0.5 {
		t.Fatalf("token 10 = %+v, want Float(0.5)", tokens[10])
	}
	if tokens[11].Type != TokenTypeFloat || math.Abs(tokens[11].Value.(float64)-1.1) > 1e-6 {
		t.Fatalf("token 11 = %+v, want Float(1.1)", tokens[11])
	}
	if tokens[12].Type != TokenTypeFloat || tokens[12].Value != 1.0e300 {
		t.Fatalf("token 12 = %+v, want Float(1.0e300)", tokens[12])
	}
	if tokens[13].Type != TokenTypeTag || tokens[13].Value != uint64(1) {
		t.Fatalf("token 13 = %+v, want Tag(1)", tokens[13])
	}
	if tokens[14].Type != TokenTypeUint || tokens[14].Value != uint64(2) {
		t.Fatalf("token 14 = %+v, want Uint(2)", tokens[14])
	}
	if tokens[15].Type != TokenTypeTag || tokens[15].Value != uint64(55799) {
		t.Fatalf("token 15 = %+v, want Tag(55799)", tokens[15])
	}
	if tokens[16].Type != TokenTypeUint || tokens[16].Value != uint64(3) {
		t.Fatalf("token 16 = %+v, want Uint(3)", tokens[16])
	}
	if tokens[17].Type != TokenTypeArrayEnd {
		t.Fatalf("token 17 = %+v, want ArrayEnd", tokens[17])
	}
}

func TestTokenReaderSkip(t *testing.T) {
	// {"a": [1, [2, 3], {"x": 1(2)}], "b": 4}
	data := []byte{
		0xa2,
		0x61, 0x61,
		0x83, 0x01, 0x82, 0x02, 0x03, 0xa1, 0x61, 0x78, 0xc1, 0x02,
		0x61, 0x62,
		0x04,
	}
	tr := NewTokenReader(bytes.NewReader(data))

	// Read map start and first key, then skip the entire array value.
	expect := []TokenType{TokenTypeMapStart, TokenTypeString}
	for _, typ := range expect {
		tok, err := tr.Next()
		if err != nil {
			t.Fatal(err)
		}
		if tok.Type != typ {
			t.Fatalf("Next() = %+v, want %v", tok, typ)
		}
	}
	if err := tr.Skip(); err != nil {
		t.Fatalf("Skip() = %v", err)
	}

	// The next tokens belong to the second map pair.
	want := []Token{
		{Type: TokenTypeString, Value: "b", IsKey: true},
		{Type: TokenTypeUint, Value: uint64(4)},
		{Type: TokenTypeMapEnd},
	}
	assertTokens(t, collectTokens(t, tr), want)

	// Skip at top level skips one complete item; the following item remains.
	tr = NewTokenReader(bytes.NewReader([]byte{0x82, 0x01, 0x02, 0x03}))
	if err := tr.Skip(); err != nil {
		t.Fatalf("Skip() = %v", err)
	}
	tok, err := tr.Next()
	if err != nil {
		t.Fatal(err)
	}
	if tok.Type != TokenTypeUint || tok.Value != uint64(3) {
		t.Fatalf("Next() after Skip() = %+v, want Uint(3)", tok)
	}

	// Skip on a tag-wrapped item skips the tag content as well.
	tr = NewTokenReader(bytes.NewReader([]byte{0xc1, 0x81, 0x00, 0x05}))
	if err := tr.Skip(); err != nil {
		t.Fatalf("Skip() = %v", err)
	}
	tok, err = tr.Next()
	if err != nil {
		t.Fatal(err)
	}
	if tok.Type != TokenTypeUint || tok.Value != uint64(5) {
		t.Fatalf("Next() after Skip() = %+v, want Uint(5)", tok)
	}

	// Skip at end of stream returns io.EOF.
	tr = NewTokenReader(bytes.NewReader(nil))
	if err := tr.Skip(); err != io.EOF {
		t.Fatalf("Skip() on empty stream = %v, want io.EOF", err)
	}
}

func TestTokenReaderReset(t *testing.T) {
	tr := NewTokenReader(bytes.NewReader([]byte{0x81, 0x01}))
	tokens := collectTokens(t, tr)
	want := []Token{
		{Type: TokenTypeArrayStart, Len: 1},
		{Type: TokenTypeUint, Value: uint64(1)},
		{Type: TokenTypeArrayEnd},
	}
	assertTokens(t, tokens, want)

	// Reset reuses the reader with a new stream.
	tr.Reset(bytes.NewReader([]byte{0x61, 0x61}))
	tokens = collectTokens(t, tr)
	assertTokens(t, tokens, []Token{{Type: TokenTypeString, Value: "a"}})

	// Reset also recovers from a sticky error.
	tr.Reset(bytes.NewReader([]byte{0xff}))
	if _, err := tr.Next(); err == nil {
		t.Fatal("Next() on break code returned no error")
	}
	tr.Reset(bytes.NewReader([]byte{0x02}))
	tok, err := tr.Next()
	if err != nil {
		t.Fatal(err)
	}
	if tok.Type != TokenTypeUint || tok.Value != uint64(2) {
		t.Fatalf("Next() after Reset() = %+v, want Uint(2)", tok)
	}
}

// TestTokenReaderMultipleTopLevelItems verifies that consecutive top-level
// data items are reported one after another, like Decoder.Decode.
func TestTokenReaderMultipleTopLevelItems(t *testing.T) {
	tr := NewTokenReader(bytes.NewReader([]byte{0x01, 0x61, 0x61, 0x80}))
	want := []Token{
		{Type: TokenTypeUint, Value: uint64(1)},
		{Type: TokenTypeString, Value: "a"},
		{Type: TokenTypeArrayStart, Len: 0},
		{Type: TokenTypeArrayEnd},
	}
	assertTokens(t, collectTokens(t, tr), want)
}

// TestTokenReaderMatchesDecode spot-checks that tokenizing and decoding the
// same data agree on container boundaries and scalar values.
func TestTokenReaderMatchesDecode(t *testing.T) {
	testCases := []struct {
		name  string
		data  []byte
		types []TokenType
	}{
		{"empty map", []byte{0xa0}, []TokenType{TokenTypeMapStart, TokenTypeMapEnd}},
		{"empty array", []byte{0x80}, []TokenType{TokenTypeArrayStart, TokenTypeArrayEnd}},
		{"nested", []byte{0xa1, 0x61, 0x61, 0x81, 0x81, 0x00},
			[]TokenType{TokenTypeMapStart, TokenTypeString, TokenTypeArrayStart, TokenTypeArrayStart, TokenTypeUint, TokenTypeArrayEnd, TokenTypeArrayEnd, TokenTypeMapEnd}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Token stream is well-formed...
			tr := NewTokenReader(bytes.NewReader(tc.data))
			var types []TokenType
			for {
				tok, err := tr.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				types = append(types, tok.Type)
			}
			if !reflect.DeepEqual(types, tc.types) {
				t.Fatalf("token types = %v, want %v", types, tc.types)
			}
			// ...and the same data still decodes with the original API.
			var v any
			if err := Unmarshal(tc.data, &v); err != nil {
				t.Fatalf("Unmarshal() = %v", err)
			}
			dec := NewDecoder(bytes.NewReader(tc.data))
			if err := dec.Decode(&v); err != nil {
				t.Fatalf("Decode() = %v", err)
			}
		})
	}
}

func TestTokenReaderInvalidData(t *testing.T) {
	testCases := []struct {
		name string
		data []byte
	}{
		{"invalid additional information 28", []byte{0x1c}},
		{"invalid additional information 29", []byte{0x3d}},
		{"invalid additional information 30", []byte{0x5e}},
		{"indefinite-length uint", []byte{0x1f}},
		{"reserved simple value", []byte{0xf8, 0x1f}},
		{"wrong chunk type in indefinite byte string", []byte{0x5f, 0x61, 0x61, 0xff}},
		{"indefinite chunk in indefinite text string", []byte{0x7f, 0x7f, 0xff, 0xff}},
		{"invalid UTF-8", []byte{0x62, 0xff, 0xff}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tr := NewTokenReader(bytes.NewReader(tc.data))
			for {
				_, err := tr.Next()
				if err == nil {
					continue
				}
				if err == io.EOF {
					t.Fatalf("Next() on %x returned io.EOF, want syntax/semantic error", tc.data)
				}
				break
			}
		})
	}
}

func TestTokenTypeString(t *testing.T) {
	if TokenTypeMapStart.String() != "MapStart" {
		t.Errorf("TokenTypeMapStart.String() = %q", TokenTypeMapStart.String())
	}
	if TokenTypeInvalid.String() != "Invalid" {
		t.Errorf("TokenTypeInvalid.String() = %q", TokenTypeInvalid.String())
	}
}
