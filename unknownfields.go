// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"sort"
)

// UnknownFields collects CBOR map entries whose text-string keys do not match
// any known field of the surrounding struct. Each map key is the original
// CBOR text key and each value is the raw encoded CBOR data item (a
// RawMessage), so the collected entries can be forwarded verbatim and are
// emitted back into the same CBOR map when the struct is encoded.
//
// A struct field of type UnknownFields is the explicit unknown-field
// collection entry point and is automatically treated as the collector:
//
//	type Config struct {
//	    ID    int            `cbor:"id"`
//	    Extra UnknownFields // collects every unmatched text-string key
//	}
//
// The collector can also be declared as map[string]RawMessage (or
// UnknownFields) with the "unknown" cbor tag option:
//
//	type Config struct {
//	    ID      int                       `cbor:"id"`
//	    Extra   map[string]RawMessage     `cbor:",unknown"`
//	}
//
// Known fields are decoded according to their types as usual, including in
// nested structs that each declare their own collector. On encoding, the
// collector's entries are written as sibling key/value pairs at the same map
// level as the struct's known fields.
//
// Unknown-field collection is opt-in: structs without a collector behave
// exactly as before, and unmatched keys are still ignored unless
// DecOptions.ExtraReturnErrors includes ExtraDecErrorUnknownField. When that
// strict option is enabled, unknown keys produce an UnknownFieldError even
// if the struct declares a collector.
//
// Duplicate collected keys follow DecOptions.DupMapKey conventions: with
// DupMapKeyEnforcedAPF a DupMapKeyError is returned, while the default
// DupMapKeyQuiet keeps the first occurrence. Collected raw values must be
// well-formed CBOR data items when encoded; invalid raw values cause an
// error instead of emitting invalid CBOR.
type UnknownFields map[string]RawMessage

// Tag option tokens that mark a struct field as the unknown-field collector.
// "unknown" is the documented option; the other tokens are accepted as
// aliases for compatibility with alternative naming conventions.
const (
	unknownFieldsTagOption       = "unknown"
	unknownFieldsTagOptionAlias  = "unknownfields"
	collectUnknownTagOptionAlias = "collectunknown"
)

var typeUnknownFields = reflect.TypeFor[UnknownFields]()

// isUnknownCollectorTagOption reports whether tag option token marks the
// field as the unknown-field collector.
func isUnknownCollectorTagOption(token string) bool {
	switch token {
	case unknownFieldsTagOption, unknownFieldsTagOptionAlias, collectUnknownTagOptionAlias:
		return true
	default:
		return false
	}
}

// collectorMapType returns the map type supported for an unknown-field
// collector field. The collector must be a map with string keys and raw CBOR
// values (RawMessage or []byte, including named variants and pointers to
// such maps).
func collectorMapType(t reflect.Type) (reflect.Type, bool) {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Map || t.Key().Kind() != reflect.String {
		return nil, false
	}
	switch t.Elem() {
	case typeRawMessage, reflect.TypeFor[[]byte]():
		return t, true
	}
	// Accept named byte-slice element types (e.g. type Raw []byte).
	if et := t.Elem(); et.Kind() == reflect.Slice && et.Elem().Kind() == reflect.Uint8 {
		return t, true
	}
	return nil, false
}

// validateUnknownCollectorFields validates the collector fields among the
// visible fields collected for one struct type. It runs on the full field
// list before name deduplication so collector/known-field name collisions
// that the ordinary same-name dedup would silently drop are reported.
func validateUnknownCollectorFields(t reflect.Type, flds fields) error {
	var collector *field
	for _, f := range flds {
		if !f.unknownCollector {
			continue
		}
		if collector != nil {
			return fmt.Errorf(
				"cbor: struct %s has more than one unknown-fields collector field (%s and %s); "+
					"at most one field per map level can collect unknown fields",
				t, collector.name, f.name)
		}
		collector = f

		if f.keyAsInt {
			return fmt.Errorf(
				"cbor: unknown-fields collector field %s.%s cannot use keyasint because it collects string map keys",
				t, f.name)
		}
		if _, ok := collectorMapType(f.typ); !ok {
			return fmt.Errorf(
				"cbor: unknown-fields collector field %s.%s must be of type cbor.UnknownFields or map[string]cbor.RawMessage, got %s",
				t, f.name, f.typ)
		}
	}

	if collector == nil {
		return nil
	}

	// The collector participates in the same (name, keyAsInt) namespace as
	// ordinary fields. A name collision with a known field is an explicit
	// configuration error: the matching key could otherwise be decoded into
	// the known field or routed to the collector ambiguously.
	for _, f := range flds {
		if f == collector {
			continue
		}
		if f.name == collector.name && f.keyAsInt == collector.keyAsInt {
			return fmt.Errorf(
				"cbor: unknown-fields collector field %s.%s conflicts with field %s.%s for CBOR map key %q",
				t, collector.name, t, f.name, collector.name)
		}
	}
	return nil
}

// hasUnknownCollectorField reports whether flds contains a collector.
func hasUnknownCollectorField(flds fields) bool {
	for _, f := range flds {
		if f.unknownCollector {
			return true
		}
	}
	return false
}

// resolveCollectorField returns the reflect.Value of a collector field in v,
// allocating a nil pointer to an embedded struct along idx when needed.
func resolveCollectorField(v reflect.Value, f *field) (reflect.Value, error) {
	if len(f.idx) == 1 {
		return v.Field(f.idx[0]), nil
	}
	return getFieldValue(v, f.idx, func(fv reflect.Value) (reflect.Value, error) {
		if !fv.CanSet() {
			return reflect.Value{}, errors.New("cbor: cannot set embedded pointer to unexported struct: " + fv.Type().String())
		}
		fv.Set(reflect.New(fv.Type().Elem()))
		return fv, nil
	})
}

// collectorMapLen returns the number of entries in the collector field of v
// without mutating v. It mirrors the encoding loop's field resolution, so a
// null pointer to an embedded struct is treated as an absent collector.
func collectorMapLen(v reflect.Value, f *encodingField) int {
	fv, _ := getFieldValue(v, f.idx, func(reflect.Value) (reflect.Value, error) {
		return reflect.Value{}, nil
	})
	if !fv.IsValid() {
		return 0
	}
	for fv.Kind() == reflect.Pointer {
		if fv.IsNil() {
			return 0
		}
		fv = fv.Elem()
	}
	if fv.Kind() != reflect.Map || fv.IsNil() {
		return 0
	}
	return fv.Len()
}

// collectUnknownMapEntry consumes the CBOR value at d's current offset (the
// value following an unmatched text-string key) and stores a copy of its raw
// encoded bytes in the struct's collector. Duplicate keys are handled
// according to DecOptions.DupMapKey.
func (d *decoder) collectUnknownMapEntry(
	v reflect.Value,
	cf *decodingField,
	key string,
	i int,
	count int,
	hasSize bool,
	unmatchedMapKeys *map[any]struct{}, //nolint:gocritic // lazy map shared with unmatched-key handling
) error {
	// Track collected keys with the same lazy set used for other unmatched
	// keys so duplicate detection follows DupMapKey conventions.
	if *unmatchedMapKeys == nil {
		*unmatchedMapKeys = make(map[any]struct{})
	}
	if _, dup := (*unmatchedMapKeys)[key]; dup {
		if d.dm.dupMapKey == DupMapKeyEnforcedAPF {
			return d.skipMapForDupKey(key, i, count, hasSize)
		}
		// DupMapKeyQuiet: keep the first collected value, matching the
		// first-wins behavior for duplicate keys matching struct fields.
		d.skip()
		return nil
	}
	(*unmatchedMapKeys)[key] = struct{}{}

	// Capture the raw encoded value before advancing past it, and copy it
	// because decoder data may be reused by the streaming Decoder.
	rawStart := d.off
	d.skip()
	raw := make(RawMessage, d.off-rawStart)
	copy(raw, d.data[rawStart:d.off])

	fv, err := resolveCollectorField(v, &cf.field)
	if err != nil {
		return err
	}
	if !fv.IsValid() {
		return nil
	}
	for fv.Kind() == reflect.Pointer {
		if fv.IsNil() {
			if !fv.CanSet() {
				return errors.New("cbor: cannot set pointer to collector field of type " + fv.Type().String())
			}
			fv.Set(reflect.New(fv.Type().Elem()))
		}
		fv = fv.Elem()
	}
	if fv.Kind() != reflect.Map {
		return &UnmarshalTypeError{
			CBORType:        d.nextCBORType().String(),
			GoType:          cf.typ.String(),
			StructFieldName: cf.name,
			errorMsg:        "unknown-field collector is not a map",
		}
	}
	if fv.IsNil() {
		fv.Set(reflect.MakeMap(fv.Type()))
	}

	keyRV := reflect.ValueOf(key)
	if keyRV.Type() != fv.Type().Key() {
		keyRV = keyRV.Convert(fv.Type().Key())
	}
	valRV := reflect.ValueOf(raw)
	if !valRV.Type().AssignableTo(fv.Type().Elem()) {
		valRV = valRV.Convert(fv.Type().Elem())
	}
	fv.SetMapIndex(keyRV, valRV)
	return nil
}

// validateRawCBORValue checks that raw is exactly one well-formed CBOR data
// item using the encoder's tag/indefinite-length restrictions and built-in
// tag content validation, mirroring validation of Marshaler output.
func validateRawCBORValue(raw []byte, em *encMode) error {
	if len(raw) == 0 {
		return nil // Empty RawMessage encodes as CBOR null.
	}
	d := decoder{data: raw, dm: getMarshalerDecMode(em.indefLength, em.tagsMd)}
	return d.wellformed(false, true)
}

// appendUnknownCollectorEntries appends every collector map entry as a
// sibling CBOR map key/value pair. Keys are encoded as canonical CBOR text
// strings and sorted by their encoded bytes for deterministic output; values
// are appended verbatim as raw CBOR. The returned count is the number of
// entries appended.
func appendUnknownCollectorEntries(dst []byte, em *encMode, fv reflect.Value) (out []byte, count int, err error) {
	out = dst
	for fv.Kind() == reflect.Pointer {
		if fv.IsNil() {
			return out, 0, nil
		}
		fv = fv.Elem()
	}
	if fv.Kind() != reflect.Map || fv.IsNil() || fv.Len() == 0 {
		return out, 0, nil
	}

	type collectorEntry struct {
		key     string
		encoded []byte
		raw     RawMessage
	}
	entries := make([]collectorEntry, 0, fv.Len())

	iter := fv.MapRange()
	for iter.Next() {
		keyValue := iter.Key()
		if keyValue.Kind() != reflect.String {
			return out, 0, &UnsupportedTypeError{Type: fv.Type()}
		}
		key := keyValue.String()

		value := iter.Value()
		if value.Kind() == reflect.Interface {
			if value.IsNil() {
				value = reflect.Value{}
			} else {
				value = value.Elem()
			}
		}
		var raw RawMessage
		if value.IsValid() && value.Kind() == reflect.Slice && value.Type().Elem().Kind() == reflect.Uint8 {
			raw = RawMessage(value.Bytes())
		} else if !value.IsValid() {
			raw = nil
		} else {
			return out, 0, &UnsupportedTypeError{Type: value.Type()}
		}

		encodedKey := make([]byte, 0, encodedHeadLength(uint64(len(key)))+len(key))
		encodedKey = appendHead(encodedKey, byte(cborTypeTextString), uint64(len(key)))
		encodedKey = append(encodedKey, key...)

		entries = append(entries, collectorEntry{key: key, encoded: encodedKey, raw: raw})
	}

	sort.Slice(entries, func(i, j int) bool {
		return bytes.Compare(entries[i].encoded, entries[j].encoded) < 0
	})

	count = 0
	for _, entry := range entries {
		out = append(out, entry.encoded...)
		if len(entry.raw) == 0 {
			// Match RawMessage.MarshalCBOR: a nil/empty raw value is CBOR null.
			out = append(out, cborNil)
		} else {
			if err = validateRawCBORValue(entry.raw, em); err != nil {
				return out, count, fmt.Errorf("cbor: unknown field %q has an invalid raw CBOR value: %w", entry.key, err)
			}
			out = append(out, entry.raw...)
		}
		count++
	}
	return out, count, nil
}
