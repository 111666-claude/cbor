// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"strconv"

	"github.com/x448/float16"
)

// deterministic validates that the next CBOR data item in d.data complies with
// the "Core Deterministic Encoding Requirements" defined in RFC 8949
// Section 4.2:
//
//  1. Preferred serialization: the arguments for integers, lengths (major
//     types 2 through 5), and tag numbers must use the shortest available
//     representation, and floating-point values must use the shortest width
//     that preserves the value (with NaN encoded as 0xf97e00).
//  2. Indefinite-length items must not appear.
//  3. The keys in every map must be sorted in strictly increasing bytewise
//     lexicographic order of their deterministic encodings, with no duplicate
//     keys; this applies recursively to nested data items.
//
// deterministic assumes the CBOR data item is well-formed (wellformed() is run
// beforehand), so malformed input is not fully handled here. allowExtraData
// mirrors wellformed(): extra bytes after the first data item are permitted
// when true (Decoder and UnmarshalFirst) and rejected with ExtraneousDataError
// when false (Unmarshal and Wellformed).
func (d *decoder) deterministic(allowExtraData bool) error {
	if _, err := d.validateDeterministicItem(0); err != nil {
		return err
	}
	if !allowExtraData && d.off != len(d.data) {
		return &ExtraneousDataError{len(d.data) - d.off, d.off}
	}
	return nil
}

func deterministicErrorf(format string, args ...any) error {
	return &DeterministicError{msg: "cbor: " + fmt.Sprintf(format, args...)}
}

// validateDeterministicItem validates one CBOR data item (and its contents)
// and advances d.off past it. It returns the nesting depth reached, mirroring
// wellformedInternal so resource limits are applied consistently.
func (d *decoder) validateDeterministicItem(depth int) (int, error) { //nolint:gocyclo
	t, ai, val, err := d.parseDeterministicHead()
	if err != nil {
		return 0, err
	}

	switch t {
	case cborTypePositiveInt, cborTypeNegativeInt:
		// Preferred serialization for the integer argument is checked in
		// parseDeterministicHead; no content follows.
		return depth, nil

	case cborTypeByteString, cborTypeTextString:
		if additionalInformation(ai).isIndefiniteLength() {
			return 0, &IndefiniteLengthError{t}
		}
		valInt := int(val) //nolint:gosec
		if len(d.data)-d.off < valInt {
			return 0, io.ErrUnexpectedEOF
		}
		d.off += valInt
		return depth, nil

	case cborTypeArray, cborTypeMap:
		depth++
		if depth > d.dm.maxNestedLevels {
			return 0, &MaxNestedLevelError{d.dm.maxNestedLevels}
		}

		if additionalInformation(ai).isIndefiniteLength() {
			return 0, &IndefiniteLengthError{t}
		}

		valInt := int(val) //nolint:gosec
		if t == cborTypeArray {
			if valInt > d.dm.maxArrayElements {
				return 0, &MaxArrayElementsError{d.dm.maxArrayElements}
			}
			maxDepth := depth
			for range valInt {
				var dpt int
				if dpt, err = d.validateDeterministicItem(depth); err != nil {
					return 0, err
				}
				if dpt > maxDepth {
					maxDepth = dpt
				}
			}
			depth = maxDepth
			return depth, nil
		}

		if valInt > d.dm.maxMapPairs {
			return 0, &MaxMapPairsError{d.dm.maxMapPairs}
		}

		// Map keys must be in strictly increasing bytewise lexicographic
		// order of their encoded bytes; equal encodings are duplicate keys.
		var prevKey []byte
		maxDepth := depth
		for i := range valInt {
			keyStart := d.off
			var dpt int
			if dpt, err = d.validateDeterministicItem(depth); err != nil {
				return 0, err
			}
			if dpt > maxDepth {
				maxDepth = dpt
			}
			key := d.data[keyStart:d.off]
			if i > 0 {
				switch bytes.Compare(prevKey, key) {
				case 0:
					return 0, deterministicErrorf(
						"map key %s is duplicated; deterministic encoding requires unique keys",
						hexBytes(key))
				case 1:
					return 0, deterministicErrorf(
						"map keys are not in bytewise lexicographic order: %s comes after %s",
						hexBytes(key), hexBytes(prevKey))
				}
			}
			prevKey = key
			if dpt, err = d.validateDeterministicItem(depth); err != nil {
				return 0, err
			}
			if dpt > maxDepth {
				maxDepth = dpt
			}
		}
		depth = maxDepth
		return depth, nil

	case cborTypeTag:
		// A tag's content may itself be one or more tags; each tag number is
		// checked for preferred serialization by parseDeterministicHead.
		// Loop instead of recursing to avoid deep tag chains blowing the stack.
		for {
			if len(d.data) == d.off {
				return 0, io.ErrUnexpectedEOF
			}
			if getType(d.data[d.off]) != cborTypeTag {
				break
			}
			if _, _, _, err = d.parseDeterministicHead(); err != nil {
				return 0, err
			}
			depth++
			if depth > d.dm.maxNestedLevels {
				return 0, &MaxNestedLevelError{d.dm.maxNestedLevels}
			}
		}
		// Validate the tag's final (non-tag) content recursively.
		return d.validateDeterministicItem(depth)

	case cborTypePrimitives:
		if err := d.validateDeterministicFloat(ai, val); err != nil {
			return 0, err
		}
		return depth, nil
	}

	return depth, nil
}

// parseDeterministicHead reads one CBOR head (initial byte plus argument) and
// enforces preferred serialization of the argument: integers (major types 0
// and 1), lengths (major types 2 through 5), and tag numbers (major type 6)
// must be encoded in the shortest available form. Indefinite-length heads of
// major types 2 through 5 are returned for the caller to reject.
func (d *decoder) parseDeterministicHead() (t cborType, ai byte, val uint64, err error) {
	if len(d.data) == d.off {
		return 0, 0, 0, io.ErrUnexpectedEOF
	}

	t, ai = parseInitialByte(d.data[d.off])
	d.off++

	if ai <= maxAdditionalInformationWithoutArgument {
		return t, ai, uint64(ai), nil
	}

	if additionalInformation(ai).isIndefiniteLength() {
		// Indefinite-length head carries no argument. Only major types 2
		// through 5 reach here for well-formed data; the caller rejects it.
		return t, ai, 0, nil
	}

	var argSize int
	switch ai {
	case additionalInformationWith1ByteArgument:
		argSize = 1
	case additionalInformationWith2ByteArgument:
		argSize = 2
	case additionalInformationWith4ByteArgument:
		argSize = 4
	case additionalInformationWith8ByteArgument:
		argSize = 8
	default:
		// ai 28-30 are reserved and rejected as malformed by wellformed().
		return 0, 0, 0, &SyntaxError{"cbor: invalid additional information " + strconv.Itoa(int(ai)) + " for type " + t.String()}
	}

	if len(d.data)-d.off < argSize {
		return 0, 0, 0, io.ErrUnexpectedEOF
	}

	switch argSize {
	case 1:
		val = uint64(d.data[d.off])
	case 2:
		val = uint64(binary.BigEndian.Uint16(d.data[d.off:]))
	case 4:
		val = uint64(binary.BigEndian.Uint32(d.data[d.off:]))
	case 8:
		val = binary.BigEndian.Uint64(d.data[d.off:])
	}
	d.off += argSize

	// Enforce preferred serialization of the argument. The threshold for each
	// argument width is the first value that cannot be represented by the
	// narrower width, matching appendHead() in encode.go. This applies to
	// integers (major types 0/1), lengths (major types 2 through 5), and tag
	// numbers (major type 6). Simple values (major type 7 with ai 24) carry no
	// length/number semantics and use the one-byte argument by definition, so
	// they are exempt; the wider major-type-7 arguments are floating-point
	// values handled by validateDeterministicFloat.
	if t != cborTypePrimitives {
		// The minimum value legitimately carried by each argument width:
		// 1-byte starts at 24, then 2^8, 2^16, 2^32. A smaller value has a
		// shorter representation and violates preferred serialization.
		var minValue uint64
		switch argSize {
		case 1:
			minValue = maxAdditionalInformationWithoutArgument + 1 // 24
		case 2:
			minValue = 1 << 8 // 256
		case 4:
			minValue = 1 << 16 // 65536
		case 8:
			minValue = 1 << 32 // 4294967296
		}
		if val < minValue {
			return 0, 0, 0, deterministicErrorf(
				"%s uses non-preferred %d-byte argument %d; shortest representation is required",
				t.String(), argSize, val)
		}
	}

	return t, ai, val, nil
}

// validateDeterministicFloat enforces the shortest floating-point encoding
// that preserves the value, matching CoreDetEncOptions (ShortestFloat16,
// NaNConvert7e00, InfConvertFloat16):
//   - float16 is always the shortest width and is accepted, except NaN which
//     must be the single encoding 0xf97e00;
//   - a float32 is rejected if its value is exactly representable as float16;
//   - a float64 is rejected if its value is exactly representable as float32.
func (d *decoder) validateDeterministicFloat(ai byte, val uint64) error {
	switch ai {
	case additionalInformationWith2ByteArgument: // float16
		if math.IsNaN(float64(float16.Frombits(uint16(val)).Float32())) && //nolint:gosec
			uint16(val) != 0x7e00 { //nolint:gosec
			return deterministicErrorf(
				"float16 NaN 0x%04x uses non-preferred representation; NaN must be encoded as 0xf97e00",
				uint16(val)) //nolint:gosec
		}
		return nil

	case additionalInformationWith4ByteArgument: // float32
		f32 := math.Float32frombits(uint32(val)) //nolint:gosec // val is read from a 4-byte argument above
		if math.IsNaN(float64(f32)) {
			return deterministicErrorf(
				"float32 NaN 0x%08x uses non-preferred representation; NaN must be encoded as 0xf97e00",
				uint32(val)) //nolint:gosec // val is read from a 4-byte argument above
		}
		if f16 := float16.Fromfloat32(f32); f16.Float32() == f32 {
			return deterministicErrorf(
				"float32 value %g is representable as float16; shortest floating-point representation is required",
				f32)
		}
		return nil

	case additionalInformationWith8ByteArgument: // float64
		f64 := math.Float64frombits(val)
		if math.IsNaN(f64) {
			return deterministicErrorf(
				"float64 NaN 0x%016x uses non-preferred representation; NaN must be encoded as 0xf97e00",
				val)
		}
		if f32 := float32(f64); float64(f32) == f64 {
			return deterministicErrorf(
				"float64 value %g is representable as float32; shortest floating-point representation is required",
				f64)
		}
		return nil
	}

	// ai <= 23 (false, true, null, undefined, simple values) and ai == 24
	// (one-byte simple value) have no shorter representation.
	return nil
}

// hexBytes formats encoded CBOR bytes for error messages.
func hexBytes(b []byte) string {
	const hexDigits = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2+2)
	out = append(out, '0', 'x')
	for _, c := range b {
		out = append(out, hexDigits[c>>4], hexDigits[c&0x0f])
	}
	return string(out)
}
