// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"errors"
	"reflect"
)

// RawContent is the exact, unmodified CBOR encoding of the data item decoded
// into the struct that contains a field of this type.
//
// A struct field of type RawContent acts as a raw-capture marker.  When the
// enclosing struct is decoded from a CBOR map (or from a CBOR array using the
// "toarray" or "toindefarray" struct option), the marker field is filled with
// a copy of the complete bytes of the CBOR data item corresponding to the
// struct.  Every other field is decoded normally, so both the typed values
// and the original wire bytes are available (for example, to verify a
// signature over the encoded struct).
//
// The captured bytes are the original input bytes and are never re-encoded or
// normalized.  Nested containers, CBOR tags, and non-preferred but legal
// integer encodings (such as 18 01 for the value 1) are preserved exactly.
//
// RawContent fields are decode-only metadata and are omitted when the struct
// is encoded.  Encoding uses the decoded typed fields, so re-encoding a
// decoded struct produces canonical CBOR and the previously captured
// RawContent never affects or overwrites the encoded output.
//
// The field name is arbitrary because the marker is identified by its type
// rather than by a reserved name.  Each struct level may declare its own
// RawContent field to capture the raw bytes of that level's data item,
// including nested structs.  A nil pointer to RawContent is allocated before
// the bytes are stored.
//
// RawContent is modeled after encoding/asn1.RawContent.  Unlike RawMessage,
// which replaces typed decoding of a value with raw bytes, RawContent captures
// the enclosing struct's bytes while the struct's other fields are still
// decoded.
type RawContent []byte

// typeRawContent is the reflected type of RawContent.
var typeRawContent = reflect.TypeFor[RawContent]()

// fillRawContentFields copies raw into every RawContent marker field of the
// struct v.  raw is the exact encoded span of the CBOR data item decoded into
// v.  The copy is independent of the decoder's input buffer, which is reused
// by the streaming Decoder and may be overwritten by subsequent reads.
func fillRawContentFields(v reflect.Value, flds fields, raw []byte) error {
	// Copy once so the captured bytes never alias the decoder buffer.
	content := append(RawContent(nil), raw...)

	for _, f := range flds {
		fv, err := getFieldValue(v, f.idx, func(p reflect.Value) (reflect.Value, error) {
			// Allocate a nil pointer to an embedded struct reached through the
			// field index path, mirroring decodeToStructField().
			if !p.CanSet() {
				return reflect.Value{}, errors.New("cbor: cannot set RawContent field through unexported embedded struct")
			}
			p.Set(reflect.New(p.Type().Elem()))
			return p, nil
		})
		if err != nil {
			return err
		}
		if !fv.IsValid() || !fv.CanSet() {
			return errors.New("cbor: cannot set RawContent field " + f.name)
		}

		// A marker field may be declared as *RawContent.  The last field in the
		// index path is not unwrapped by getFieldValue(), so handle the pointer
		// here.
		if fv.Kind() == reflect.Pointer {
			if fv.IsNil() {
				fv.Set(reflect.New(fv.Type().Elem()))
			}
			fv = fv.Elem()
		}

		switch {
		case fv.Type() == typeRawContent:
			fv.Set(reflect.ValueOf(content))
		case fv.Kind() == reflect.Slice && fv.Type().Elem().Kind() == reflect.Uint8:
			// Also support a plain []byte field marked with the "rawcontent"
			// struct tag option.
			fv.Set(reflect.ValueOf([]byte(content)))
		default:
			return &UnsupportedTypeError{Type: fv.Type()}
		}
	}
	return nil
}
