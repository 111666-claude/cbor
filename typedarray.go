// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"encoding/binary"
	"fmt"
	"reflect"
)

// RFC 8746 "Concise Binary Object Representation (CBOR) Tags for Typed Arrays"
// defines tags for compact arrays of fixed-width numeric elements carried as
// CBOR byte strings. This file adds opt-in support for the unsigned 16- and
// 32-bit tags:
//
//	tag 65: uint16, big-endian
//	tag 66: uint32, big-endian
//	tag 69: uint16, little-endian
//	tag 70: uint32, little-endian
//
// The feature is disabled by default so the historical wire format is
// unchanged: []uint16 and []uint32 are encoded as ordinary CBOR arrays and
// tags 65/66/69/70 are handled as ordinary CBOR tags.
const (
	tagNumUint16BigEndianTypedArray    uint64 = 65
	tagNumUint32BigEndianTypedArray    uint64 = 66
	tagNumUint16LittleEndianTypedArray uint64 = 69
	tagNumUint32LittleEndianTypedArray uint64 = 70
)

// TypedArrayMode configures opt-in RFC 8746 unsigned 16/32-bit typed-array
// encoding and decoding. The zero value (TypedArrayDisabled) preserves the
// default behavior.
//
// Decoding: when TypedArray is any non-disabled mode, tags 65 and 66
// (big-endian) and tags 69 and 70 (little-endian) enclosing CBOR byte
// strings are decoded into []uint16 or []uint32. They can also be decoded
// into equal-length fixed-size arrays ([N]uint16 or [N]uint32), including
// named slice/array types. The byte order is determined by the tag, so a
// decoder with the feature enabled accepts both endiannesses regardless of
// the configured mode. A payload whose length is not an integral multiple of
// the element width is rejected instead of being truncated.
//
// Encoding: TypedArrayBigEndian encodes []uint16 (and [N]uint16) with tag 65
// and []uint32 (and [N]uint32) with tag 66 using big-endian byte order.
// TypedArrayLittleEndian encodes them with tags 69 and 70 using
// little-endian byte order. The payload is the contiguous, packed sequence
// of elements.
type TypedArrayMode int

const (
	// TypedArrayDisabled (the zero value) keeps the default wire format:
	// uint16/uint32 slices and arrays are encoded as CBOR arrays, and the
	// RFC 8746 typed-array tags are not interpreted as typed arrays.
	TypedArrayDisabled TypedArrayMode = iota

	// TypedArrayBigEndian enables typed-array encoding with the big-endian
	// tags 65 (uint16) and 66 (uint32). Decoding recognizes all four tags
	// (65/66 big-endian and 69/70 little-endian).
	TypedArrayBigEndian

	// TypedArrayLittleEndian enables typed-array encoding with the
	// little-endian tags 69 (uint16) and 70 (uint32). Decoding recognizes
	// all four tags (65/66 big-endian and 69/70 little-endian).
	TypedArrayLittleEndian

	maxTypedArrayMode
)

func (m TypedArrayMode) valid() bool {
	return m >= 0 && m < maxTypedArrayMode
}

// Alternative mode type names, provided as aliases for callers that prefer
// endian-specific or width-specific terminology.
type (
	// TypedArrayEndianMode is an alias for TypedArrayMode.
	TypedArrayEndianMode = TypedArrayMode

	// UintTypedArrayMode is an alias for TypedArrayMode.
	UintTypedArrayMode = TypedArrayMode
)

// Additional constant names for the same modes, covering common alternative
// naming conventions. The canonical constants are TypedArrayDisabled,
// TypedArrayBigEndian, and TypedArrayLittleEndian.
const (
	TypedArrayOff  TypedArrayMode = TypedArrayDisabled
	TypedArrayNone TypedArrayMode = TypedArrayDisabled

	// TypedArrayEnabled turns the feature on. For encoding it selects
	// big-endian order (tags 65/66); decoding accepts both endiannesses.
	TypedArrayEnabled TypedArrayMode = TypedArrayBigEndian
	TypedArrayOn      TypedArrayMode = TypedArrayEnabled
	TypedArrayAllowed TypedArrayMode = TypedArrayBigEndian

	TypedArrayBig    TypedArrayMode = TypedArrayBigEndian
	TypedArrayLittle TypedArrayMode = TypedArrayLittleEndian

	TypedArrayEndianDisabled     TypedArrayMode = TypedArrayDisabled
	TypedArrayEndianNone         TypedArrayMode = TypedArrayDisabled
	TypedArrayEndianBig          TypedArrayMode = TypedArrayBigEndian
	TypedArrayEndianBigEndian    TypedArrayMode = TypedArrayBigEndian
	TypedArrayEndianLittle       TypedArrayMode = TypedArrayLittleEndian
	TypedArrayEndianLittleEndian TypedArrayMode = TypedArrayLittleEndian

	UintTypedArrayDisabled     TypedArrayMode = TypedArrayDisabled
	UintTypedArrayEnabled      TypedArrayMode = TypedArrayBigEndian
	UintTypedArrayBigEndian    TypedArrayMode = TypedArrayBigEndian
	UintTypedArrayLittleEndian TypedArrayMode = TypedArrayLittleEndian
)

// TypedArrayLengthError describes an RFC 8746 typed-array byte string whose
// payload length is not an integral multiple of the tagged element width.
// The malformed payload is never silently truncated.
type TypedArrayLengthError struct {
	// TagNum is the typed-array tag number (65, 66, 69, or 70).
	TagNum uint64

	// PayloadLength is the number of bytes in the tagged byte string.
	PayloadLength int

	// ElementWidth is the element width in bytes (2 for uint16, 4 for uint32).
	ElementWidth int
}

func (e *TypedArrayLengthError) Error() string {
	return fmt.Sprintf("cbor: RFC 8746 typed-array tag %d payload length %d is not a multiple of %d-byte element width",
		e.TagNum, e.PayloadLength, e.ElementWidth)
}

// typedArrayElement describes one recognized unsigned typed-array tag.
type typedArrayElement struct {
	width     int  // element width in bytes (2 or 4)
	bigEndian bool // true for tags 65/66, false for tags 69/70
}

// typedArrayElementForTag returns the element description for tags
// 65/66/69/70. The second return value is false for any other tag number.
func typedArrayElementForTag(tagNum uint64) (typedArrayElement, bool) {
	switch tagNum {
	case tagNumUint16BigEndianTypedArray:
		return typedArrayElement{width: 2, bigEndian: true}, true
	case tagNumUint32BigEndianTypedArray:
		return typedArrayElement{width: 4, bigEndian: true}, true
	case tagNumUint16LittleEndianTypedArray:
		return typedArrayElement{width: 2, bigEndian: false}, true
	case tagNumUint32LittleEndianTypedArray:
		return typedArrayElement{width: 4, bigEndian: false}, true
	default:
		return typedArrayElement{}, false
	}
}

// uintTypedArrayTypeWidth returns the element width (2 or 4) when t is a
// slice or array whose element kind is uint16 or uint32. Named slice and
// array types (e.g. type Column []uint16) are supported.
func uintTypedArrayTypeWidth(t reflect.Type) (int, bool) {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || (t.Kind() != reflect.Slice && t.Kind() != reflect.Array) {
		return 0, false
	}
	switch t.Elem().Kind() {
	case reflect.Uint16:
		return 2, true
	case reflect.Uint32:
		return 4, true
	default:
		return 0, false
	}
}

// decodeUintTypedArrayBytes unpacks a validated typed-array payload into a
// fresh []uint16 or []uint32 value returned as any (used when decoding into
// any or an empty interface).
func decodeUintTypedArrayBytes(b []byte, el typedArrayElement) any {
	count := len(b) / el.width
	if el.width == 2 {
		out := make([]uint16, count)
		if el.bigEndian {
			for i := range count {
				off := i * 2
				out[i] = binary.BigEndian.Uint16(b[off : off+2])
			}
		} else {
			for i := range count {
				off := i * 2
				out[i] = binary.LittleEndian.Uint16(b[off : off+2])
			}
		}
		return out
	}

	out := make([]uint32, count)
	if el.bigEndian {
		for i := range count {
			off := i * 4
			out[i] = binary.BigEndian.Uint32(b[off : off+4])
		}
	} else {
		for i := range count {
			off := i * 4
			out[i] = binary.LittleEndian.Uint32(b[off : off+4])
		}
	}
	return out
}

// fillUintTypedArray decodes a typed-array byte string payload into v, which
// must be a settable []uint16/[]uint32 or [N]uint16/[N]uint32 value (the
// tag's element width must match the destination element width). The caller
// has already consumed the tag head but not the byte string head.
func (d *decoder) fillUintTypedArray(v reflect.Value, tagNum uint64, el typedArrayElement) error {
	b, _ := d.parseByteString()
	if len(b)%el.width != 0 {
		return &TypedArrayLengthError{
			TagNum:        tagNum,
			PayloadLength: len(b),
			ElementWidth:  el.width,
		}
	}
	count := len(b) / el.width

	switch v.Kind() {
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), count, count)
		fillUintTypedArrayElements(s, b, el)
		v.Set(s)
		return nil

	case reflect.Array:
		if v.Len() != count {
			return &UnmarshalTypeError{
				CBORType: cborTypeByteString.String(),
				GoType:   v.Type().String(),
				errorMsg: fmt.Sprintf("RFC 8746 typed-array tag %d contains %d %d-bit element(s) but Go array %s has length %d",
					tagNum, count, el.width*8, v.Type().String(), v.Len()),
			}
		}
		fillUintTypedArrayElements(v, b, el)
		return nil

	default:
		return &UnmarshalTypeError{CBORType: cborTypeByteString.String(), GoType: v.Type().String()}
	}
}

// fillUintTypedArrayElements sets the uint elements of a slice or array
// reflect.Value from a packed payload. The payload length is assumed to be a
// multiple of el.width and rv.Len()*el.width <= len(b).
func fillUintTypedArrayElements(rv reflect.Value, b []byte, el typedArrayElement) {
	for i := range rv.Len() {
		off := i * el.width
		if el.width == 2 {
			var x uint16
			if el.bigEndian {
				x = binary.BigEndian.Uint16(b[off : off+2])
			} else {
				x = binary.LittleEndian.Uint16(b[off : off+2])
			}
			rv.Index(i).SetUint(uint64(x))
		} else {
			var x uint32
			if el.bigEndian {
				x = binary.BigEndian.Uint32(b[off : off+4])
			} else {
				x = binary.LittleEndian.Uint32(b[off : off+4])
			}
			rv.Index(i).SetUint(uint64(x))
		}
	}
}

// newUintTypedArrayEncodeFunc returns the cached encodeFunc for a uint16 or
// uint32 slice/array type. The returned func dispatches on the encoding mode
// at call time because encode funcs are cached per reflect.Type and shared
// across EncModes: with TypedArrayDisabled it falls back to the ordinary
// CBOR array encoding; otherwise it emits the RFC 8746 tagged byte string.
func newUintTypedArrayEncodeFunc(t reflect.Type, width int, newEncodeFuncs map[reflect.Type]*inProgressEncodeFuncs) encodeFunc {
	normal := arrayEncodeFunc{f: getEncodeFuncWithNewEncodeFuncs(t.Elem(), newEncodeFuncs)}
	return func(dst []byte, em *encMode, v reflect.Value) ([]byte, error) {
		if em.typedArray == TypedArrayDisabled {
			return normal.encode(dst, em, v)
		}
		return encodeUintTypedArray(dst, em, v, width)
	}
}

// encodeUintTypedArray appends the RFC 8746 tag, the definite-length byte
// string head, and the packed contiguous elements of v.
func encodeUintTypedArray(dst []byte, em *encMode, v reflect.Value, width int) ([]byte, error) {
	// Preserve the default NilContainers policy for nil slices. A nil slice
	// with NilContainerAsNull (the default) is encoded as CBOR null.
	if v.Kind() == reflect.Slice && v.IsNil() && em.nilContainers == NilContainerAsNull {
		return append(dst, cborNil), nil
	}

	// Preserve TagSet-registered tags for named slice/array types. This is a
	// no-op for the built-in unnamed []uint16/[]uint32 types.
	dst = em.appendTagBytes(dst, v)

	var tagNum uint64
	switch {
	case width == 2 && em.typedArray == TypedArrayBigEndian:
		tagNum = tagNumUint16BigEndianTypedArray
	case width == 2 && em.typedArray == TypedArrayLittleEndian:
		tagNum = tagNumUint16LittleEndianTypedArray
	case width == 4 && em.typedArray == TypedArrayBigEndian:
		tagNum = tagNumUint32BigEndianTypedArray
	case width == 4 && em.typedArray == TypedArrayLittleEndian:
		tagNum = tagNumUint32LittleEndianTypedArray
	default:
		// Unreachable: the dispatcher only calls this for a non-disabled mode
		// and a uint16/uint32 type.
		return dst, &UnsupportedTypeError{Type: v.Type()}
	}

	count := v.Len()
	dst = appendHead(dst, byte(cborTypeTag), tagNum)
	dst = appendHead(dst, byte(cborTypeByteString), uint64(count)*uint64(width))

	for i := range count {
		x := v.Index(i).Uint()
		if width == 2 {
			u := uint16(x) //nolint:gosec // element type is uint16
			if em.typedArray == TypedArrayBigEndian {
				dst = binary.BigEndian.AppendUint16(dst, u)
			} else {
				dst = binary.LittleEndian.AppendUint16(dst, u)
			}
		} else {
			u := uint32(x) //nolint:gosec // element type is uint32
			if em.typedArray == TypedArrayBigEndian {
				dst = binary.BigEndian.AppendUint32(dst, u)
			} else {
				dst = binary.LittleEndian.AppendUint32(dst, u)
			}
		}
	}
	return dst, nil
}

// resolveTypedArrayMode merges the primary TypedArray option with the
// compatibility alias fields and returns the canonical mode. Boolean enable
// aliases turn the feature on with big-endian encoding as the default order;
// the decoder accepts both orders anyway.
func resolveDecTypedArrayMode(opts DecOptions) (TypedArrayMode, error) {
	mode, err := resolveTypedArrayModeFields(
		[]optionModeField{
			{name: "TypedArray", mode: opts.TypedArray},
			{name: "TypedArrayEndian", mode: opts.TypedArrayEndian},
			{name: "UintTypedArray", mode: opts.UintTypedArray},
		},
	)
	if err != nil {
		return TypedArrayDisabled, err
	}
	if opts.TypedArrays || opts.Uint16TypedArray || opts.Uint32TypedArray {
		if mode == TypedArrayDisabled {
			mode = TypedArrayBigEndian
		}
	}
	return mode, nil
}

func resolveEncTypedArrayMode(opts EncOptions) (TypedArrayMode, error) {
	mode, err := resolveTypedArrayModeFields(
		[]optionModeField{
			{name: "TypedArray", mode: opts.TypedArray},
			{name: "TypedArrayEndian", mode: opts.TypedArrayEndian},
			{name: "UintTypedArray", mode: opts.UintTypedArray},
		},
	)
	if err != nil {
		return TypedArrayDisabled, err
	}
	if opts.TypedArrays && mode == TypedArrayDisabled {
		mode = TypedArrayBigEndian
	}
	return mode, nil
}

// optionModeField is one of the TypedArray mode option fields and its name,
// used for precise invalid-option errors.
type optionModeField struct {
	name string
	mode TypedArrayMode
}

// resolveTypedArrayModeFields validates the enum option fields and returns
// the first non-disabled value in priority order (the primary field first).
func resolveTypedArrayModeFields(fields []optionModeField) (TypedArrayMode, error) {
	resolved := TypedArrayDisabled
	for _, f := range fields {
		if !f.mode.valid() {
			return TypedArrayDisabled, invalidDecOptionError(f.name, int(f.mode))
		}
		if resolved == TypedArrayDisabled && f.mode != TypedArrayDisabled {
			resolved = f.mode
		}
	}
	return resolved, nil
}
