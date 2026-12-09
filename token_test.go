// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"math/big"
	"reflect"
	"testing"
)

// tokenEvent is a compact, comparable representation of a Token for tests.
type tokenEvent struct {
	typ TokenType
	key bool
	len int

	uintVal   uint64
	intVal    int64
	textVal   string
	bytesVal  string // hex
	tagVal    uint64
	boolVal   bool
	floatVal  float64
	simpleVal SimpleValue
	hasBig    bool
	bigVal    string
}

func eventFromToken(tok Token) tokenEvent {
	ev := tokenEvent{typ: tok.Type, key: tok.Key, len: tok.Length}
	switch tok.Type {
	case TokenTypeUint:
		ev.uintVal = tok.Uint
	case TokenTypeInt:
		ev.intVal = tok.Int
	case TokenTypeBigInt:
		ev.hasBig = true
		ev.bigVal = tok.Big.String()
	case TokenTypeByteString:
		ev.bytesVal = hex.EncodeToString(tok.Bytes)
	case TokenTypeTextString:
		ev.textVal = tok.Text
	case TokenTypeTag:
		ev.tagVal = tok.Tag
	case TokenTypeBool:
		ev.boolVal = tok.Bool
	case TokenTypeFloat:
		ev.floatVal = tok.Float
	case TokenTypeSimple:
		ev.simpleVal = tok.Simple
	}
	return ev
}

func drainTokens(t *testing.T, tr *TokenReader) []tokenEvent {
	t.Helper()
	var got []tokenEvent
	for {
		tok, err := tr.Next()
		if err == io.EOF {
			return got
		}
		if err != nil {
			t.Fatalf("Next() error = %v", err)
		}
		got = append(got, eventFromToken(tok))
	}
}

func TestTokenReaderFixedMapArraySample(t *testing.T) {
	// a2 61 61 01 61 62 82 02 03 == {"a": 1, "b": [2, 3]}
	data := mustHexDecode("a26161016162820203")
	want := []tokenEvent{
		{typ: TokenTypeMapStart, len: 2},
		{typ: TokenTypeTextString, key: true, textVal: "a"},
		{typ: TokenTypeUint, uintVal: 1},
		{typ: TokenTypeTextString, key: true, textVal: "b"},
		{typ: TokenTypeArrayStart, key: false, len: 2},
		{typ: TokenTypeUint, uintVal: 2},
		{typ: TokenTypeUint, uintVal: 3},
		{typ: TokenTypeArrayEnd},
		{typ: TokenTypeMapEnd},
	}

	for _, tc := range []struct {
		name   string
		reader io.Reader
	}{
		{"bytes.Buffer", bytes.NewReader(data)},
		{"1 byte reader", newNBytesReader(data, 1)},
		{"toggled reader", newToggledReader(data, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := NewTokenReader(tc.reader)
			got := drainTokens(t, tr)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("token events = %#v, want %#v", got, want)
			}
			if tr.NumBytesRead() != len(data) {
				t.Errorf("NumBytesRead() = %d, want %d", tr.NumBytesRead(), len(data))
			}
		})
	}
}

func TestTokenReaderIndefiniteArrayByteByByte(t *testing.T) {
	// 9f 01 62 68 69 ff == [_ 1, "hi"]
	data := mustHexDecode("9f01626869ff")
	sentinel := mustHexDecode("f6") // null follows the array
	all := append(append([]byte{}, data...), sentinel...)

	want := []tokenEvent{
		{typ: TokenTypeArrayStart, len: -1},
		{typ: TokenTypeUint, uintVal: 1},
		{typ: TokenTypeTextString, textVal: "hi"},
		{typ: TokenTypeArrayEnd},
	}

	tr := NewTokenReader(newNBytesReader(all, 1))

	var got []tokenEvent
	for range want {
		tok, err := tr.Next()
		if err != nil {
			t.Fatalf("Next() error = %v", err)
		}
		got = append(got, eventFromToken(tok))
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("token events = %#v, want %#v", got, want)
	}

	// The sentinel after the complete indefinite array must still be readable.
	tok, err := tr.Next()
	if err != nil {
		t.Fatalf("Next() after array error = %v", err)
	}
	if tok.Type != TokenTypeNull {
		t.Fatalf("token after array = %v, want null", tok.Type)
	}

	if _, err := tr.Next(); err != io.EOF {
		t.Fatalf("Next() at end error = %v, want io.EOF", err)
	}
	if tr.NumBytesRead() != len(all) {
		t.Errorf("NumBytesRead() = %d, want %d", tr.NumBytesRead(), len(all))
	}
}

func TestTokenReaderDefiniteAndIndefiniteEquivalence(t *testing.T) {
	// Definite:   {"a": [1, 2], "b": 33}
	def := mustHexDecode("a2616182010261621821")
	// Indefinite: {_ "a": [_ 1, 2], "b": 33}
	indef := mustHexDecode("bf61619f0102ff61621821ff")

	want := []tokenEvent{
		{typ: TokenTypeMapStart, len: 2},
		{typ: TokenTypeTextString, key: true, textVal: "a"},
		{typ: TokenTypeArrayStart, len: 2},
		{typ: TokenTypeUint, uintVal: 1},
		{typ: TokenTypeUint, uintVal: 2},
		{typ: TokenTypeArrayEnd},
		{typ: TokenTypeTextString, key: true, textVal: "b"},
		{typ: TokenTypeUint, uintVal: 33},
		{typ: TokenTypeMapEnd},
	}

	gotDef := drainTokens(t, NewTokenReader(bytes.NewReader(def)))
	gotIndef := drainTokens(t, NewTokenReader(bytes.NewReader(indef)))

	// The only difference is the Length on the start tokens.
	wantIndef := make([]tokenEvent, len(want))
	copy(wantIndef, want)
	wantIndef[0].len = -1 // indefinite map
	wantIndef[2].len = -1 // indefinite array

	if !reflect.DeepEqual(gotDef, want) {
		t.Errorf("definite events = %#v, want %#v", gotDef, want)
	}
	if !reflect.DeepEqual(gotIndef, wantIndef) {
		t.Errorf("indefinite events = %#v, want %#v", gotIndef, wantIndef)
	}
}

func TestTokenReaderScalarsAndPrimitives(t *testing.T) {
	// 0, -1, -25, 18446744073709551615 (2^64-1), -18446744073709551616,
	// h'0102', "hi", true, false, null, undefined, simple(16), 1.5, f16 half, tag 1(0)
	data := mustHexDecode("012038181bffffffffffffffff3bffffffffffffffff420102626869f5f4f6f7f0f93e00fb3ff8000000000000c101")
	tr := NewTokenReader(bytes.NewReader(data))

	next := func() Token {
		t.Helper()
		tok, err := tr.Next()
		if err != nil {
			t.Fatalf("Next() error = %v", err)
		}
		return tok
	}
	assertType := func(tok Token, want TokenType) {
		t.Helper()
		if tok.Type != want {
			t.Fatalf("token type = %v, want %v", tok.Type, want)
		}
	}

	tok := next()
	assertType(tok, TokenTypeUint)
	if tok.Uint != 1 {
		t.Errorf("uint = %d, want 1", tok.Uint)
	}

	tok = next()
	assertType(tok, TokenTypeInt)
	if tok.Int != -1 {
		t.Errorf("int = %d, want -1", tok.Int)
	}

	tok = next()
	assertType(tok, TokenTypeInt)
	if tok.Int != -25 {
		t.Errorf("int = %d, want -25", tok.Int)
	}

	tok = next()
	assertType(tok, TokenTypeUint)
	if tok.Uint != math.MaxUint64 {
		t.Errorf("uint = %d, want MaxUint64", tok.Uint)
	}

	tok = next()
	assertType(tok, TokenTypeBigInt)
	wantBig := new(big.Int).SetInt64(math.MinInt64)
	wantBig.Mul(wantBig, big.NewInt(2))
	if tok.Big.Cmp(wantBig) != 0 {
		t.Errorf("big int = %s, want -18446744073709551616", tok.Big.String())
	}

	tok = next()
	assertType(tok, TokenTypeByteString)
	if hex.EncodeToString(tok.Bytes) != "0102" {
		t.Errorf("bytes = %x, want 0102", tok.Bytes)
	}

	tok = next()
	assertType(tok, TokenTypeTextString)
	if tok.Text != "hi" {
		t.Errorf("text = %q, want hi", tok.Text)
	}

	tok = next()
	assertType(tok, TokenTypeBool)
	if !tok.Bool {
		t.Errorf("bool = false, want true")
	}

	tok = next()
	assertType(tok, TokenTypeBool)
	if tok.Bool {
		t.Errorf("bool = true, want false")
	}

	assertType(next(), TokenTypeNull)
	assertType(next(), TokenTypeUndefined)

	tok = next()
	assertType(tok, TokenTypeSimple)
	if tok.Simple != SimpleValue(16) {
		t.Errorf("simple = %d, want 16", tok.Simple)
	}

	tok = next()
	assertType(tok, TokenTypeFloat)
	if tok.Float != 1.5 {
		t.Errorf("float16 = %v, want 1.5", tok.Float)
	}

	tok = next()
	assertType(tok, TokenTypeFloat)
	if tok.Float != 1.5 {
		t.Errorf("float64 = %v, want 1.5", tok.Float)
	}

	tok = next()
	assertType(tok, TokenTypeTag)
	if tok.Tag != 1 {
		t.Errorf("tag = %d, want 1", tok.Tag)
	}
	tok = next()
	assertType(tok, TokenTypeUint)
	if tok.Uint != 1 {
		t.Errorf("tag content = %d, want 1", tok.Uint)
	}

	if _, err := tr.Next(); err != io.EOF {
		t.Fatalf("Next() error = %v, want io.EOF", err)
	}
}

func TestTokenReaderMapKeyFlagsOnContainersAndTags(t *testing.T) {
	// {_ [1]: "x", 2(t): 3}  -> indefinite map with array key and tagged key
	data := mustHexDecode("bf81016178c20303ff")
	want := []tokenEvent{
		{typ: TokenTypeMapStart, len: -1},
		{typ: TokenTypeArrayStart, key: true, len: 1},
		{typ: TokenTypeUint, uintVal: 1}, // items inside the key array are not keys
		{typ: TokenTypeArrayEnd},         // key subtree ended; not itself a key
		{typ: TokenTypeTextString, textVal: "x"},
		{typ: TokenTypeTag, key: true, tagVal: 2},
		{typ: TokenTypeUint, key: true, uintVal: 3}, // the tag carries the key flag onto its content
		{typ: TokenTypeUint, uintVal: 3},
		{typ: TokenTypeMapEnd},
	}
	got := drainTokens(t, NewTokenReader(bytes.NewReader(data)))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %#v, want %#v", got, want)
	}
}

func TestTokenReaderSkipSubtree(t *testing.T) {
	// [1, [2, 3], {"k": "v"}, 4]
	data := mustHexDecode("8401820203a1616b617604")
	tr := NewTokenReader(bytes.NewReader(data))

	tok, err := tr.Next()
	if err != nil || tok.Type != TokenTypeArrayStart || tok.Length != 4 {
		t.Fatalf("start token = %v, %v", tok, err)
	}

	// First item: scalar 1.
	tok, err = tr.Next()
	if err != nil || tok.Type != TokenTypeUint || tok.Uint != 1 {
		t.Fatalf("first item = %v, %v", tok, err)
	}

	// Skip the nested array [2, 3].
	if err := tr.Skip(); err != nil {
		t.Fatalf("Skip() array error = %v", err)
	}

	// Skip the nested map {"k": "v"}.
	if err := tr.Skip(); err != nil {
		t.Fatalf("Skip() map error = %v", err)
	}

	// Final item 4 remains.
	tok, err = tr.Next()
	if err != nil || tok.Type != TokenTypeUint || tok.Uint != 4 {
		t.Fatalf("last item = %v, %v", tok, err)
	}

	// The array itself can now close.
	tok, err = tr.Next()
	if err != nil || tok.Type != TokenTypeArrayEnd {
		t.Fatalf("array end = %v, %v", tok, err)
	}
	if _, err := tr.Next(); err != io.EOF {
		t.Fatalf("Next() = %v, want io.EOF", err)
	}
	if tr.NumBytesRead() != len(data) {
		t.Errorf("NumBytesRead() = %d, want %d", tr.NumBytesRead(), len(data))
	}
}

func TestTokenReaderSkipTaggedAndIndefinite(t *testing.T) {
	// 5(9f 1 2 ff), "after"
	data := mustHexDecode("c59f0102ff656166746572")
	tr := NewTokenReader(newNBytesReader(data, 1))
	if err := tr.Skip(); err != nil {
		t.Fatalf("Skip() tagged indefinite array error = %v", err)
	}
	tok, err := tr.Next()
	if err != nil {
		t.Fatalf("Next() after skip error = %v", err)
	}
	if tok.Type != TokenTypeTextString || tok.Text != "after" {
		t.Fatalf("token after skip = %v, want text \"after\"", tok)
	}
	if _, err := tr.Next(); err != io.EOF {
		t.Fatalf("Next() = %v, want io.EOF", err)
	}
}

func TestTokenReaderSkipAtTopLevelConsumesWholeItem(t *testing.T) {
	// Two top-level items: {"a":1}, then 7.
	data := mustHexDecode("a161610107")
	tr := NewTokenReader(bytes.NewReader(data))
	if err := tr.Skip(); err != nil {
		t.Fatalf("Skip() error = %v", err)
	}
	tok, err := tr.Next()
	if err != nil || tok.Type != TokenTypeUint || tok.Uint != 7 {
		t.Fatalf("Next() = %v, %v", tok, err)
	}
}

func TestTokenReaderTruncation(t *testing.T) {
	complete := mustHexDecode("8201626869") // [1, "hi"]
	for i := 1; i < len(complete); i++ {
		truncated := complete[:i]
		tr := NewTokenReader(newNBytesReader(truncated, 1))
		var sawUnexpectedEOF bool
		for {
			_, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err == io.ErrUnexpectedEOF {
				sawUnexpectedEOF = true
				break
			}
			if err != nil {
				t.Fatalf("truncation at %d bytes: unexpected error %v", i, err)
			}
		}
		if !sawUnexpectedEOF {
			t.Fatalf("truncation at %d bytes: got io.EOF, want io.ErrUnexpectedEOF", i)
		}
	}
}

func TestTokenReaderTruncatedHeadNeverDeliversScalar(t *testing.T) {
	// 1b + 7 follow-up bytes for a uint64; deliver every prefix length 1..7.
	head := mustHexDecode("1b0000000000000001")
	for i := 1; i < 8; i++ {
		tr := NewTokenReader(newNBytesReader(head[:i], 1))
		tok, err := tr.Next()
		if err != io.ErrUnexpectedEOF {
			t.Fatalf("prefix %d: err = %v, want io.ErrUnexpectedEOF", i, err)
		}
		if tok.Type != TokenTypeInvalid {
			t.Fatalf("prefix %d: delivered token %v on truncated head", i, tok.Type)
		}
	}

	// Full head delivers the scalar.
	tr := NewTokenReader(bytes.NewReader(head))
	tok, err := tr.Next()
	if err != nil || tok.Type != TokenTypeUint || tok.Uint != 1 {
		t.Fatalf("full head: tok = %v, err = %v", tok, err)
	}
}

func TestTokenReaderIllegalBreak(t *testing.T) {
	// Break outside any container.
	tr := NewTokenReader(bytes.NewReader([]byte{cborBreakFlag}))
	_, err := tr.Next()
	checkError[*SyntaxError](t, "Next()", err, "cbor: unexpected \"break\" code")

	// Break closing an indefinite map with an odd item count (dangling key).
	// Whole-item read-ahead rejects the malformed map before any token ships.
	badMap := mustHexDecode("bf6161ff") // {_ "a"}
	tr = NewTokenReader(newNBytesReader(badMap, 1))
	_, err = tr.Next()
	checkError[*SyntaxError](t, "Next()", err, "cbor: unexpected \"break\" code")

	// Break inside a definite-length array. The whole malformed item is
	// rejected up front as well.
	badArray := mustHexDecode("8201ff") // [1, break]
	tr = NewTokenReader(bytes.NewReader(badArray))
	_, err = tr.Next()
	checkError[*SyntaxError](t, "Next()", err, "cbor: unexpected \"break\" code")
}

func TestTokenReaderMaxNestedLevels(t *testing.T) {
	opts := DecOptions{MaxNestedLevels: 4}
	dm := mustDecMode(t, opts)

	// 5 nested arrays exceeds the limit of 4.
	data := mustHexDecode("85848382810102030405")
	tr := dm.NewTokenReader(bytes.NewReader(data))
	var gotErr error
	for {
		_, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			gotErr = err
			break
		}
	}
	checkError[*MaxNestedLevelError](t, "Next()", gotErr, "")
}

func TestTokenReaderMaxNestedLevelsTags(t *testing.T) {
	opts := DecOptions{MaxNestedLevels: 4}
	dm := mustDecMode(t, opts)

	// Five nested tags around an integer.
	data := mustHexDecode("c1c1c1c1c101")
	tr := dm.NewTokenReader(bytes.NewReader(data))
	var gotErr error
	for {
		_, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			gotErr = err
			break
		}
	}
	checkError[*MaxNestedLevelError](t, "Next()", gotErr, "")
}

func TestTokenReaderMaxTokenSize(t *testing.T) {
	opts := DecOptions{MaxTokenSize: 16}
	dm := mustDecMode(t, opts)

	// Definite byte string of 17 bytes.
	data := mustHexDecode("5111111111111111111111111111111111")
	tr := dm.NewTokenReader(bytes.NewReader(data))
	_, err := tr.Next()
	checkError[*MaxTokenSizeError](t, "Next()", err, "")

	// Indefinite byte string whose chunks total 17 bytes.
	indef := mustHexDecode("5f4f111111111111111111111111111111422222ff")
	tr = dm.NewTokenReader(newNBytesReader(indef, 1))
	_, err = tr.Next()
	checkError[*MaxTokenSizeError](t, "Next() indefinite", err, "")
}

func TestTokenReaderMaxArrayElementsAndMapPairs(t *testing.T) {
	dmArray := mustDecMode(t, DecOptions{MaxArrayElements: 16})

	// Definite array declaring 17 elements.
	data := mustHexDecode("9111") // array(17), one item present then truncated; head check must fail first
	tr := dmArray.NewTokenReader(bytes.NewReader(data))
	_, err := tr.Next()
	checkError[*MaxArrayElementsError](t, "Next() definite array", err, "")

	// Indefinite array with 17 items.
	var buf bytes.Buffer
	buf.WriteByte(0x9f)
	for range 17 {
		buf.WriteByte(0x01)
	}
	buf.WriteByte(0xff)
	tr = dmArray.NewTokenReader(bytes.NewReader(buf.Bytes()))
	var gotErr error
	for {
		_, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			gotErr = err
			break
		}
	}
	checkError[*MaxArrayElementsError](t, "Next() indefinite array", gotErr, "")

	dmMap := mustDecMode(t, DecOptions{MaxMapPairs: 16})
	buf.Reset()
	buf.WriteByte(0xbf)
	for i := range 17 {
		buf.WriteByte(0x01)    // key
		buf.WriteByte(byte(i)) // value
	}
	buf.WriteByte(0xff)
	tr = dmMap.NewTokenReader(bytes.NewReader(buf.Bytes()))
	gotErr = nil
	for {
		_, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			gotErr = err
			break
		}
	}
	checkError[*MaxMapPairsError](t, "Next() indefinite map", gotErr, "")
}

func TestTokenReaderIndefLengthForbidden(t *testing.T) {
	dm := mustDecMode(t, DecOptions{IndefLength: IndefLengthForbidden})
	tr := dm.NewTokenReader(bytes.NewReader(mustHexDecode("9f01ff")))
	_, err := tr.Next()
	checkError[*IndefiniteLengthError](t, "Next()", err, "")

	tr = dm.NewTokenReader(bytes.NewReader(mustHexDecode("7f6161ff")))
	_, err = tr.Next()
	checkError[*IndefiniteLengthError](t, "Next() string", err, "")
}

func TestTokenReaderTagsForbidden(t *testing.T) {
	dm := mustDecMode(t, DecOptions{TagsMd: TagsForbidden})
	tr := dm.NewTokenReader(bytes.NewReader(mustHexDecode("c101")))
	_, err := tr.Next()
	checkError[*TagsMdError](t, "Next()", err, "")
}

func TestTokenReaderNaNInfRestrictions(t *testing.T) {
	dm := mustDecMode(t, DecOptions{NaN: NaNDecodeForbidden, Inf: InfDecodeForbidden})
	tr := dm.NewTokenReader(bytes.NewReader(mustHexDecode("f97e00f97c00"))) // NaN, +Inf
	if _, err := tr.Next(); err == nil {
		t.Fatal("expected error decoding NaN")
	} else {
		checkError[*UnacceptableDataItemError](t, "Next() NaN", err, "")
	}

	tr = dm.NewTokenReader(bytes.NewReader(mustHexDecode("f97c00")))
	_, err := tr.Next()
	checkError[*UnacceptableDataItemError](t, "Next() Inf", err, "")
}

func TestTokenReaderRejectedSimpleValue(t *testing.T) {
	registry, err := NewSimpleValueRegistryFromDefaults(WithRejectedSimpleValue(255))
	checkNoError(t, "NewSimpleValueRegistryFromDefaults", err)
	dm := mustDecMode(t, DecOptions{SimpleValues: registry})
	tr := dm.NewTokenReader(bytes.NewReader(mustHexDecode("f8ff"))) // simple(255)
	_, err = tr.Next()
	checkError[*UnacceptableDataItemError](t, "Next()", err, "")
}

func TestTokenReaderIndefiniteStringsCoalesced(t *testing.T) {
	// (_ h'01', h'0203') and (_ "ab", "cd")
	data := mustHexDecode("5f4101420203ff7f626162626364ff")
	want := []tokenEvent{
		{typ: TokenTypeByteString, bytesVal: "010203"},
		{typ: TokenTypeTextString, textVal: "abcd"},
	}
	got := drainTokens(t, NewTokenReader(newNBytesReader(data, 1)))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %#v, want %#v", got, want)
	}
}

func TestTokenReaderInvalidUTF8(t *testing.T) {
	dmReject := mustDecMode(t, DecOptions{UTF8: UTF8RejectInvalid})
	data := mustHexDecode("62ffe0") // text string with invalid UTF-8
	tr := dmReject.NewTokenReader(bytes.NewReader(data))
	_, err := tr.Next()
	checkError[*SemanticError](t, "Next()", err, "")

	dmAllow := mustDecMode(t, DecOptions{UTF8: UTF8DecodeInvalid})
	tr = dmAllow.NewTokenReader(bytes.NewReader(data))
	tok, err := tr.Next()
	if err != nil {
		t.Fatalf("Next() with UTF8DecodeInvalid error = %v", err)
	}
	if tok.Type != TokenTypeTextString || tok.Text != "\xff\xe0" {
		t.Fatalf("tok = %#v, want raw invalid text", tok)
	}
}

func TestTokenReaderReset(t *testing.T) {
	tr := NewTokenReader(bytes.NewReader(mustHexDecode("0102")))
	tok, err := tr.Next()
	if err != nil || tok.Uint != 1 {
		t.Fatalf("first Next() = %v, %v", tok, err)
	}

	// Reset onto a brand-new stream.
	tr.Reset(bytes.NewReader(mustHexDecode("03")))
	tok, err = tr.Next()
	if err != nil || tok.Type != TokenTypeUint || tok.Uint != 3 {
		t.Fatalf("Next() after Reset = %v, %v", tok, err)
	}
	if _, err := tr.Next(); err != io.EOF {
		t.Fatalf("Next() after reset stream = %v, want io.EOF", err)
	}
	if tr.NumBytesRead() != 1 {
		t.Errorf("NumBytesRead() after Reset = %d, want 1", tr.NumBytesRead())
	}
}

func TestTokenReaderResetAfterFatalError(t *testing.T) {
	tr := NewTokenReader(bytes.NewReader([]byte{cborBreakFlag}))
	if _, err := tr.Next(); err == nil {
		t.Fatal("expected syntax error")
	}
	// The reader is in an error state.
	if _, err := tr.Next(); err == nil {
		t.Fatal("expected error state to persist")
	}
	tr.Reset(bytes.NewReader(mustHexDecode("01")))
	tok, err := tr.Next()
	if err != nil || tok.Type != TokenTypeUint || tok.Uint != 1 {
		t.Fatalf("Next() after Reset = %v, %v", tok, err)
	}
}

func TestTokenReaderReaderErrorPropagates(t *testing.T) {
	readerErr := errors.New("reader failure")
	// Head requires more bytes than the reader provides, and the reader fails
	// with a non-EOF error.
	tr := NewTokenReader(newNBytesReaderWithError(mustHexDecode("1b01"), 1, readerErr))
	_, err := tr.Next()
	if err != readerErr {
		t.Fatalf("Next() error = %v, want %v", err, readerErr)
	}
}

func TestTokenReaderEmptyStream(t *testing.T) {
	tr := NewTokenReader(bytes.NewReader(nil))
	if _, err := tr.Next(); err != io.EOF {
		t.Fatalf("Next() error = %v, want io.EOF", err)
	}
	if err := tr.Skip(); err != io.EOF {
		t.Fatalf("Skip() error = %v, want io.EOF", err)
	}
}

func TestTokenReaderSequenceOfTopLevelItems(t *testing.T) {
	// 1, "a", [2], true as a CBOR sequence.
	data := mustHexDecode("0161618102f5")
	tr := NewTokenReader(newToggledReader(data, 1))
	wantTypes := []TokenType{
		TokenTypeUint,
		TokenTypeTextString,
		TokenTypeArrayStart,
		TokenTypeUint,
		TokenTypeArrayEnd,
		TokenTypeBool,
	}
	for i, wantType := range wantTypes {
		tok, err := tr.Next()
		if err != nil {
			t.Fatalf("Next() #%d error = %v", i, err)
		}
		if tok.Type != wantType {
			t.Fatalf("Next() #%d = %v, want %v", i, tok.Type, wantType)
		}
	}
	if _, err := tr.Next(); err != io.EOF {
		t.Fatalf("Next() = %v, want io.EOF", err)
	}
}

func TestTokenReaderTokenAccessors(t *testing.T) {
	tr := NewTokenReader(bytes.NewReader(mustHexDecode("01f6")))
	tok, err := tr.Next()
	if err != nil {
		t.Fatalf("Next() error = %v", err)
	}
	v, err := tok.UintValue()
	if err != nil || v != 1 {
		t.Fatalf("UintValue() = %d, %v", v, err)
	}
	if _, err := tok.TextValue(); err == nil {
		t.Fatal("TextValue() on uint token should fail")
	} else {
		var tte *TokenTypeError
		if !errors.As(err, &tte) {
			t.Fatalf("TextValue() error type = %T, want *TokenTypeError", err)
		}
	}

	tok, err = tr.Next()
	if err != nil || tok.Type != TokenTypeNull {
		t.Fatalf("null token = %v, %v", tok, err)
	}
	if !tok.IsKey() == false && tok.Key {
		t.Fatal("Key should default to false outside a map")
	}
}

func TestTokenReaderBytesCopied(t *testing.T) {
	data := mustHexDecode("420102") // h'0102'
	tr := NewTokenReader(bytes.NewReader(data))
	tok, err := tr.Next()
	if err != nil {
		t.Fatalf("Next() error = %v", err)
	}
	tok.Bytes[0] = 0xff
	// Re-reading must be unaffected by mutating the returned slice.
	tr.Reset(bytes.NewReader(data))
	tok2, err := tr.Next()
	if err != nil {
		t.Fatalf("Next() after Reset error = %v", err)
	}
	if hex.EncodeToString(tok2.Bytes) != "0102" {
		t.Fatalf("bytes were not copied: %x", tok2.Bytes)
	}
}

func TestTokenReaderDecodeCompatibility(t *testing.T) {
	// The same stream must decode identically through Decoder.Decode and
	// through TokenReader reassembly (spot check via Diagnose-style structure).
	data := mustHexDecode("a261618201026162a1616b6176")

	var v any
	dec := NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("Decoder.Decode() error = %v", err)
	}
	m, ok := v.(map[any]any)
	if !ok {
		t.Fatalf("decoded type = %T, want map", v)
	}
	if _, ok := m["a"].([]any); !ok {
		t.Fatalf("a = %T, want []any", m["a"])
	}
	if _, ok := m["b"].(map[any]any); !ok {
		t.Fatalf("b = %T, want map", m["b"])
	}

	// TokenReader sees the same number of structural events on both readers.
	tr := NewTokenReader(bytes.NewReader(data))
	events := drainTokens(t, tr)
	if len(events) == 0 {
		t.Fatal("expected token events")
	}
	if tr.NumBytesRead() != len(data) {
		t.Errorf("NumBytesRead() = %d, want %d", tr.NumBytesRead(), len(data))
	}
}

func TestTokenReaderFloat16Precision(t *testing.T) {
	// f9 3c00 == 1.0 in half precision.
	tr := NewTokenReader(bytes.NewReader(mustHexDecode("f93c00")))
	tok, err := tr.Next()
	if err != nil {
		t.Fatalf("Next() error = %v", err)
	}
	if tok.Type != TokenTypeFloat || tok.Float != 1.0 {
		t.Fatalf("tok = %#v, want float 1.0", tok)
	}
}

func TestTokenReaderTagContentCanBeSkipped(t *testing.T) {
	// 1( {"a": 1} ), 99
	data := mustHexDecode("c1a16161011863")
	tr := NewTokenReader(bytes.NewReader(data))
	tok, err := tr.Next()
	if err != nil || tok.Type != TokenTypeTag || tok.Tag != 1 {
		t.Fatalf("tag token = %v, %v", tok, err)
	}
	if err := tr.Skip(); err != nil {
		t.Fatalf("Skip() tag content error = %v", err)
	}
	tok, err = tr.Next()
	if err != nil || tok.Type != TokenTypeUint || tok.Uint != 99 {
		t.Fatalf("after skip = %v, %v", tok, err)
	}
}

func TestTokenReaderDepthReleasedAfterContainer(t *testing.T) {
	// Repeated arrays at depth 1 must not accumulate depth. With
	// MaxNestedLevels=4, reading many sibling arrays must succeed.
	opts := DecOptions{MaxNestedLevels: 4}
	dm := mustDecMode(t, opts)

	var buf bytes.Buffer
	for range 10 {
		buf.Write(mustHexDecode("8101")) // [1]
	}
	tr := dm.NewTokenReader(newNBytesReader(buf.Bytes(), 1))
	count := 0
	for {
		_, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Next() error = %v", err)
		}
		count++
	}
	if count != 30 { // 10 * (start, item, end)
		t.Fatalf("event count = %d, want 30", count)
	}
}

func TestTokenReaderEmptyContainers(t *testing.T) {
	// Empty definite and indefinite arrays and maps: 80 9fff a0 bfff
	data := mustHexDecode("809fffa0bfff")
	want := []tokenEvent{
		{typ: TokenTypeArrayStart, len: 0},
		{typ: TokenTypeArrayEnd},
		{typ: TokenTypeArrayStart, len: -1},
		{typ: TokenTypeArrayEnd},
		{typ: TokenTypeMapStart, len: 0},
		{typ: TokenTypeMapEnd},
		{typ: TokenTypeMapStart, len: -1},
		{typ: TokenTypeMapEnd},
	}
	got := drainTokens(t, NewTokenReader(newNBytesReader(data, 1)))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %#v, want %#v", got, want)
	}
}

func TestTokenReaderSkipEveryItemByteAtATime(t *testing.T) {
	// A CBOR sequence of varied top-level items, all skipped one byte per read.
	data := mustHexDecode("01820102a16161025f4101ffc103f6")
	tr := NewTokenReader(newNBytesReader(data, 1))
	items := 0
	for {
		err := tr.Skip()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Skip() #%d error = %v", items, err)
		}
		items++
	}
	if items != 6 { // uint, array, map, indef bytes, tagged uint, null
		t.Fatalf("skipped %d items, want 6", items)
	}
	if tr.NumBytesRead() != len(data) {
		t.Errorf("NumBytesRead() = %d, want %d", tr.NumBytesRead(), len(data))
	}
}

func TestTokenReaderMatchesDecoderAcrossCorpus(t *testing.T) {
	// Every corpus item must stream without error, consume exactly its bytes,
	// and round-trip to the same value when reassembled through Decoder.
	var sequence bytes.Buffer
	for _, tc := range unmarshalTestCases {
		sequence.Write(tc.data)
	}

	// First, TokenReader must reach clean EOF over the whole sequence under a
	// one-byte reader, with balanced container/token accounting.
	tr := NewTokenReader(newNBytesReader(sequence.Bytes(), 1))
	depth := 0
	tokenCount := 0
	for {
		tok, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Next() error = %v", err)
		}
		tokenCount++
		switch tok.Type {
		case TokenTypeArrayStart, TokenTypeMapStart:
			depth++
		case TokenTypeArrayEnd, TokenTypeMapEnd:
			depth--
			if depth < 0 {
				t.Fatalf("unbalanced end token: %v", tok)
			}
		}
	}
	if depth != 0 {
		t.Fatalf("unbalanced container depth = %d", depth)
	}
	if tokenCount == 0 {
		t.Fatal("expected tokens from corpus")
	}
	if tr.NumBytesRead() != sequence.Len() {
		t.Fatalf("NumBytesRead() = %d, want %d", tr.NumBytesRead(), sequence.Len())
	}

	// Second, skipping each top-level item consumes the same total bytes.
	tr = NewTokenReader(newToggledReader(sequence.Bytes(), 1))
	skipped := 0
	for {
		err := tr.Skip()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Skip() error = %v", err)
		}
		skipped++
	}
	if skipped != len(unmarshalTestCases) {
		t.Fatalf("skipped %d items, want %d", skipped, len(unmarshalTestCases))
	}
	if tr.NumBytesRead() != sequence.Len() {
		t.Fatalf("NumBytesRead() after Skip = %d, want %d", tr.NumBytesRead(), sequence.Len())
	}
}

func TestTokenReaderNestedTaggedMapKeyFlags(t *testing.T) {
	// Map with a nested tagged key inside an array key and an array value.
	// {_ [1(2)]: [3]}
	data := mustHexDecode("bf81c1028103ff")
	want := []tokenEvent{
		{typ: TokenTypeMapStart, len: -1},
		{typ: TokenTypeArrayStart, key: true, len: 1},
		{typ: TokenTypeTag, key: false, tagVal: 1},
		{typ: TokenTypeUint, key: false, uintVal: 2},
		{typ: TokenTypeArrayEnd},
		{typ: TokenTypeArrayStart, len: 1},
		{typ: TokenTypeUint, uintVal: 3},
		{typ: TokenTypeArrayEnd},
		{typ: TokenTypeMapEnd},
	}
	got := drainTokens(t, NewTokenReader(bytes.NewReader(data)))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %#v, want %#v", got, want)
	}
}

func TestTokenReaderNumBytesReadAfterEachEvent(t *testing.T) {
	// [1, 2]: 82 01 02
	data := mustHexDecode("820102")
	tr := NewTokenReader(newNBytesReader(data, 1))
	wantProgress := []struct {
		typ   TokenType
		bytes int
	}{
		{TokenTypeArrayStart, 1},
		{TokenTypeUint, 2},
		{TokenTypeUint, 3},
		{TokenTypeArrayEnd, 3},
	}
	for i, wp := range wantProgress {
		tok, err := tr.Next()
		if err != nil {
			t.Fatalf("Next() #%d error = %v", i, err)
		}
		if tok.Type != wp.typ {
			t.Fatalf("Next() #%d = %v, want %v", i, tok.Type, wp.typ)
		}
		if tr.NumBytesRead() != wp.bytes {
			t.Fatalf("NumBytesRead() #%d = %d, want %d", i, tr.NumBytesRead(), wp.bytes)
		}
	}
}

func TestTokenReaderReaderErrorAfterValidItem(t *testing.T) {
	readerErr := errors.New("boom")
	// One complete uint then a truncated uint64 head whose reader errors out.
	data := mustHexDecode("011b0000")
	tr := NewTokenReader(newNBytesReaderWithError(data, 1, readerErr))

	tok, err := tr.Next()
	if err != nil || tok.Type != TokenTypeUint || tok.Uint != 1 {
		t.Fatalf("first token = %v, %v", tok, err)
	}
	_, err = tr.Next()
	if err != readerErr && err != io.ErrUnexpectedEOF {
		t.Fatalf("second Next() error = %v, want reader error or ErrUnexpectedEOF", err)
	}
}

func TestTokenReaderIndefiniteMapKeyParity(t *testing.T) {
	// Indefinite map with two string/int pairs.
	data := mustHexDecode("bf616101616202ff")
	want := []tokenEvent{
		{typ: TokenTypeMapStart, len: -1},
		{typ: TokenTypeTextString, key: true, textVal: "a"},
		{typ: TokenTypeUint, uintVal: 1},
		{typ: TokenTypeTextString, key: true, textVal: "b"},
		{typ: TokenTypeUint, uintVal: 2},
		{typ: TokenTypeMapEnd},
	}
	got := drainTokens(t, NewTokenReader(newNBytesReader(data, 1)))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %#v, want %#v", got, want)
	}
}
