// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/big"
	"reflect"
	"testing"
)

// TestIntDecConvertJSONNumberScalars verifies that IntDecConvertJSONNumber
// decodes every CBOR integer in an untyped (any) destination to an exact
// decimal json.Number, including 64-bit boundary values and bignums.
func TestIntDecConvertJSONNumberScalars(t *testing.T) {
	dm := mustDecMode(t, DecOptions{IntDec: IntDecConvertJSONNumber})

	// data is the encoded CBOR integer; want is the exact decimal text that
	// the resulting json.Number must contain.
	testCases := []struct {
		name string
		data []byte
		want string
	}{
		// CBOR unsigned integers (major type 0).
		{name: "zero", data: mustHexDecode("00"), want: "0"},
		{name: "small positive", data: mustHexDecode("182a"), want: "42"},
		{name: "positive 1000000", data: mustHexDecode("1a000f4240"), want: "1000000"},
		{
			name: "2^53+1 beyond float64 exact integer range",
			data: mustHexDecode("1b0020000000000001"),
			want: "9007199254740993",
		},
		{
			name: "math.MaxInt64",
			data: mustHexDecode("1b7fffffffffffffff"),
			want: "9223372036854775807",
		},
		{
			name: "math.MaxUint64",
			data: mustHexDecode("1bffffffffffffffff"),
			want: "18446744073709551615",
		},

		// CBOR negative integers (major type 1), represented value is -1-argument.
		{name: "negative one", data: mustHexDecode("20"), want: "-1"},
		{name: "negative 1000", data: mustHexDecode("3903e7"), want: "-1000"},
		{
			name: "negative math.MinInt64",
			data: mustHexDecode("3b7fffffffffffffff"), // argument math.MaxInt64
			want: "-9223372036854775808",
		},
		{
			name: "negative below math.MinInt64",
			data: mustHexDecode("3b8000000000000000"), // argument 2^63
			want: "-9223372036854775809",
		},
		{
			name: "negative -2^64",
			data: mustHexDecode("3bffffffffffffffff"), // argument math.MaxUint64
			want: "-18446744073709551616",
		},

		// CBOR bignum tags 2 (unsigned) and 3 (negative).
		{
			name: "unsigned bignum 2^64 (tag 2)",
			data: mustHexDecode("c249010000000000000000"),
			want: "18446744073709551616",
		},
		{
			name: "negative bignum -2^64-1 (tag 3)",
			data: mustHexDecode("c349010000000000000000"),
			want: "-18446744073709551617",
		},
		{
			name: "128-bit unsigned bignum (tag 2)",
			data: mustHexDecode("c2500123456789abcdef0123456789abcdef"),
			want: new(big.Int).SetBytes(mustHexDecode("0123456789abcdef0123456789abcdef")).String(),
		},
		{
			name: "128-bit negative bignum (tag 3)",
			data: mustHexDecode("c3500123456789abcdef0123456789abcdef"),
			want: negativeBignumBytes(mustHexDecode("0123456789abcdef0123456789abcdef")).String(),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var v any
			if err := unmarshalWithDM(t, dm, tc.data, &v); err != nil {
				t.Fatalf("Unmarshal(%x) unexpected error: %v", tc.data, err)
			}
			n, ok := v.(json.Number)
			if !ok {
				t.Fatalf("Unmarshal(%x) returned %T (%#v), want json.Number", tc.data, v, v)
			}
			if string(n) != tc.want {
				t.Fatalf("json.Number = %q, want %q", n, tc.want)
			}
		})
	}
}

// TestIntDecConvertJSONNumberFloatsKeepSemantics verifies that CBOR floating
// point values are not converted to json.Number in the new mode.
func TestIntDecConvertJSONNumberFloatsKeepSemantics(t *testing.T) {
	dm := mustDecMode(t, DecOptions{IntDec: IntDecConvertJSONNumber})

	testCases := []struct {
		name string
		data []byte
		want float64
	}{
		{name: "float16 1.0", data: mustHexDecode("f93c00"), want: 1.0},
		{name: "float32 1.0", data: mustHexDecode("fa3f800000"), want: 1.0},
		{name: "float64 1.0", data: mustHexDecode("fb3ff0000000000000"), want: 1.0},
		{name: "float64 2^53 stays float64", data: mustHexDecode("fb4340000000000000"), want: 9007199254740992.0},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var v any
			if err := unmarshalWithDM(t, dm, tc.data, &v); err != nil {
				t.Fatalf("Unmarshal(%x) unexpected error: %v", tc.data, err)
			}
			f, ok := v.(float64)
			if !ok {
				t.Fatalf("Unmarshal(%x) returned %T (%#v), want float64", tc.data, v, v)
			}
			if f != tc.want {
				t.Fatalf("float64 = %v, want %v", f, tc.want)
			}
		})
	}
}

// TestIntDecConvertJSONNumberDefaultMode verifies that the default mode is
// unchanged: the 2^53+1 CBOR integer still decodes to uint64.
func TestIntDecConvertJSONNumberDefaultMode(t *testing.T) {
	data := mustHexDecode("1b0020000000000001") // 2^53+1

	// Package-level Unmarshal uses the default DecOptions.
	var v any
	if err := Unmarshal(data, &v); err != nil {
		t.Fatalf("default Unmarshal unexpected error: %v", err)
	}
	got, ok := v.(uint64)
	if !ok {
		t.Fatalf("default Unmarshal returned %T (%#v), want uint64", v, v)
	}
	if want := uint64(9007199254740993); got != want {
		t.Fatalf("default uint64 = %d, want %d", got, want)
	}

	// Explicit IntDecConvertNone behaves the same.
	dmDefault := mustDecMode(t, DecOptions{IntDec: IntDecConvertNone})
	var vNone any
	if err := unmarshalWithDM(t, dmDefault, data, &vNone); err != nil {
		t.Fatalf("IntDecConvertNone Unmarshal unexpected error: %v", err)
	}
	if got, ok := vNone.(uint64); !ok || got != 9007199254740993 {
		t.Fatalf("IntDecConvertNone returned %T (%#v), want uint64(9007199254740993)", vNone, vNone)
	}

	// The new mode produces the exact decimal json.Number.
	dmNumber := mustDecMode(t, DecOptions{IntDec: IntDecConvertJSONNumber})
	var vNumber any
	if err := unmarshalWithDM(t, dmNumber, data, &vNumber); err != nil {
		t.Fatalf("IntDecConvertJSONNumber Unmarshal unexpected error: %v", err)
	}
	wantNumber := json.Number("9007199254740993")
	if !reflect.DeepEqual(vNumber, wantNumber) {
		t.Fatalf("new mode returned %#v (%T), want %#v (%T)", vNumber, vNumber, wantNumber, wantNumber)
	}

	// The json.Number flows through encoding/json as a raw number literal.
	jsonData, err := json.Marshal(vNumber)
	if err != nil {
		t.Fatalf("json.Marshal(json.Number) unexpected error: %v", err)
	}
	if string(jsonData) != "9007199254740993" {
		t.Fatalf("json.Marshal(json.Number) = %s, want 9007199254740993 (unquoted)", jsonData)
	}
}

// TestIntDecConvertJSONNumberContainers verifies that negative integers and
// bignums co-located in nested arrays and maps all become exact json.Number
// values, while strings and floats keep their types.
func TestIntDecConvertJSONNumberContainers(t *testing.T) {
	bigPos, okPos := new(big.Int).SetString("123456789012345678901234567890", 10)
	if !okPos {
		t.Fatal("failed to parse positive bignum fixture")
	}
	bigNeg, okNeg := new(big.Int).SetString("-9223372036854775809", 10)
	if !okNeg {
		t.Fatal("failed to parse negative bignum fixture")
	}
	big2Pow64 := new(big.Int).Lsh(big.NewInt(1), 64)

	payload := []any{
		int64(-1),
		uint64(9007199254740993), // 2^53+1
		bigPos,
		[]any{bigNeg, big2Pow64},
		map[any]any{
			uint64(7): int64(-7),
			"name":    "gopher",
			"big":     bigPos,
		},
		float64(1.5),
	}
	data, err := Marshal(payload)
	if err != nil {
		t.Fatalf("Marshal fixture unexpected error: %v", err)
	}

	dm := mustDecMode(t, DecOptions{IntDec: IntDecConvertJSONNumber})

	var got any
	if err := unmarshalWithDM(t, dm, data, &got); err != nil {
		t.Fatalf("Unmarshal container unexpected error: %v", err)
	}

	want := []any{
		json.Number("-1"),
		json.Number("9007199254740993"),
		json.Number("123456789012345678901234567890"),
		[]any{
			json.Number("-9223372036854775809"),
			json.Number("18446744073709551616"),
		},
		map[any]any{
			json.Number("7"): json.Number("-7"),
			"name":           "gopher",
			"big":            json.Number("123456789012345678901234567890"),
		},
		float64(1.5),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("container mismatch:\ngot:  %#v\nwant: %#v", got, want)
	}

	// The default mode on the same container still produces the mixed
	// int64/uint64/big.Int representation that motivates this option.
	dmDefault := mustDecMode(t, DecOptions{})
	var def any
	if err := dmDefault.Unmarshal(data, &def); err != nil {
		t.Fatalf("default Unmarshal container unexpected error: %v", err)
	}
	defArr, ok := def.([]any)
	if !ok {
		t.Fatalf("default container returned %T, want []any", def)
	}
	if _, isInt64 := defArr[0].(int64); !isInt64 {
		t.Errorf("default element 0 = %T (%#v), want int64", defArr[0], defArr[0])
	}
	if _, isUint64 := defArr[1].(uint64); !isUint64 {
		t.Errorf("default element 1 = %T (%#v), want uint64", defArr[1], defArr[1])
	}
	if _, isBigInt := defArr[2].(big.Int); !isBigInt {
		t.Errorf("default element 2 = %T (%#v), want big.Int", defArr[2], defArr[2])
	}
	inner, ok := defArr[3].([]any)
	if !ok {
		t.Fatalf("default nested array = %T, want []any", defArr[3])
	}
	if _, isBigInt := inner[0].(big.Int); !isBigInt {
		t.Errorf("default nested negative bignum = %T (%#v), want big.Int", inner[0], inner[0])
	}
	if _, isBigInt := inner[1].(big.Int); !isBigInt {
		t.Errorf("default nested positive bignum = %T (%#v), want big.Int", inner[1], inner[1])
	}
}

// TestIntDecConvertJSONNumberIndefiniteContainers verifies the mode also
// applies to indefinite-length arrays and maps.
func TestIntDecConvertJSONNumberIndefiniteContainers(t *testing.T) {
	dm := mustDecMode(t, DecOptions{IntDec: IntDecConvertJSONNumber})

	// Indefinite-length array: [2^53+1, -1, tag 2(2^64)].
	indefArray := mustHexDecode("9f" +
		"1b0020000000000001" +
		"20" +
		"c249010000000000000000" +
		"ff")
	var arr any
	if err := dm.Unmarshal(indefArray, &arr); err != nil {
		t.Fatalf("indefinite array Unmarshal unexpected error: %v", err)
	}
	wantArr := []any{
		json.Number("9007199254740993"),
		json.Number("-1"),
		json.Number("18446744073709551616"),
	}
	if !reflect.DeepEqual(arr, wantArr) {
		t.Fatalf("indefinite array = %#v, want %#v", arr, wantArr)
	}

	// Indefinite-length map: {1: 2^53+1, -1: tag 3(-2^64-1)}.
	indefMap := mustHexDecode("bf" +
		"01" +
		"1b0020000000000001" +
		"20" +
		"c349010000000000000000" +
		"ff")
	var m any
	if err := dm.Unmarshal(indefMap, &m); err != nil {
		t.Fatalf("indefinite map Unmarshal unexpected error: %v", err)
	}
	wantMap := map[any]any{
		json.Number("1"):  json.Number("9007199254740993"),
		json.Number("-1"): json.Number("-18446744073709551617"),
	}
	if !reflect.DeepEqual(m, wantMap) {
		t.Fatalf("indefinite map = %#v, want %#v", m, wantMap)
	}
}

// TestIntDecConvertJSONNumberDecoderMatchesUnmarshal verifies that the
// streaming Decoder and one-shot Unmarshal produce identical results in the
// new mode for consecutive CBOR items.
func TestIntDecConvertJSONNumberDecoderMatchesUnmarshal(t *testing.T) {
	dm := mustDecMode(t, DecOptions{IntDec: IntDecConvertJSONNumber})

	containerData, err := Marshal([]any{
		int64(-1),
		uint64(9007199254740993),
		[]any{mustBigInt("18446744073709551617")}, // 2^64+1 bignum
	})
	if err != nil {
		t.Fatalf("Marshal container unexpected error: %v", err)
	}
	scalarData := mustHexDecode("1b0020000000000001") // 2^53+1

	// Two consecutive CBOR data items in one stream.
	stream := bytes.NewReader(append(append([]byte{}, containerData...), scalarData...))
	dec := dm.NewDecoder(stream)

	var streamFirst any
	if err := dec.Decode(&streamFirst); err != nil {
		t.Fatalf("Decoder.Decode item 1 unexpected error: %v", err)
	}
	var streamSecond any
	if err := dec.Decode(&streamSecond); err != nil {
		t.Fatalf("Decoder.Decode item 2 unexpected error: %v", err)
	}
	var streamThird any
	if err := dec.Decode(&streamThird); !errors.Is(err, io.EOF) {
		t.Fatalf("Decoder.Decode item 3 error = %v, want io.EOF", err)
	}

	wantFirst := []any{
		json.Number("-1"),
		json.Number("9007199254740993"),
		[]any{json.Number("18446744073709551617")},
	}
	if !reflect.DeepEqual(streamFirst, wantFirst) {
		t.Fatalf("stream item 1 = %#v, want %#v", streamFirst, wantFirst)
	}
	if !reflect.DeepEqual(streamSecond, json.Number("9007199254740993")) {
		t.Fatalf("stream item 2 = %#v, want json.Number(\"9007199254740993\")", streamSecond)
	}

	// The same items decoded with Unmarshal must match the stream results.
	var unmarshalFirst any
	if err := dm.Unmarshal(containerData, &unmarshalFirst); err != nil {
		t.Fatalf("Unmarshal item 1 unexpected error: %v", err)
	}
	if !reflect.DeepEqual(unmarshalFirst, streamFirst) {
		t.Fatalf("Unmarshal item 1 (%#v) differs from Decoder item 1 (%#v)", unmarshalFirst, streamFirst)
	}
	var unmarshalSecond any
	if err := dm.Unmarshal(scalarData, &unmarshalSecond); err != nil {
		t.Fatalf("Unmarshal item 2 unexpected error: %v", err)
	}
	if !reflect.DeepEqual(unmarshalSecond, streamSecond) {
		t.Fatalf("Unmarshal item 2 (%#v) differs from Decoder item 2 (%#v)", unmarshalSecond, streamSecond)
	}

	// Three consecutive scalar items, including a negative integer and a
	// bignum, decoded one per Decode call.
	scalarStream := bytes.NewReader(mustHexDecode(
		"20" + // -1
			"c249010000000000000000" + // tag 2(2^64)
			"182a", // 42
	))
	scalarDec := dm.NewDecoder(scalarStream)
	wantScalars := []json.Number{"-1", "18446744073709551616", "42"}
	for i, want := range wantScalars {
		var v any
		if err := scalarDec.Decode(&v); err != nil {
			t.Fatalf("scalar stream Decode #%d unexpected error: %v", i+1, err)
		}
		n, ok := v.(json.Number)
		if !ok || string(n) != string(want) {
			t.Fatalf("scalar stream #%d = %#v (%T), want json.Number(%q)", i+1, v, v, want)
		}
	}
	var extra any
	if err := scalarDec.Decode(&extra); !errors.Is(err, io.EOF) {
		t.Fatalf("scalar stream final Decode error = %v, want io.EOF", err)
	}
}

// TestIntDecConvertJSONNumberConcreteNumericTargets verifies that the mode
// only changes untyped (any) destinations: decoding into concrete Go integer
// types keeps the original conversion and overflow error behavior.
func TestIntDecConvertJSONNumberConcreteNumericTargets(t *testing.T) {
	dm := mustDecMode(t, DecOptions{IntDec: IntDecConvertJSONNumber})

	// 2^53+1 fits in every signed/unsigned 64-bit integer type.
	exact := mustHexDecode("1b0020000000000001")
	var u uint64
	if err := dm.Unmarshal(exact, &u); err != nil {
		t.Fatalf("uint64 target unexpected error: %v", err)
	}
	if u != 9007199254740993 {
		t.Fatalf("uint64 target = %d, want 9007199254740993", u)
	}
	var i int64
	if err := dm.Unmarshal(exact, &i); err != nil {
		t.Fatalf("int64 target unexpected error: %v", err)
	}
	if i != 9007199254740993 {
		t.Fatalf("int64 target = %d, want 9007199254740993", i)
	}

	// MaxUint64 into uint64 succeeds; into int64 keeps the overflow error.
	maxUint := mustHexDecode("1bffffffffffffffff")
	var uMax uint64
	if err := dm.Unmarshal(maxUint, &uMax); err != nil {
		t.Fatalf("uint64 max target unexpected error: %v", err)
	}
	if uMax != math.MaxUint64 {
		t.Fatalf("uint64 max target = %d, want %d", uMax, uint64(math.MaxUint64))
	}
	var iOverflow int64
	err := dm.Unmarshal(maxUint, &iOverflow)
	var typeErr *UnmarshalTypeError
	if !errors.As(err, &typeErr) {
		t.Fatalf("MaxUint64 into int64 error = %v (%T), want *UnmarshalTypeError", err, err)
	}

	// -2^63-1 into int64 keeps the negative overflow error.
	negOverflow := mustHexDecode("3b8000000000000000")
	var iNegOverflow int64
	err = dm.Unmarshal(negOverflow, &iNegOverflow)
	if !errors.As(err, &typeErr) {
		t.Fatalf("-2^63-1 into int64 error = %v (%T), want *UnmarshalTypeError", err, err)
	}
}

// TestIntDecConvertJSONNumberRegisteredTag verifies that a tag registered for
// a concrete Go type still decodes to that type in JSONNumber mode instead of
// being converted to json.Number.
func TestIntDecConvertJSONNumberRegisteredTag(t *testing.T) {
	type taggedInt int64

	tags := NewTagSet()
	mustAddTag(t, tags, TagOptions{DecTag: DecTagRequired}, reflect.TypeFor[taggedInt](), 200)
	dm := mustDecModeWithTags(t, DecOptions{IntDec: IntDecConvertJSONNumber}, tags)

	// 200(2^53+1)
	data := mustHexDecode("d8c81b0020000000000001")
	want := taggedInt(9007199254740993)

	var v any
	if err := unmarshalWithDM(t, dm, data, &v); err != nil {
		t.Fatalf("registered tag to any unexpected error: %v", err)
	}
	got, ok := v.(taggedInt)
	if !ok {
		t.Fatalf("registered tag to any returned %T (%#v), want taggedInt", v, v)
	}
	if got != want {
		t.Fatalf("registered tag value = %d, want %d", got, want)
	}

	var ti taggedInt
	if err := dm.Unmarshal(data, &ti); err != nil {
		t.Fatalf("registered tag to concrete type unexpected error: %v", err)
	}
	if ti != want {
		t.Fatalf("concrete tagged value = %d, want %d", ti, want)
	}
}

// TestIntDecConvertJSONNumberDefaultMapType verifies that DefaultMapType still
// controls map creation in the new mode: map[string]any gets json.Number
// values for integer entries, while integer keys into string key types keep
// the original type-mismatch error.
func TestIntDecConvertJSONNumberDefaultMapType(t *testing.T) {
	dm := mustDecMode(t, DecOptions{
		IntDec:         IntDecConvertJSONNumber,
		DefaultMapType: reflect.TypeFor[map[string]any](),
	})

	data, err := Marshal(map[string]any{"a": uint64(42), "b": int64(-1)})
	if err != nil {
		t.Fatalf("Marshal map fixture unexpected error: %v", err)
	}

	var v any
	if err = unmarshalWithDM(t, dm, data, &v); err != nil {
		t.Fatalf("DefaultMapType Unmarshal unexpected error: %v", err)
	}
	want := map[string]any{
		"a": json.Number("42"),
		"b": json.Number("-1"),
	}
	if !reflect.DeepEqual(v, want) {
		t.Fatalf("DefaultMapType result = %#v, want %#v", v, want)
	}

	// CBOR integer key into map[string]any keeps the existing type error.
	intKeyData := mustHexDecode("a10102") // {1: 2}
	var m any
	err = dm.Unmarshal(intKeyData, &m)
	var typeErr *UnmarshalTypeError
	if !errors.As(err, &typeErr) {
		t.Fatalf("integer key into map[string]any error = %v (%T), want *UnmarshalTypeError", err, err)
	}
}

// TestIntDecConvertJSONNumberDupMapKey verifies duplicate map key detection
// still works when integer keys are represented as json.Number.
func TestIntDecConvertJSONNumberDupMapKey(t *testing.T) {
	dm := mustDecMode(t, DecOptions{
		IntDec:    IntDecConvertJSONNumber,
		DupMapKey: DupMapKeyEnforcedAPF,
	})

	// Map with two keys that are both integer 1 but use different CBOR heads:
	// {1: 1, 1 (encoded as 18 01): 2}.
	data := mustHexDecode("a20101180102")

	var v any
	err := dm.Unmarshal(data, &v)
	var dupErr *DupMapKeyError
	if !errors.As(err, &dupErr) {
		t.Fatalf("DupMapKey Unmarshal error = %v (%T), want *DupMapKeyError", err, err)
	}
	if dupErr.Key != json.Number("1") {
		t.Fatalf("DupMapKeyError.Key = %#v (%T), want json.Number(\"1\")", dupErr.Key, dupErr.Key)
	}
}

// TestIntDecConvertJSONNumberOptionRoundTrip verifies the new mode is a valid
// DecOptions value and survives DecMode.DecOptions round-tripping.
func TestIntDecConvertJSONNumberOptionRoundTrip(t *testing.T) {
	opts := DecOptions{IntDec: IntDecConvertJSONNumber}
	dm, err := opts.DecMode()
	if err != nil {
		t.Fatalf("DecMode with IntDecConvertJSONNumber unexpected error: %v", err)
	}
	if got := dm.DecOptions().IntDec; got != IntDecConvertJSONNumber {
		t.Fatalf("DecOptions().IntDec = %d, want %d", got, IntDecConvertJSONNumber)
	}
	if !IntDecConvertJSONNumber.valid() {
		t.Fatal("IntDecConvertJSONNumber is not reported as valid")
	}
}

// negativeBignumBytes builds the CBOR tag 3 value -1-SetBytes(b) as big.Int.
func negativeBignumBytes(b []byte) *big.Int {
	bi := new(big.Int).SetBytes(b)
	bi.Add(bi, big.NewInt(1))
	bi.Neg(bi)
	return bi
}
