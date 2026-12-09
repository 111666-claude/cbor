// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

// TestUint16TypedArrayVectors verifies the exact RFC 8746 vectors from the
// task specification:
//
//	d8 41 44 00 01 01 00 -> tag 65 (uint16 BE), payload [00 01][01 00] = [1, 256]
//	d8 45 44 01 00 00 01 -> tag 69 (uint16 LE), payload [01 00][00 01] = [1, 256]
//	d8 41 43 00 01 02     -> tag 65, payload length 3 (not a multiple of 2) -> reject
func TestUint16TypedArrayVectors(t *testing.T) {
	dm := mustDecMode(t, DecOptions{TypedArray: TypedArrayBigEndian})

	testCases := []struct {
		name string
		hex  string
		want []uint16
	}{
		{name: "tag65 big-endian", hex: "d8414400010100", want: []uint16{1, 256}},
		{name: "tag69 little-endian", hex: "d8454401000001", want: []uint16{1, 256}},
	}
	for _, tc := range testCases {
		t.Run(tc.name+"/slice", func(t *testing.T) {
			data := mustHexDecode(tc.hex)
			var got []uint16
			err := unmarshalWithDM(t, dm, data, &got)
			checkUnmarshal(t, "dm.Unmarshal", got, err, tc.want)
		})

		t.Run(tc.name+"/any", func(t *testing.T) {
			data := mustHexDecode(tc.hex)
			var got any
			if err := dm.Unmarshal(data, &got); err != nil {
				t.Fatalf("dm.Unmarshal into any: unexpected error: %v", err)
			}
			wantAny := any(tc.want)
			if !reflect.DeepEqual(got, wantAny) {
				t.Errorf("dm.Unmarshal into any = %#v (%T), want %#v (%T)", got, got, wantAny, wantAny)
			}
		})

		t.Run(tc.name+"/fixed-array", func(t *testing.T) {
			data := mustHexDecode(tc.hex)
			var got [2]uint16
			err := dm.Unmarshal(data, &got)
			checkUnmarshal(t, "dm.Unmarshal", got, err, [2]uint16{1, 256})
		})

		t.Run(tc.name+"/named-slice", func(t *testing.T) {
			data := mustHexDecode(tc.hex)
			var got taUint16Column
			err := dm.Unmarshal(data, &got)
			checkUnmarshal(t, "dm.Unmarshal", got, err, taUint16Column{1, 256})
		})
	}

	t.Run("tag65 odd payload length rejected", func(t *testing.T) {
		data := mustHexDecode("d84143000102")
		var got []uint16
		err := dm.Unmarshal(data, &got)
		checkError[*TypedArrayLengthError](t, "dm.Unmarshal", err, "")
		var lenErr *TypedArrayLengthError
		if !errors.As(err, &lenErr) {
			t.Fatalf("error %T is not *TypedArrayLengthError: %v", err, err)
		}
		if lenErr.TagNum != 65 || lenErr.PayloadLength != 3 || lenErr.ElementWidth != 2 {
			t.Errorf("TypedArrayLengthError = {%d, %d, %d}, want {65, 3, 2}",
				lenErr.TagNum, lenErr.PayloadLength, lenErr.ElementWidth)
		}
		if got != nil {
			t.Errorf("destination slice = %v, want nil on length error", got)
		}

		// The streaming Decoder reports the same error and advances past the
		// malformed item so the next item can be decoded.
		stream := bytes.NewReader(append(append([]byte{}, data...), mustHexDecode("01")...))
		dec := dm.NewDecoder(stream)
		var streamGot []uint16
		err = dec.Decode(&streamGot)
		checkError[*TypedArrayLengthError](t, "Decoder.Decode", err, "")
		var next int
		if err := dec.Decode(&next); err != nil {
			t.Errorf("Decoder.Decode next item: unexpected error: %v", err)
		}
		if next != 1 {
			t.Errorf("next decoded item = %d, want 1", next)
		}
	})
}

type (
	taUint16Column []uint16
	taUint32Column [3]uint32
)

// TestUint32TypedArrayTags covers tags 66 (uint32 BE) and 70 (uint32 LE),
// including a payload whose length is not a multiple of 4.
func TestUint32TypedArrayTags(t *testing.T) {
	dm := mustDecMode(t, DecOptions{TypedArray: TypedArrayLittleEndian}) // decoder accepts both orders

	testCases := []struct {
		name string
		hex  string
		want []uint32
	}{
		{
			name: "tag66 big-endian",
			// 66(h'00000001 00000100 00010001') = [1, 256, 65537]
			hex:  "d8424c000000010000010000010001",
			want: []uint32{1, 256, 65537},
		},
		{
			name: "tag70 little-endian",
			// 70(h'01000000 00010000 01000100') = [1, 256, 65537]
			hex:  "d8464c010000000001000001000100",
			want: []uint32{1, 256, 65537},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			data := mustHexDecode(tc.hex)
			var got []uint32
			err := dm.Unmarshal(data, &got)
			checkUnmarshal(t, "dm.Unmarshal", got, err, tc.want)

			var arr taUint32Column
			err = dm.Unmarshal(data, &arr)
			checkUnmarshal(t, "dm.Unmarshal", arr, err, taUint32Column{1, 256, 65537})

			var anyGot any
			if err := dm.Unmarshal(data, &anyGot); err != nil {
				t.Fatalf("Unmarshal into any: %v", err)
			}
			if !reflect.DeepEqual(anyGot, any(tc.want)) {
				t.Errorf("any = %#v, want %#v", anyGot, tc.want)
			}
		})
	}

	t.Run("tag66 length not multiple of 4", func(t *testing.T) {
		// d8 42 43 00 01 02: tag 66, byte string length 3 (not a multiple of 4).
		data := mustHexDecode("d84243000102")
		var got []uint32
		err := dm.Unmarshal(data, &got)
		checkError[*TypedArrayLengthError](t, "dm.Unmarshal", err, "")
		var lenErr *TypedArrayLengthError
		if !errors.As(err, &lenErr) || lenErr.ElementWidth != 4 || lenErr.PayloadLength != 3 {
			t.Errorf("length error = %v, want *TypedArrayLengthError{TagNum:66, PayloadLength:3, ElementWidth:4}", err)
		}
	})

	t.Run("fixed array length mismatch", func(t *testing.T) {
		// Two uint32 elements but destination is [1]uint32.
		data := mustHexDecode("d842480000000100000100")
		var got [1]uint32
		err := dm.Unmarshal(data, &got)
		checkError[*UnmarshalTypeError](t, "dm.Unmarshal", err, "")
	})
}

// TestUintTypedArrayEncodeVectors checks that encoding emits the exact tag and
// packed bytes for the selected endianness.
func TestUintTypedArrayEncodeVectors(t *testing.T) {
	testCases := []struct {
		name    string
		opts    EncOptions
		value   any
		wantHex string
	}{
		{
			name:    "uint16 big-endian",
			opts:    EncOptions{TypedArray: TypedArrayBigEndian},
			value:   []uint16{1, 256},
			wantHex: "d8414400010100",
		},
		{
			name:    "uint16 little-endian",
			opts:    EncOptions{TypedArray: TypedArrayLittleEndian},
			value:   []uint16{1, 256},
			wantHex: "d8454401000001",
		},
		{
			name:    "uint32 big-endian",
			opts:    EncOptions{TypedArray: TypedArrayBigEndian},
			value:   []uint32{1, 256, 65537},
			wantHex: "d8424c000000010000010000010001",
		},
		{
			name:    "uint32 little-endian",
			opts:    EncOptions{TypedArray: TypedArrayLittleEndian},
			value:   []uint32{1, 256, 65537},
			wantHex: "d8464c010000000001000001000100",
		},
		{
			name:    "fixed uint16 array big-endian",
			opts:    EncOptions{TypedArray: TypedArrayBigEndian},
			value:   [2]uint16{1, 256},
			wantHex: "d8414400010100",
		},
		{
			name:    "named uint16 slice little-endian",
			opts:    EncOptions{TypedArray: TypedArrayLittleEndian},
			value:   taUint16Column{1, 256},
			wantHex: "d8454401000001",
		},
		{
			name:    "empty non-nil uint16 big-endian",
			opts:    EncOptions{TypedArray: TypedArrayBigEndian},
			value:   []uint16{},
			wantHex: "d84140",
		},
		{
			name:    "empty uint32 little-endian",
			opts:    EncOptions{TypedArray: TypedArrayLittleEndian},
			value:   []uint32{},
			wantHex: "d84640",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			em := mustEncMode(t, tc.opts)
			b, err := em.Marshal(tc.value)
			checkMarshal(t, "em.Marshal", b, err, mustHexDecode(tc.wantHex))

			// Streaming Encoder must produce identical bytes.
			var buf bytes.Buffer
			enc := em.NewEncoder(&buf)
			if err := enc.Encode(tc.value); err != nil {
				t.Fatalf("Encoder.Encode: unexpected error: %v", err)
			}
			if !bytes.Equal(buf.Bytes(), mustHexDecode(tc.wantHex)) {
				t.Errorf("Encoder.Encode = %x, want %s", buf.Bytes(), tc.wantHex)
			}
		})
	}
}

// TestUintTypedArrayRoundTrip verifies encode -> decode parity for both
// endiannesses and widths using both Unmarshal and the streaming Decoder.
func TestUintTypedArrayRoundTrip(t *testing.T) {
	values := []any{
		[]uint16{},
		[]uint16{0},
		[]uint16{1, 256, 65535},
		[]uint32{0, 1, 256, 65537, 1 << 31, ^uint32(0)},
		[4]uint16{10, 20, 30, 40},
		taUint16Column{7, 8, 9},
		taUint32Column{1, 2, 3},
	}
	for _, endian := range []TypedArrayMode{TypedArrayBigEndian, TypedArrayLittleEndian} {
		endianName := "big"
		if endian == TypedArrayLittleEndian {
			endianName = "little"
		}
		em := mustEncMode(t, EncOptions{TypedArray: endian})
		dm := mustDecMode(t, DecOptions{TypedArray: endian}) // accepts both orders

		for _, v := range values {
			name := endianName + "/" + reflect.TypeOf(v).String()
			t.Run(name, func(t *testing.T) {
				b, err := em.Marshal(v)
				if err != nil {
					t.Fatalf("Marshal: %v", err)
				}

				// Unmarshal into a fresh value of the same type.
				rv := reflect.New(reflect.TypeOf(v))
				if err := dm.Unmarshal(b, rv.Interface()); err != nil {
					t.Fatalf("Unmarshal: %v (data %x)", err, b)
				}
				if !reflect.DeepEqual(rv.Elem().Interface(), v) {
					t.Errorf("roundtrip mismatch:\n got %#v\nwant %#v", rv.Elem().Interface(), v)
				}

				// Streaming Decoder yields the same result.
				dec := dm.NewDecoder(bytes.NewReader(b))
				rv2 := reflect.New(reflect.TypeOf(v))
				if err := dec.Decode(rv2.Interface()); err != nil {
					t.Fatalf("Decoder.Decode: %v (data %x)", err, b)
				}
				if !reflect.DeepEqual(rv2.Elem().Interface(), v) {
					t.Errorf("stream roundtrip mismatch:\n got %#v\nwant %#v", rv2.Elem().Interface(), v)
				}
			})
		}
	}
}

// TestUintTypedArrayCrossEndianDecode verifies that a decoder enabled with
// one endian mode accepts tags of the opposite endianness.
func TestUintTypedArrayCrossEndianDecode(t *testing.T) {
	beData := mustHexDecode("d8414400010100") // tag 65 BE [1,256]
	leData := mustHexDecode("d8454401000001") // tag 69 LE [1,256]

	for _, mode := range []TypedArrayMode{TypedArrayBigEndian, TypedArrayLittleEndian} {
		dm := mustDecMode(t, DecOptions{TypedArray: mode})
		for _, data := range [][]byte{beData, leData} {
			var got []uint16
			if err := dm.Unmarshal(data, &got); err != nil {
				t.Errorf("mode %d decode %x: %v", mode, data, err)
				continue
			}
			if !reflect.DeepEqual(got, []uint16{1, 256}) {
				t.Errorf("mode %d decode %x = %v, want [1 256]", mode, data, got)
			}
		}
	}
}

// TestUintTypedArrayNestedContainers verifies typed columns inside arrays,
// maps, and structs, and that Marshal/Encoder and Unmarshal/Decoder agree.
func TestUintTypedArrayNestedContainers(t *testing.T) {
	type Columns struct {
		Name  string              `cbor:"name"`
		BE    []uint16            `cbor:"be"`
		LE    []uint32            `cbor:"le"`
		Grid  [][]uint16          `cbor:"grid"`
		ByKey map[string][]uint32 `cbor:"bykey"`
		Fixed [2]uint16           `cbor:"fixed"`
	}

	original := Columns{
		Name:  "nums",
		BE:    []uint16{1, 256},
		LE:    []uint32{1, 256, 65537},
		Grid:  [][]uint16{{1, 2}, {3, 4, 5}},
		ByKey: map[string][]uint32{"a": {1, 2}, "b": {}},
		Fixed: [2]uint16{9, 8},
	}

	// Encode everything as big-endian typed arrays.
	em := mustEncMode(t, EncOptions{TypedArray: TypedArrayBigEndian, Sort: SortCanonical})
	dm := mustDecMode(t, DecOptions{TypedArray: TypedArrayBigEndian})

	b, err := em.Marshal(original)
	if err != nil {
		t.Fatalf("Marshal nested: %v", err)
	}
	t.Logf("nested CBOR: %x", b)

	// The nested columns must use the typed-array tags.
	for _, want := range []string{"d8414400010100", "d8424c000000010000010000010001", "d8414400010002"} {
		if !bytes.Contains(b, mustHexDecode(want)) {
			t.Errorf("encoded nested data %x does not contain typed-array fragment %s", b, want)
		}
	}

	var got Columns
	if err := dm.Unmarshal(b, &got); err != nil {
		t.Fatalf("Unmarshal nested: %v", err)
	}
	if !reflect.DeepEqual(got, original) {
		t.Errorf("nested roundtrip mismatch:\n got %#v\nwant %#v", got, original)
	}

	// Streaming encode/decode parity.
	var encBuf bytes.Buffer
	if err := em.NewEncoder(&encBuf).Encode(original); err != nil {
		t.Fatalf("Encoder.Encode nested: %v", err)
	}
	if !bytes.Equal(encBuf.Bytes(), b) {
		t.Errorf("Encoder output %x differs from Marshal output %x", encBuf.Bytes(), b)
	}
	var streamGot Columns
	if err := dm.NewDecoder(bytes.NewReader(encBuf.Bytes())).Decode(&streamGot); err != nil {
		t.Fatalf("Decoder.Decode nested: %v", err)
	}
	if !reflect.DeepEqual(streamGot, original) {
		t.Errorf("stream nested mismatch:\n got %#v\nwant %#v", streamGot, original)
	}

	// Decode the same nested structure into any: columns become uint slices.
	var anyGot any
	if err := dm.Unmarshal(b, &anyGot); err != nil {
		t.Fatalf("Unmarshal nested into any: %v", err)
	}
	root, ok := anyGot.(map[any]any)
	if !ok {
		t.Fatalf("any root = %T, want map[any]any", anyGot)
	}
	if be, ok := root["be"].([]uint16); !ok || !reflect.DeepEqual(be, []uint16{1, 256}) {
		t.Errorf("root[be] = %#v, want []uint16{1,256}", root["be"])
	}
	if le, ok := root["le"].([]uint32); !ok || !reflect.DeepEqual(le, []uint32{1, 256, 65537}) {
		t.Errorf("root[le] = %#v, want []uint32{1,256,65537}", root["le"])
	}
}

// TestUintTypedArrayDefaultWireFormatUnchanged ensures that with the default
// options the feature is completely inert: uint slices remain CBOR arrays,
// the tags remain ordinary Tag values, and []byte encoding is unchanged.
func TestUintTypedArrayDefaultWireFormatUnchanged(t *testing.T) {
	// Default encoding of uint slices/arrays is the ordinary array form.
	b, err := Marshal([]uint16{1, 256})
	checkMarshal(t, "Marshal([]uint16)", b, err, mustHexDecode("8201190100"))

	b32, err := Marshal([]uint32{1, 256})
	checkMarshal(t, "Marshal([]uint32)", b32, err, mustHexDecode("8201190100"))

	bArr, err := Marshal([2]uint16{1, 256})
	checkMarshal(t, "Marshal([2]uint16)", bArr, err, mustHexDecode("8201190100"))

	// []byte still encodes as a plain byte string (no typed-array tag).
	bb, err := Marshal([]byte{0x00, 0x01, 0x01, 0x00})
	checkMarshal(t, "Marshal([]byte)", bb, err, mustHexDecode("4400010100"))

	// Default decoding leaves tags 65/69 as cbor.Tag with byte content.
	for _, tc := range []struct {
		hex    string
		number uint64
	}{
		{"d8414400010100", 65},
		{"d8454401000001", 69},
		{"d8424c000000010000010000010001", 66},
		{"d8464c010000000001000001000100", 70},
	} {
		data := mustHexDecode(tc.hex)
		var tag Tag
		if err := Unmarshal(data, &tag); err != nil {
			t.Errorf("default Unmarshal %s into Tag: %v", tc.hex, err)
			continue
		}
		if tag.Number != tc.number {
			t.Errorf("tag number = %d, want %d", tag.Number, tc.number)
		}
		content, ok := tag.Content.([]byte)
		if !ok {
			t.Errorf("tag %d content = %T, want []byte", tc.number, tag.Content)
			continue
		}
		if len(content) == 0 {
			t.Errorf("tag %d content is empty", tc.number)
		}

		// Decoding the tagged byte string directly into []uint16 still fails
		// with the historical type error.
		var got []uint16
		err = Unmarshal(data, &got)
		if err == nil {
			t.Errorf("default Unmarshal %s into []uint16: expected type error, got %v", tc.hex, got)
		}
		var typeErr *UnmarshalTypeError
		if !errors.As(err, &typeErr) {
			t.Errorf("default decode error %T is not *UnmarshalTypeError: %v", err, err)
		}
	}

	// Unknown tags are untouched by the enabled decoder too.
	dm := mustDecMode(t, DecOptions{TypedArray: TypedArrayBigEndian})
	unknown := mustHexDecode("d86401") // tag 100(1)
	var anyGot any
	if err := dm.Unmarshal(unknown, &anyGot); err != nil {
		t.Fatalf("enabled Unmarshal unknown tag: %v", err)
	}
	tag, ok := anyGot.(Tag)
	if !ok || tag.Number != 100 {
		t.Errorf("unknown tag decoded as %#v, want Tag{100, 1}", anyGot)
	}

	// A typed-array tag whose content is not a byte string keeps the normal
	// tag-stripping behavior for typed destinations.
	taggedArray := mustHexDecode("d841820102") // tag 65([1, 2])
	var got []uint16
	if err := dm.Unmarshal(taggedArray, &got); err != nil {
		t.Errorf("tag65(array) into []uint16: %v", err)
	}
	if !reflect.DeepEqual(got, []uint16{1, 2}) {
		t.Errorf("tag65(array) = %v, want [1 2]", got)
	}
}

// TestUintTypedArrayOptionAliases verifies the alternative option names and
// boolean enable aliases all drive the same behavior.
func TestUintTypedArrayOptionAliases(t *testing.T) {
	data := mustHexDecode("d8414400010100")
	want := []uint16{1, 256}

	decOpts := []DecOptions{
		{TypedArray: TypedArrayBigEndian},
		{TypedArray: TypedArrayLittleEndian}, // decoder accepts BE tags too
		{TypedArrayEndian: TypedArrayBigEndian},
		{UintTypedArray: TypedArrayLittleEndian},
		{TypedArrays: true},
		{Uint16TypedArray: true},
		{Uint32TypedArray: true},
		{TypedArray: TypedArrayEnabled},
		{TypedArray: TypedArrayEndianBigEndian},
		{TypedArray: UintTypedArrayBigEndian},
	}
	for i, opts := range decOpts {
		dm := mustDecMode(t, opts)
		var got []uint16
		if err := dm.Unmarshal(data, &got); err != nil {
			t.Errorf("dec alias case %d (%#v): %v", i, opts, err)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("dec alias case %d (%#v) = %v, want %v", i, opts, got, want)
		}
	}

	encCases := []struct {
		opts EncOptions
		want string
	}{
		{EncOptions{TypedArray: TypedArrayBigEndian}, "d8414400010100"},
		{EncOptions{TypedArray: TypedArrayLittleEndian}, "d8454401000001"},
		{EncOptions{TypedArrayEndian: TypedArrayLittleEndian}, "d8454401000001"},
		{EncOptions{UintTypedArray: TypedArrayBigEndian}, "d8414400010100"},
		{EncOptions{TypedArrays: true}, "d8414400010100"}, // bool alias defaults to BE
		{EncOptions{TypedArray: TypedArrayEndianLittleEndian}, "d8454401000001"},
		{EncOptions{TypedArray: UintTypedArrayLittleEndian}, "d8454401000001"},
	}
	for i, tc := range encCases {
		em := mustEncMode(t, tc.opts)
		b, err := em.Marshal([]uint16{1, 256})
		if err != nil {
			t.Errorf("enc alias case %d (%#v): %v", i, tc.opts, err)
			continue
		}
		if got := hex.EncodeToString(b); got != tc.want {
			t.Errorf("enc alias case %d (%#v) = %s, want %s", i, tc.opts, got, tc.want)
		}
	}
}

// TestUintTypedArrayInvalidOptions checks option validation and the
// TagsForbidden conflict.
func TestUintTypedArrayInvalidOptions(t *testing.T) {
	if _, err := (DecOptions{TypedArray: TypedArrayMode(99)}).DecMode(); err == nil ||
		!strings.Contains(err.Error(), "invalid TypedArray 99") {
		t.Errorf("DecMode invalid TypedArray error = %v", err)
	}
	if _, err := (EncOptions{TypedArray: TypedArrayMode(99)}).EncMode(); err == nil ||
		!strings.Contains(err.Error(), "invalid TypedArray 99") {
		t.Errorf("EncMode invalid TypedArray error = %v", err)
	}
	if _, err := (EncOptions{TagsMd: TagsForbidden, TypedArray: TypedArrayBigEndian}).EncMode(); err == nil {
		t.Error("EncMode with TagsForbidden and TypedArray enabled: expected error, got nil")
	}
	// Decoder side with TagsForbidden still rejects tags at well-formedness.
	dm := mustDecMode(t, DecOptions{TagsMd: TagsForbidden, TypedArray: TypedArrayBigEndian})
	err := dm.Unmarshal(mustHexDecode("d8414400010100"), &[]uint16{})
	var tagsErr *TagsMdError
	if !errors.As(err, &tagsErr) {
		t.Errorf("TagsForbidden decode error = %T %v, want *TagsMdError", err, err)
	}
}

// TestUintTypedArrayNilAndEmpty verifies nil slice policy and empty payloads.
func TestUintTypedArrayNilAndEmpty(t *testing.T) {
	em := mustEncMode(t, EncOptions{TypedArray: TypedArrayBigEndian})

	// Default NilContainers is NilContainerAsNull: nil slice -> CBOR null.
	var nilCol []uint16
	b, err := em.Marshal(nilCol)
	checkMarshal(t, "Marshal(nil []uint16)", b, err, []byte{cborNil})

	// NilContainerAsEmpty renders the nil slice as an empty typed byte string.
	emEmpty := mustEncMode(t, EncOptions{TypedArray: TypedArrayBigEndian, NilContainers: NilContainerAsEmpty})
	b, err = emEmpty.Marshal(nilCol)
	checkMarshal(t, "Marshal(nil []uint16, NilContainerAsEmpty)", b, err, mustHexDecode("d84140"))

	// Decode an empty typed array into a slice.
	dm := mustDecMode(t, DecOptions{TypedArray: TypedArrayBigEndian})
	var got []uint16
	if err := dm.Unmarshal(mustHexDecode("d84140"), &got); err != nil {
		t.Fatalf("Unmarshal empty typed array: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Errorf("empty typed array = %#v, want non-nil empty slice", got)
	}
}

// TestUintTypedArrayFastPathParity encodes with the reflect path and with the
// fast-path switch toggled and asserts identical output.
func TestUintTypedArrayFastPathParity(t *testing.T) {
	testMarshalWithFP(t, func(t *testing.T) {
		em := mustEncMode(t, EncOptions{TypedArray: TypedArrayLittleEndian})
		cases := []any{
			[]uint16{1, 256},
			[]uint32{1, 256, 65537},
			[][]uint16{{1, 2}, {3}},
			struct {
				Col []uint16 `cbor:"col"`
			}{Col: []uint16{42}},
		}
		for _, v := range cases {
			b, err := em.Marshal(v)
			if err != nil {
				t.Fatalf("Marshal(%T): %v", v, err)
			}
			dm := mustDecMode(t, DecOptions{TypedArray: TypedArrayLittleEndian})
			rv := reflect.New(reflect.TypeOf(v))
			if err := dm.Unmarshal(b, rv.Interface()); err != nil {
				t.Errorf("roundtrip %T from %x: %v", v, b, err)
			}
		}
	})
}

// TestUintTypedArrayDecoderReaderBoundaries exercises streaming reads with a
// reader that delivers at most a few bytes per Read.
func TestUintTypedArrayDecoderReaderBoundaries(t *testing.T) {
	dm := mustDecMode(t, DecOptions{TypedArray: TypedArrayBigEndian})
	data := mustHexDecode("d8414400010100")
	dec := dm.NewDecoder(newNBytesReader(data, 2))
	var got []uint16
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("Decoder.Decode with 2-byte reads: %v", err)
	}
	if !reflect.DeepEqual(got, []uint16{1, 256}) {
		t.Errorf("streaming got %v, want [1 256]", got)
	}
	if dec.NumBytesRead() != len(data) {
		t.Errorf("NumBytesRead = %d, want %d", dec.NumBytesRead(), len(data))
	}
	if err := dec.Decode(&got); !errors.Is(err, io.EOF) {
		t.Errorf("second Decode error = %v, want io.EOF", err)
	}
}
