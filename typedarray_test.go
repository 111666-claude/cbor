// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"bytes"
	"reflect"
	"testing"
)

func TestTypedArrayDecodeSpecVectors(t *testing.T) {
	// RFC 8746:
	//   d8 41 44 00 01 01 00 -> tag 65, uint16 BE [1, 256]
	//   d8 45 44 01 00 00 01 -> tag 69, uint16 LE [1, 256]
	//   d8 41 43 00 01 02    -> tag 65 with 3-byte payload: must be rejected.
	be := mustHexDecode("d8414400010100")
	le := mustHexDecode("d8454401000001")
	badLen := mustHexDecode("d84143000102")

	for _, tc := range []struct {
		name string
		mode TypedArrayMode
		data []byte
	}{
		{"big-endian mode", TypedArrayBigEndian, be},
		{"little-endian mode", TypedArrayLittleEndian, be},
		{"big-endian mode decodes little-endian tag", TypedArrayBigEndian, le},
		{"little-endian mode decodes big-endian tag", TypedArrayLittleEndian, le},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dm := mustDecMode(t, DecOptions{TypedArray: tc.mode})

			var got []uint16
			err := dm.Unmarshal(tc.data, &got)
			checkUnmarshal(t, "Unmarshal []uint16", got, err, []uint16{1, 256})

			var anyGot any
			err = dm.Unmarshal(tc.data, &anyGot)
			checkUnmarshal(t, "Unmarshal any", anyGot, err, []uint16{1, 256})
		})
	}

	// Payload length not a multiple of element width is rejected, not truncated.
	for _, mode := range []TypedArrayMode{TypedArrayBigEndian, TypedArrayLittleEndian} {
		dm := mustDecMode(t, DecOptions{TypedArray: mode})
		var got []uint16
		err := dm.Unmarshal(badLen, &got)
		checkError[*TypedArrayLengthError](t, "Unmarshal misaligned payload", err,
			"cbor: typed array tag 65 byte string length 3 is not a multiple of element width 2")

		var anyGot any
		err = dm.Unmarshal(badLen, &anyGot)
		checkError[*TypedArrayLengthError](t, "Unmarshal misaligned payload to any", err,
			"cbor: typed array tag 65 byte string length 3 is not a multiple of element width 2")
	}
}

func TestTypedArrayDecodeUint32(t *testing.T) {
	// tag 66 (uint32 BE): 0x01000000, 0x00000100 -> [16777216, 256]
	be := mustHexDecode("d842480100000000000100")
	// tag 70 (uint32 LE): same values little-endian.
	le := mustHexDecode("d846480000000100010000")
	want := []uint32{16777216, 256}

	for _, tc := range []struct {
		name string
		mode TypedArrayMode
		data []byte
	}{
		{"BE mode, BE tag", TypedArrayBigEndian, be},
		{"LE mode, BE tag", TypedArrayLittleEndian, be},
		{"BE mode, LE tag", TypedArrayBigEndian, le},
		{"LE mode, LE tag", TypedArrayLittleEndian, le},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dm := mustDecMode(t, DecOptions{TypedArray: tc.mode})

			var got []uint32
			err := dm.Unmarshal(tc.data, &got)
			checkUnmarshal(t, "Unmarshal []uint32", got, err, want)

			var anyGot any
			err = dm.Unmarshal(tc.data, &anyGot)
			checkUnmarshal(t, "Unmarshal any", anyGot, err, want)
		})
	}

	// 3-byte payload for a uint32 typed array is rejected.
	badLen := mustHexDecode("d84243010203")
	for _, mode := range []TypedArrayMode{TypedArrayBigEndian, TypedArrayLittleEndian} {
		dm := mustDecMode(t, DecOptions{TypedArray: mode})
		var got []uint32
		err := dm.Unmarshal(badLen, &got)
		checkError[*TypedArrayLengthError](t, "Unmarshal misaligned uint32 payload", err,
			"cbor: typed array tag 66 byte string length 3 is not a multiple of element width 4")
	}
}

func TestTypedArrayDecodeFixedArray(t *testing.T) {
	dm := mustDecMode(t, DecOptions{TypedArray: TypedArrayBigEndian})

	// tag 65, two uint16 BE -> fixed-size [2]uint16.
	be := mustHexDecode("d8414400010100")
	var arr [2]uint16
	err := dm.Unmarshal(be, &arr)
	checkUnmarshal(t, "Unmarshal [2]uint16", arr, err, [2]uint16{1, 256})

	// tag 70 LE -> [2]uint16.
	le := mustHexDecode("d8454401000001")
	var arrLE [2]uint16
	err = dm.Unmarshal(le, &arrLE)
	checkUnmarshal(t, "Unmarshal [2]uint16 LE", arrLE, err, [2]uint16{1, 256})

	// tag 66 -> [2]uint32.
	be32 := mustHexDecode("d842480100000000000100")
	var arr32 [2]uint32
	err = dm.Unmarshal(be32, &arr32)
	checkUnmarshal(t, "Unmarshal [2]uint32", arr32, err, [2]uint32{16777216, 256})

	// Length mismatch: 2 elements into [3]uint16 must error.
	var arr3 [3]uint16
	err = dm.Unmarshal(be, &arr3)
	if err == nil {
		t.Fatalf("Unmarshal [3]uint16 from 2-element typed array: expected error, got nil")
	}

	// Width mismatch: uint16 tag into []uint32 must error.
	var wrongWidth []uint32
	err = dm.Unmarshal(be, &wrongWidth)
	if err == nil {
		t.Fatalf("Unmarshal uint16 tag into []uint32: expected error, got nil")
	}
}

func TestTypedArrayDecodeNested(t *testing.T) {
	dm := mustDecMode(t, DecOptions{TypedArray: TypedArrayBigEndian})

	// [[1,256],[256,1]] using tag 65 on each element.
	data := mustHexDecode("82d8414400010100d8414401000001")
	var got [][]uint16
	err := dm.Unmarshal(data, &got)
	checkUnmarshal(t, "Unmarshal nested [][]uint16", got, err, [][]uint16{{1, 256}, {256, 1}})

	// Map containing a typed array.
	mapData := mustHexDecode("a16178d8414400010100")
	var m map[string][]uint16
	err = dm.Unmarshal(mapData, &m)
	checkUnmarshal(t, "Unmarshal map", m, err, map[string][]uint16{"x": {1, 256}})
}

func TestTypedArrayEncode(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mode    TypedArrayMode
		v       any
		wantHex string
	}{
		{"uint16 BE", TypedArrayBigEndian, []uint16{1, 256}, "d8414400010100"},
		{"uint16 LE", TypedArrayLittleEndian, []uint16{1, 256}, "d8454401000001"},
		{"uint32 BE", TypedArrayBigEndian, []uint32{16777216, 256}, "d842480100000000000100"},
		{"uint32 LE", TypedArrayLittleEndian, []uint32{16777216, 256}, "d846480000000100010000"},
		{"uint16 fixed array BE", TypedArrayBigEndian, [2]uint16{1, 256}, "d8414400010100"},
		{"uint32 fixed array LE", TypedArrayLittleEndian, [2]uint32{16777216, 256}, "d846480000000100010000"},
		{"empty uint16 slice BE", TypedArrayBigEndian, []uint16{}, "d84140"},
		{"empty uint32 slice LE", TypedArrayLittleEndian, []uint32{}, "d84640"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testMarshalWithFP(t, func(t *testing.T) {
				em := mustEncMode(t, EncOptions{TypedArray: tc.mode})
				b, err := em.Marshal(tc.v)
				checkMarshal(t, "Marshal", b, err, mustHexDecode(tc.wantHex))
			})
		})
	}
}

func TestTypedArrayEncodeNested(t *testing.T) {
	em := mustEncMode(t, EncOptions{TypedArray: TypedArrayBigEndian})

	v := [][]uint16{{1, 256}, {256, 1}}
	b, err := em.Marshal(v)
	checkMarshal(t, "Marshal nested", b, err,
		mustHexDecode("82d8414400010100d8414401000001"))

	m := map[string][]uint16{"x": {1, 256}}
	b, err = em.Marshal(m)
	checkMarshal(t, "Marshal map", b, err,
		mustHexDecode("a16178d8414400010100"))
}

func TestTypedArrayRoundTrip(t *testing.T) {
	values := []any{
		[]uint16{0, 1, 255, 256, 65535},
		[]uint32{0, 1, 65535, 65536, 4294967295},
		[3]uint16{1, 2, 3},
		[3]uint32{1, 2, 3},
		[][]uint16{{1, 256}, {256, 1}, {}},
		map[string][]uint32{"a": {1, 2}, "b": {3}},
	}

	for _, mode := range []TypedArrayMode{TypedArrayBigEndian, TypedArrayLittleEndian} {
		em := mustEncMode(t, EncOptions{TypedArray: mode})
		dm := mustDecMode(t, DecOptions{TypedArray: mode})

		for _, v := range values {
			b, err := em.Marshal(v)
			if err != nil {
				t.Fatalf("Marshal %T (mode %d): unexpected error: %v", v, mode, err)
			}
			rv := reflect.New(reflect.TypeOf(v))
			if err := dm.Unmarshal(b, rv.Interface()); err != nil {
				t.Fatalf("Unmarshal %T (mode %d) from 0x%x: unexpected error: %v", v, mode, b, err)
			}
			if !reflect.DeepEqual(rv.Elem().Interface(), v) {
				t.Errorf("round trip %T (mode %d): got %#v, want %#v", v, mode, rv.Elem().Interface(), v)
			}
		}
	}

	// Cross-mode: BE-encoded data decoded by a LE-enabled mode still works
	// because the tag number determines byte order.
	em := mustEncMode(t, EncOptions{TypedArray: TypedArrayBigEndian})
	dm := mustDecMode(t, DecOptions{TypedArray: TypedArrayLittleEndian})
	b, err := em.Marshal([]uint16{1, 256})
	if err != nil {
		t.Fatalf("Marshal: unexpected error: %v", err)
	}
	var got []uint16
	err = dm.Unmarshal(b, &got)
	checkUnmarshal(t, "cross-mode round trip", got, err, []uint16{1, 256})
}

func TestTypedArrayDefaultBehaviorUnchanged(t *testing.T) {
	// With default options, []uint16/[]uint32 still encode as CBOR arrays.
	em := mustEncMode(t, EncOptions{})
	b, err := em.Marshal([]uint16{1, 256})
	checkMarshal(t, "default uint16 encoding", b, err, mustHexDecode("8201190100"))

	b, err = em.Marshal([]uint32{16777216, 256})
	checkMarshal(t, "default uint32 encoding", b, err, mustHexDecode("821a01000000190100"))

	// []byte is unaffected by the option.
	emTyped := mustEncMode(t, EncOptions{TypedArray: TypedArrayBigEndian})
	b, err = emTyped.Marshal([]byte{1, 2, 3})
	checkMarshal(t, "[]byte with typed arrays enabled", b, err, mustHexDecode("43010203"))

	// With the default decoder, typed-array tags are still decoded as
	// cbor.Tag whose content is the raw byte string.
	dm := mustDecMode(t, DecOptions{})
	var tagged Tag
	err = dm.Unmarshal(mustHexDecode("d8414400010100"), &tagged)
	checkUnmarshal(t, "default tag decode", tagged, err,
		Tag{Number: 65, Content: []byte{0x00, 0x01, 0x01, 0x00}})

	// Unknown tags are still passed through.
	var unknown Tag
	err = dm.Unmarshal(mustHexDecode("d84701"), &unknown)
	checkUnmarshal(t, "unknown tag decode", unknown, err, Tag{Number: 71, Content: uint64(1)})
}

func TestTypedArrayDecodeRejectsNonByteStringContent(t *testing.T) {
	dm := mustDecMode(t, DecOptions{TypedArray: TypedArrayBigEndian})

	// tag 65 enclosing an array instead of a byte string.
	data := mustHexDecode("d841820102")
	var got []uint16
	err := dm.Unmarshal(data, &got)
	if err == nil {
		t.Fatalf("tag 65 with array content: expected error, got %#v", got)
	}

	var anyGot any
	err = dm.Unmarshal(data, &anyGot)
	if err == nil {
		t.Fatalf("tag 65 with array content to any: expected error, got %#v", anyGot)
	}
}

func TestTypedArrayStreamingMatches(t *testing.T) {
	for _, mode := range []TypedArrayMode{TypedArrayBigEndian, TypedArrayLittleEndian} {
		em := mustEncMode(t, EncOptions{TypedArray: mode})
		dm := mustDecMode(t, DecOptions{TypedArray: mode})

		values := []any{
			[]uint16{1, 256, 65535},
			[]uint32{16777216, 256},
			[][]uint16{{1, 256}, {256, 1}},
		}

		// Stream encode multiple items.
		var buf bytes.Buffer
		enc := em.NewEncoder(&buf)
		for _, v := range values {
			if err := enc.Encode(v); err != nil {
				t.Fatalf("Encoder.Encode %T: unexpected error: %v", v, err)
			}
		}

		// Stream decode them back.
		dec := dm.NewDecoder(bytes.NewReader(buf.Bytes()))
		for _, want := range values {
			rv := reflect.New(reflect.TypeOf(want))
			if err := dec.Decode(rv.Interface()); err != nil {
				t.Fatalf("Decoder.Decode %T (mode %d): unexpected error: %v", want, mode, err)
			}
			if !reflect.DeepEqual(rv.Elem().Interface(), want) {
				t.Errorf("streaming round trip %T (mode %d): got %#v, want %#v",
					want, mode, rv.Elem().Interface(), want)
			}
		}
	}
}

func TestTypedArrayRegisteredTagTakesPrecedence(t *testing.T) {
	type namedUint16Slice []uint16

	// Encoding: a TagSet registration must win over the typed-array option.
	tags := NewTagSet()
	mustAddTag(t, tags, TagOptions{DecTag: DecTagOptional, EncTag: EncTagRequired},
		reflect.TypeFor[namedUint16Slice](), 100)

	em := mustEncModeWithTags(t, EncOptions{TypedArray: TypedArrayBigEndian}, tags)
	b, err := em.Marshal(namedUint16Slice{1, 256})
	if err != nil {
		t.Fatalf("Marshal registered type: unexpected error: %v", err)
	}
	// Expect tag 100 wrapping a regular array, not tag 65 wrapping a byte string.
	want := mustHexDecode("d8648201190100")
	if !bytes.Equal(b, want) {
		t.Errorf("Marshal registered type = 0x%x, want 0x%x", b, want)
	}
}
