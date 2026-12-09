// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"slices"
)

// RFC 8746 defines tags for typed arrays (homogeneous arrays of fixed-width
// numeric values carried in a single byte string):
//   - tag 65: uint16, big-endian
//   - tag 66: uint32, big-endian
//   - tag 69: uint16, little-endian
//   - tag 70: uint32, little-endian
const (
	tagNumUint16BigEndian    = 65
	tagNumUint32BigEndian    = 66
	tagNumUint16LittleEndian = 69
	tagNumUint32LittleEndian = 70
)

// TypedArrayMode specifies whether Go uint16 and uint32 slices and arrays are
// encoded as RFC 8746 typed-array tags, and whether those tags are decoded
// back into Go uint16 and uint32 slices and arrays.
//
// When TypedArrayNone (the default) is used, []uint16 and []uint32 values are
// encoded as regular CBOR arrays, and typed-array tags encountered in CBOR
// input are handled like any other unrecognized tag.
type TypedArrayMode int

const (
	// TypedArrayNone disables RFC 8746 typed-array encoding and decoding.
	TypedArrayNone TypedArrayMode = iota

	// TypedArrayBigEndian enables typed-array encoding and decoding using
	// big-endian byte order. Encoding a []uint16 or []uint32 (or a fixed-size
	// array of either element type) produces tag 65 or 66 respectively,
	// enclosing a byte string of contiguous big-endian element bytes.
	TypedArrayBigEndian

	// TypedArrayLittleEndian enables typed-array encoding and decoding using
	// little-endian byte order. Encoding a []uint16 or []uint32 (or a
	// fixed-size array of either element type) produces tag 69 or 70
	// respectively, enclosing a byte string of contiguous little-endian
	// element bytes.
	TypedArrayLittleEndian

	maxTypedArrayMode
)

func (tam TypedArrayMode) valid() bool {
	return tam >= 0 && tam < maxTypedArrayMode
}

// typedArraySpec describes the element width and byte order of a typed-array
// tag. The bool return value is false if the tag number is not a supported
// typed-array tag.
func typedArrayTagSpec(tagNum uint64) (width uint8, littleEndian bool, ok bool) {
	switch tagNum {
	case tagNumUint16BigEndian:
		return 2, false, true
	case tagNumUint32BigEndian:
		return 4, false, true
	case tagNumUint16LittleEndian:
		return 2, true, true
	case tagNumUint32LittleEndian:
		return 4, true, true
	}
	return 0, false, false
}

// validTypedArrayTag verifies that a typed-array tag encloses a byte string
// when typed-array decoding is enabled. It returns nil for tag numbers that
// are not typed-array tags, or when typed-array decoding is disabled.
func (d *decoder) validTypedArrayTag(tagNum uint64) error {
	if d.dm.typedArray == TypedArrayNone {
		return nil
	}
	if _, _, ok := typedArrayTagSpec(tagNum); !ok {
		return nil
	}
	if t := getType(d.data[d.off]); t != cborTypeByteString {
		return newInadmissibleTagContentTypeError(int(tagNum), "byte string", t.String())
	}
	return nil
}

// typedArrayEncodingTag returns the typed-array tag number selected by the
// encoding mode for the given element width (2 or 4 bytes).
func (tam TypedArrayMode) encodingTag(width uint8) (uint64, bool) {
	switch tam {
	case TypedArrayBigEndian:
		if width == 2 {
			return tagNumUint16BigEndian, true
		}
		return tagNumUint32BigEndian, true
	case TypedArrayLittleEndian:
		if width == 2 {
			return tagNumUint16LittleEndian, true
		}
		return tagNumUint32LittleEndian, true
	}
	return 0, false
}

// typedArrayElemKind returns reflect.Uint16 or reflect.Uint32 for the given
// element width, and false for any other width.
func typedArrayElemKind(width uint8) (reflect.Kind, bool) {
	switch width {
	case 2:
		return reflect.Uint16, true
	case 4:
		return reflect.Uint32, true
	}
	return reflect.Invalid, false
}

// TypedArrayLengthError is returned when the byte string enclosed by a
// typed-array tag does not contain a whole number of elements, i.e. its
// length is not a multiple of the element width. The payload is never
// truncated.
type TypedArrayLengthError struct {
	TagNum       uint64
	ByteLen      int
	ElementWidth int
}

func (e *TypedArrayLengthError) Error() string {
	return fmt.Sprintf(
		"cbor: typed array tag %d byte string length %d is not a multiple of element width %d",
		e.TagNum, e.ByteLen, e.ElementWidth,
	)
}

// typedArrayDestinationMatch reports whether a non-pointer destination type
// is a slice or fixed-size array whose element kind matches the typed-array
// tag's element width.
func typedArrayDestinationMatch(nonPtrKind reflect.Kind, nonPtrElemKind reflect.Kind, width uint8) bool {
	if nonPtrKind != reflect.Slice && nonPtrKind != reflect.Array {
		return false
	}
	elemKind, ok := typedArrayElemKind(width)
	return ok && nonPtrElemKind == elemKind
}

// parseTypedArray decodes the byte string content of a typed-array tag into v,
// which must be a settable slice or fixed-size array of the matching unsigned
// integer element type. The tag head has already been consumed by the caller.
func (d *decoder) parseTypedArray(v reflect.Value, tInfo *typeInfo, tagNum uint64) error {
	width, littleEndian, ok := typedArrayTagSpec(tagNum)
	if !ok {
		// Not reachable: callers only invoke this for typed-array tag numbers.
		return errors.New("cbor: internal error: not a typed array tag number")
	}

	if d.nextCBORType() != cborTypeByteString {
		return newInadmissibleTagContentTypeError(int(tagNum), "byte string", d.nextCBORType().String())
	}

	b, _ := d.parseByteString()
	if len(b)%int(width) != 0 {
		return &TypedArrayLengthError{
			TagNum:       tagNum,
			ByteLen:      len(b),
			ElementWidth: int(width),
		}
	}

	count := len(b) / int(width)
	var bo binary.ByteOrder = binary.BigEndian
	if littleEndian {
		bo = binary.LittleEndian
	}

	switch tInfo.nonPtrKind {
	case reflect.Slice:
		if v.IsNil() || v.Cap() < count {
			v.Set(reflect.MakeSlice(tInfo.nonPtrType, count, count))
		}
		v.SetLen(count)
		for i := range count {
			off := i * int(width)
			if width == 2 {
				v.Index(i).SetUint(uint64(bo.Uint16(b[off:])))
			} else {
				v.Index(i).SetUint(uint64(bo.Uint32(b[off:])))
			}
		}

	case reflect.Array:
		if v.Len() != count {
			return &UnmarshalTypeError{
				CBORType: cborTypeTag.String(),
				GoType:   tInfo.nonPtrType.String(),
				errorMsg: fmt.Sprintf("typed array has %d element(s), destination array has %d", count, v.Len()),
			}
		}
		for i := range count {
			off := i * int(width)
			if width == 2 {
				v.Index(i).SetUint(uint64(bo.Uint16(b[off:])))
			} else {
				v.Index(i).SetUint(uint64(bo.Uint32(b[off:])))
			}
		}

	default:
		return &UnmarshalTypeError{CBORType: cborTypeTag.String(), GoType: tInfo.nonPtrType.String()}
	}

	return nil
}

// encodeTypedArray encodes a slice or fixed-size array of uint16 or uint32
// elements as the typed-array tag selected by the encoding mode, enclosing a
// byte string of contiguous element bytes.
func encodeTypedArray(dst []byte, em *encMode, v reflect.Value) ([]byte, error) {
	width := uint8(2)
	if v.Type().Elem().Kind() == reflect.Uint32 {
		width = 4
	}

	tagNum, ok := em.typedArray.encodingTag(width)
	if !ok {
		// Not reachable: callers only invoke this when typed arrays are enabled.
		return nil, errors.New("cbor: internal error: typed array encoding is disabled")
	}

	alen := v.Len()
	byteLen := alen * int(width)

	dst = em.appendTagBytes(dst, v)
	dst = appendHead(dst, byte(cborTypeTag), tagNum)
	dst = appendHead(dst, byte(cborTypeByteString), uint64(byteLen)) //nolint:gosec
	dst = slices.Grow(dst, byteLen)

	littleEndian := em.typedArray == TypedArrayLittleEndian
	for i := range alen {
		if width == 2 {
			if littleEndian {
				dst = binary.LittleEndian.AppendUint16(dst, uint16(v.Index(i).Uint()))
			} else {
				dst = binary.BigEndian.AppendUint16(dst, uint16(v.Index(i).Uint()))
			}
		} else {
			if littleEndian {
				dst = binary.LittleEndian.AppendUint32(dst, uint32(v.Index(i).Uint()))
			} else {
				dst = binary.BigEndian.AppendUint32(dst, uint32(v.Index(i).Uint()))
			}
		}
	}

	return dst, nil
}

// canEncodeTypedArray reports whether v is a slice or fixed-size array of
// uint16 or uint32 elements that can be encoded as a typed-array tag.
func canEncodeTypedArray(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Slice, reflect.Array:
		switch v.Type().Elem().Kind() {
		case reflect.Uint16, reflect.Uint32:
			return true
		}
	}
	return false
}
