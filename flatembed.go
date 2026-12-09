// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// hasFlattenStructOption reports whether the special "_" struct field's cbor
// tag requests flat embedding of anonymous embedded maps. The accepted tokens
// are "flatten" (canonical) and a few aliases.
func hasFlattenStructOption(structOptions string) bool {
	for _, token := range strings.Split(structOptions, ",") {
		switch token {
		case "flatten", "flat", "inline", "flattenmap", "flatmap":
			return true
		}
	}
	return false
}

// flattenActive reports whether field f is merged into the enclosing struct
// map under the given struct-level option (the "_" tag) and mode-level
// FlattenEmbeddedMaps option. An explicit per-field "flatten" tag is always
// active, regardless of the other opt-ins.
func flattenActive(f *field, structOption, modeOption bool) bool {
	if f.flatten {
		return true
	}
	return f.embeddedMap && (structOption || modeOption)
}

// flattenMapType returns the map type of a flatten field, dereferencing any
// number of pointers. The second return value is false if t is not a map
// type.
func flattenMapType(t reflect.Type) (reflect.Type, bool) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Map {
		return nil, false
	}
	return t, true
}

// validateFlattenFields validates explicit per-field flatten tags. A flatten
// field must have a map type, and flattening cannot be combined with the
// array-shaped struct options toarray/toindefarray.
func validateFlattenFields(t reflect.Type, flds fields, arrayShape bool) error {
	for _, f := range flds {
		if !f.flatten {
			continue
		}
		if _, ok := flattenMapType(f.typ); !ok {
			return fmt.Errorf("cbor: flatten tag on field %q of %v requires a map type, got %v", f.name, t, f.typ)
		}
		if arrayShape {
			return fmt.Errorf("cbor: struct %v cannot use the flatten field option with toarray or toindefarray", t)
		}
	}
	return nil
}

// effectiveStructKeyBytes returns the CBOR key bytes the encoder writes for a
// struct field under em, honoring FieldNameToByteString for text field names.
func effectiveStructKeyBytes(f *encodingField, em *encMode) []byte {
	if !f.keyAsInt && em.fieldName == FieldNameToByteString {
		return f.cborNameByteString
	}
	return f.cborName
}

// flattenMapValue dereferences a (possibly nil) pointer to a map field value
// and returns the map. A nil map, nil pointer, or non-map value yields
// ok=false so the caller emits no entries.
func flattenMapValue(fv reflect.Value) (reflect.Value, bool) {
	for fv.Kind() == reflect.Pointer {
		if fv.IsNil() {
			return reflect.Value{}, false
		}
		fv = fv.Elem()
	}
	if fv.Kind() != reflect.Map || fv.IsNil() {
		return reflect.Value{}, false
	}
	return fv, true
}

// flattenConflictError builds the deterministic error returned when a flatten
// map contains a key whose encoded form duplicates a key already present in
// the enclosing struct map (a fixed field key, another flatten map key, or
// the flatten field's own wrapper name).
func flattenConflictError(structType reflect.Type, fieldName string, key reflect.Value) error {
	keyDesc := "<unprintable key>"
	if key.IsValid() {
		func() {
			defer func() { _ = recover() }()
			keyDesc = fmt.Sprintf("%v", key.Interface())
		}()
	}
	return fmt.Errorf("cbor: cannot flatten map field %q of %v: map key %s duplicates an existing struct map key",
		fieldName, structType, keyDesc)
}

// encodeFlatFieldEntries appends the entries of a flatten map field directly
// as pairs of the enclosing struct's CBOR map. keySet holds the encoded key
// bytes of all non-flatten struct fields and of entries already emitted by
// earlier flatten fields; a duplicate key causes a deterministic error and no
// output for the conflicting pair. It returns the number of pairs appended.
func encodeFlatFieldEntries(
	dst []byte,
	em *encMode,
	f *encodingField,
	fv reflect.Value,
	keySet map[string]struct{},
	structType reflect.Type,
) (_ []byte, pairs int, err error) {
	mv, ok := flattenMapValue(fv)
	if !ok {
		return dst, 0, nil
	}
	mapLen := mv.Len()
	if mapLen == 0 {
		return dst, 0, nil
	}

	if mapLen > 1 && (em.sort == SortLengthFirst || em.sort == SortBytewiseLexical) {
		return encodeFlatFieldEntriesSorted(dst, em, f, mv, keySet, structType, mapLen)
	}

	var keyBuf []byte
	for iter := mv.MapRange(); iter.Next(); {
		keyRV := iter.Key()
		valRV := iter.Value()

		keyBuf = keyBuf[:0]
		keyBuf, err = f.flatKeyEF(keyBuf, em, keyRV)
		if err != nil {
			return dst, pairs, err
		}

		keyText := string(keyBuf)
		if _, dup := keySet[keyText]; dup {
			return dst, pairs, flattenConflictError(structType, f.name, keyRV)
		}
		keySet[keyText] = struct{}{}

		dst = append(dst, keyBuf...)
		dst, err = f.flatValEF(dst, em, valRV)
		if err != nil {
			return dst, pairs, err
		}
		pairs++
	}
	return dst, pairs, nil
}

// encodeFlatFieldEntriesSorted encodes a flatten map's entries into a
// contiguous region and rearranges the region into the configured canonical
// key order, mirroring encodeMapFunc's sorted path.
func encodeFlatFieldEntriesSorted(
	dst []byte,
	em *encMode,
	f *encodingField,
	mv reflect.Value,
	keySet map[string]struct{},
	structType reflect.Type,
	mapLen int,
) (_ []byte, pairs int, err error) {
	kvsp := getKeyValues(mapLen)
	defer putKeyValues(kvsp)
	kvs := *kvsp

	regionBegin := len(dst)
	initial := regionBegin

	for i, iter := 0, mv.MapRange(); iter.Next(); i++ {
		keyRV := iter.Key()
		valRV := iter.Value()

		offset := len(dst) - initial
		if dst, err = f.flatKeyEF(dst, em, keyRV); err != nil {
			return dst, pairs, err
		}
		valueOffset := len(dst) - initial

		keyText := string(dst[initial+offset : initial+valueOffset])
		if _, dup := keySet[keyText]; dup {
			return dst, pairs, flattenConflictError(structType, f.name, keyRV)
		}
		keySet[keyText] = struct{}{}

		if dst, err = f.flatValEF(dst, em, valRV); err != nil {
			return dst, pairs, err
		}
		kvs[i] = keyValue{
			offset:      offset,
			valueOffset: valueOffset,
			nextOffset:  len(dst) - initial,
		}
		pairs++
	}

	dst = sortEncodedKeyValues(dst, em, kvs, regionBegin)
	return dst, pairs, nil
}

// flatMapDest resolves the addressable map value for a flatten decoding
// field, allocating the map (and a nil pointer to the map) as needed.
func (d *decoder) flatMapDest(v reflect.Value, f *decodingField) (reflect.Value, error) {
	var fv reflect.Value
	if len(f.idx) == 1 {
		fv = v.Field(f.idx[0])
	} else {
		var err error
		fv, err = getFieldValue(v, f.idx, func(p reflect.Value) (reflect.Value, error) {
			// Return a new value for a null pointer to an embedded struct field.
			if !p.CanSet() {
				return reflect.Value{}, errors.New("cbor: cannot set embedded pointer to unexported struct: " + p.Type().String())
			}
			p.Set(reflect.New(p.Type().Elem()))
			return p, nil
		})
		if err != nil {
			return reflect.Value{}, err
		}
	}
	if !fv.IsValid() {
		return reflect.Value{}, nil
	}

	if fv.Kind() == reflect.Pointer {
		if fv.IsNil() {
			if !fv.CanSet() {
				return reflect.Value{}, errors.New("cbor: cannot initialize flatten map field " + f.name + " of " + f.typ.String())
			}
			// Allocate a new pointer to a map of the field's element type.
			// reflect.New returns an addressable pointer whose Elem is the
			// (zero, nil) map; initialize that map before assigning the
			// pointer to the struct field.
			ptr := reflect.New(fv.Type().Elem())
			ptr.Elem().Set(reflect.MakeMap(fv.Type().Elem()))
			fv.Set(ptr)
			return ptr.Elem(), nil
		}
		fv = fv.Elem()
	}

	if fv.Kind() != reflect.Map {
		return reflect.Value{}, fmt.Errorf("cbor: flatten field %s of %v is not a map", f.name, f.typ)
	}
	if fv.IsNil() {
		if !fv.CanSet() {
			return reflect.Value{}, errors.New("cbor: cannot initialize flatten map field " + f.name + " of " + f.typ.String())
		}
		fv.Set(reflect.MakeMap(fv.Type()))
	}
	return fv, nil
}

// keyAssignableToMapKey reports whether keyRV (a parsed CBOR text or integer
// key) can be stored in a map with key type keyType, applying only the same
// kind of conversions the map decoder would accept.
func keyAssignableToMapKey(keyRV reflect.Value, keyType reflect.Type) (reflect.Value, bool) {
	if keyType.Kind() == reflect.Interface {
		return keyRV, true
	}
	switch {
	case keyRV.Kind() == reflect.String && keyType.Kind() == reflect.String:
		if keyRV.Type().AssignableTo(keyType) {
			return keyRV, true
		}
		if keyRV.Type().ConvertibleTo(keyType) {
			return keyRV.Convert(keyType), true
		}
	case isIntegerKind(keyRV.Kind()) && isIntegerKind(keyType.Kind()):
		if keyType.Kind() == reflect.Uint || keyType.Kind() == reflect.Uint8 ||
			keyType.Kind() == reflect.Uint16 || keyType.Kind() == reflect.Uint32 ||
			keyType.Kind() == reflect.Uint64 || keyType.Kind() == reflect.Uintptr {
			if keyRV.Int() < 0 {
				return keyRV, false
			}
		}
		if keyRV.Type().AssignableTo(keyType) {
			return keyRV, true
		}
		if keyRV.Type().ConvertibleTo(keyType) {
			return keyRV.Convert(keyType), true
		}
	}
	return keyRV, false
}

func isIntegerKind(k reflect.Kind) bool {
	switch k {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return true
	}
	return false
}

// routeFlatMapEntry tries to store an unmatched CBOR map entry into one of the
// struct's active flatten maps. keyRV holds the parsed key as a Go string
// (CBOR text/byte-string keys) or int64 (CBOR integer keys); keyAny is the
// key used for duplicate-key tracking.
//
// It returns handled=true when a flatten map accepted the entry (or an error
// occurred while storing it). handled=false means no flatten map can take the
// key and the caller must run the usual unmatched-field handling. The CBOR
// value is still unread when this function is called; on success it is consumed
// by decoding into the map element.
func (d *decoder) routeFlatMapEntry(
	v reflect.Value,
	flatFlds decodingFields,
	keyRV reflect.Value,
	keyAny any,
	i int,
	count int,
	hasSize bool,
	unmatchedKeys *map[any]struct{}, //nolint:gocritic
) (handled bool, err error) {
	for _, f := range flatFlds {
		mapType, ok := flattenMapType(f.typ)
		if !ok {
			continue
		}
		k, ok := keyAssignableToMapKey(keyRV, mapType.Key())
		if !ok {
			continue
		}

		mv, err := d.flatMapDest(v, f)
		if err != nil {
			return true, err
		}
		if !mv.IsValid() {
			// The destination could not be resolved (e.g. unexported embedded
			// pointer); report it as a decoding error rather than dropping it.
			return true, errors.New("cbor: cannot set flatten map field " + f.name + " of " + f.typ.String())
		}

		if d.dm.dupMapKey == DupMapKeyEnforcedAPF {
			if *unmatchedKeys == nil {
				*unmatchedKeys = make(map[any]struct{})
			}
			if _, dup := (*unmatchedKeys)[keyAny]; dup {
				return true, d.skipMapForDupKey(keyAny, i, count, hasSize)
			}
			(*unmatchedKeys)[keyAny] = struct{}{}
		}

		elemType := mapType.Elem()
		elemValue := reflect.New(elemType).Elem()
		if err := d.parseToValue(elemValue, getTypeInfo(elemType)); err != nil {
			if typeError, ok := err.(*UnmarshalTypeError); ok {
				typeError.StructFieldName = f.typ.String() + "." + f.name
			}
			return true, err
		}
		mv.SetMapIndex(k, elemValue)
		return true, nil
	}
	return false, nil
}
