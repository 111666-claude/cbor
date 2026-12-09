// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"bytes"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

// Acceptance vector for unknown-field collection:
//
//	a2                          map(2)
//	  62 69 64                 text "id"
//	    01                     uint 1
//	  66 66 75 74 75 72 65     text "future"
//	    a1 61 78 02            map(1) { text "x": uint 2 }
const (
	ufFixedVectorHex = "a26269640166667574757265a1617802"
	ufFutureRawHex   = "a1617802"
)

var (
	ufFixedVector = mustHexDecode(ufFixedVectorHex)
	ufFutureRaw   = mustHexDecode(ufFutureRawHex)
)

// ufFixedConfig is the canonical target: known field "id" plus an explicit
// UnknownFields collector marked with the "unknown" tag option.
type ufFixedConfig struct {
	ID    int           `cbor:"id"`
	Extra UnknownFields `cbor:",unknown"`
}

// ufBareTypeConfig declares the collector via the dedicated type alone.
type ufBareTypeConfig struct {
	ID    int `cbor:"id"`
	Extra UnknownFields
}

// ufRawMapConfig declares the collector as map[string]RawMessage with marker.
type ufRawMapConfig struct {
	ID    int                   `cbor:"id"`
	Extra map[string]RawMessage `cbor:",unknown"`
}

// ufKnownOnlyConfig has no collector; it documents default behavior.
type ufKnownOnlyConfig struct {
	ID int `cbor:"id"`
}

// ufRawOnlyConfig has only a collector field.
type ufRawOnlyConfig struct {
	Extra UnknownFields `cbor:",unknown"`
}

func assertUfFutureRaw(t *testing.T, extra UnknownFields) {
	t.Helper()
	raw, ok := extra["future"]
	if !ok {
		t.Fatalf("collector map %v is missing key %q", extra, "future")
	}
	if !bytes.Equal([]byte(raw), ufFutureRaw) {
		t.Fatalf("collected raw value = %x, want %x", []byte(raw), ufFutureRaw)
	}
}

func TestUnknownFieldsFixedVector(t *testing.T) {
	testCases := []struct {
		name   string
		decode func() (int, UnknownFields)
	}{
		{
			name: "UnknownFields type with unknown tag option",
			decode: func() (int, UnknownFields) {
				var cfg ufFixedConfig
				if err := Unmarshal(ufFixedVector, &cfg); err != nil {
					t.Fatalf("Unmarshal: unexpected error: %v", err)
				}
				return cfg.ID, cfg.Extra
			},
		},
		{
			name: "bare UnknownFields type",
			decode: func() (int, UnknownFields) {
				var cfg ufBareTypeConfig
				if err := Unmarshal(ufFixedVector, &cfg); err != nil {
					t.Fatalf("Unmarshal: unexpected error: %v", err)
				}
				return cfg.ID, cfg.Extra
			},
		},
		{
			name: "map[string]RawMessage with unknown tag option",
			decode: func() (int, UnknownFields) {
				var cfg ufRawMapConfig
				if err := Unmarshal(ufFixedVector, &cfg); err != nil {
					t.Fatalf("Unmarshal: unexpected error: %v", err)
				}
				// Convert the concrete map to UnknownFields for assertions.
				converted := make(UnknownFields, len(cfg.Extra))
				for k, v := range cfg.Extra {
					converted[k] = v
				}
				return cfg.ID, converted
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			id, extra := tc.decode()
			if id != 1 {
				t.Fatalf("known field id = %d, want 1", id)
			}
			assertUfFutureRaw(t, extra)

			// Re-encoding the decoded value must reproduce the exact input
			// bytes: known field stays first (declaration order) and the
			// single collected entry follows with its original raw value.
			var reencoded []byte
			var err error
			switch tc.name {
			case "UnknownFields type with unknown tag option":
				cfg := ufFixedConfig{ID: 1, Extra: extra}
				reencoded, err = Marshal(cfg)
			case "bare UnknownFields type":
				cfg := ufBareTypeConfig{ID: 1, Extra: extra}
				reencoded, err = Marshal(cfg)
			case "map[string]RawMessage with unknown tag option":
				cfg := ufRawMapConfig{ID: 1, Extra: map[string]RawMessage(extra)}
				reencoded, err = Marshal(cfg)
			}
			if err != nil {
				t.Fatalf("Marshal: unexpected error: %v", err)
			}
			if !bytes.Equal(reencoded, ufFixedVector) {
				t.Fatalf("re-encoded bytes = %x, want %x", reencoded, ufFixedVector)
			}
		})
	}
}

// TestUnknownFieldsDefaultSemanticsUnchanged verifies that without an
// explicitly marked collector the unknown key is discarded exactly as before:
// decoding the fixed vector into the known-only struct yields id=1 and
// re-encoding produces only the id pair (a1 62 69 64 01).
func TestUnknownFieldsDefaultSemanticsUnchanged(t *testing.T) {
	var cfg ufKnownOnlyConfig
	if err := Unmarshal(ufFixedVector, &cfg); err != nil {
		t.Fatalf("Unmarshal: unexpected error: %v", err)
	}
	if cfg.ID != 1 {
		t.Fatalf("id = %d, want 1", cfg.ID)
	}
	out, err := Marshal(cfg)
	if err != nil {
		t.Fatalf("Marshal: unexpected error: %v", err)
	}
	want := mustHexDecode("a162696401") // map{ "id": 1 }
	if !bytes.Equal(out, want) {
		t.Fatalf("Marshal without collector = %x, want %x (future must be dropped)", out, want)
	}

	// A plain map[string]RawMessage field without the collector marker is an
	// ordinary named field: the unmatched "future" key does not populate it.
	type plainRawMap struct {
		ID    int `cbor:"id"`
		Extra map[string]RawMessage
	}
	var plain plainRawMap
	if err := Unmarshal(ufFixedVector, &plain); err != nil {
		t.Fatalf("Unmarshal plain map: unexpected error: %v", err)
	}
	if plain.Extra != nil {
		t.Fatalf("ordinary map field = %v, want nil", plain.Extra)
	}
}

// ufNestedInner has its own collector for keys inside the "inner" map.
type ufNestedInner struct {
	X    int           `cbor:"x"`
	More UnknownFields `cbor:",unknown"`
}

// ufNestedOuter nests ufNestedInner under "inner" and also collects keys at
// the outer map level.
type ufNestedOuter struct {
	ID    int           `cbor:"id"`
	Inner ufNestedInner `cbor:"inner"`
	Extra UnknownFields `cbor:",unknown"`
}

// ufNestedOuterPtr uses a pointer to the nested struct to exercise allocation.
type ufNestedOuterPtr struct {
	ID    int            `cbor:"id"`
	Inner *ufNestedInner `cbor:"inner"`
	Extra UnknownFields  `cbor:",unknown"`
}

// a3 { id:1, inner: a2 { x:5, future: a1 {x:2} }, top: 04 }
var ufNestedVector = mustHexDecode(
	"a3" +
		"62696401" + // "id": 1
		"65696e6e6572" + // "inner"
		"a2" + // inner map(2)
		"617805" + // "x": 5
		"66667574757265" + // "future"
		ufFutureRawHex + // a1 61 78 02
		"63746f7004") // "top": 4

func TestUnknownFieldsNested(t *testing.T) {
	var outer ufNestedOuter
	if err := Unmarshal(ufNestedVector, &outer); err != nil {
		t.Fatalf("Unmarshal nested: unexpected error: %v", err)
	}
	if outer.ID != 1 {
		t.Fatalf("outer id = %d, want 1", outer.ID)
	}
	if outer.Inner.X != 5 {
		t.Fatalf("inner x = %d, want 5", outer.Inner.X)
	}
	assertUfFutureRaw(t, outer.Inner.More)
	topRaw, ok := outer.Extra["top"]
	if !ok {
		t.Fatalf("outer collector missing %q: %v", "top", outer.Extra)
	}
	if want := []byte{0x04}; !bytes.Equal([]byte(topRaw), want) {
		t.Fatalf("outer top raw = %x, want %x", topRaw, want)
	}

	out, err := Marshal(outer)
	if err != nil {
		t.Fatalf("Marshal nested: unexpected error: %v", err)
	}
	if !bytes.Equal(out, ufNestedVector) {
		t.Fatalf("nested roundtrip = %x, want %x", out, ufNestedVector)
	}

	// Pointer-to-nested variant: the nested struct is allocated and its own
	// collector works.
	var ptrOuter ufNestedOuterPtr
	if err := Unmarshal(ufNestedVector, &ptrOuter); err != nil {
		t.Fatalf("Unmarshal nested pointer: unexpected error: %v", err)
	}
	if ptrOuter.Inner == nil {
		t.Fatal("pointer nested struct was not allocated")
	}
	if ptrOuter.Inner.X != 5 {
		t.Fatalf("pointer inner x = %d, want 5", ptrOuter.Inner.X)
	}
	assertUfFutureRaw(t, ptrOuter.Inner.More)
	if _, ok := ptrOuter.Extra["top"]; !ok {
		t.Fatalf("pointer outer collector missing top: %v", ptrOuter.Extra)
	}
}

// Conflict fixture types. Each must be rejected with an explicit error rather
// than silently dropping fields or overwriting the collector.

type ufConflictTagName struct {
	ID  int           `cbor:"id"`
	Bad UnknownFields `cbor:"id,unknown"` // collector name "id" collides with ID
}

type ufConflictGoName struct {
	Known   int           `cbor:"Unknown"`
	Unknown UnknownFields // bare collector whose Go name is "Unknown"
}

type ufConflictTwoCollectors struct {
	A UnknownFields `cbor:",unknown"`
	B UnknownFields `cbor:",unknown"`
}

type ufConflictKeyAsInt struct {
	A UnknownFields `cbor:",keyasint,unknown"`
}

type ufConflictBadType struct {
	A map[string]int `cbor:",unknown"`
}

type ufConflictToArray struct {
	_ struct{}      `cbor:",toarray"`
	A UnknownFields `cbor:",unknown"`
}

func TestUnknownFieldsConflicts(t *testing.T) {
	testCases := []struct {
		name    string
		v       any
		wantMsg string
	}{
		{
			name:    "collector tag name collides with known field",
			v:       &ufConflictTagName{},
			wantMsg: "conflicts with field",
		},
		{
			name:    "collector Go name collides with tagged known field",
			v:       &ufConflictGoName{},
			wantMsg: "conflicts with field",
		},
		{
			name:    "two collector fields",
			v:       &ufConflictTwoCollectors{},
			wantMsg: "more than one unknown-fields collector",
		},
		{
			name:    "collector with keyasint",
			v:       &ufConflictKeyAsInt{},
			wantMsg: "cannot use keyasint",
		},
		{
			name:    "collector with unsupported map value type",
			v:       &ufConflictBadType{},
			wantMsg: "must be of type cbor.UnknownFields or map[string]cbor.RawMessage",
		},
		{
			name:    "collector with toarray",
			v:       &ufConflictToArray{},
			wantMsg: "cannot be used with the toarray or toindefarray",
		},
	}

	emptyMap := mustHexDecode("a0")
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := Unmarshal(emptyMap, tc.v); err == nil ||
				!strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("Unmarshal error = %v, want error containing %q", err, tc.wantMsg)
			}
			// Encoding must report the same configuration error.
			if _, err := Marshal(tc.v); err == nil ||
				!strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("Marshal error = %v, want error containing %q", err, tc.wantMsg)
			}
		})
	}
}

// ufDupConfig has a single collector for duplicate-key tests.
type ufDupConfig struct {
	Extra UnknownFields `cbor:",unknown"`
}

// a2 { "future": a1{ "x": 2 }, "future": 2 } — duplicate text key.
var ufDupVector = mustHexDecode("a266667574757265a16178026666757475726502")

func TestUnknownFieldsDuplicateKeys(t *testing.T) {
	t.Run("enforced returns DupMapKeyError", func(t *testing.T) {
		dm := mustDecMode(t, DecOptions{DupMapKey: DupMapKeyEnforcedAPF})
		var cfg ufDupConfig
		err := dm.Unmarshal(ufDupVector, &cfg)
		var dupErr *DupMapKeyError
		if !errors.As(err, &dupErr) {
			t.Fatalf("error = %T (%v), want *DupMapKeyError", err, err)
		}
		if dupErr.Index != 1 {
			t.Fatalf("DupMapKeyError.Index = %d, want 1", dupErr.Index)
		}
		if dupErr.Key != "future" {
			t.Fatalf("DupMapKeyError.Key = %#v, want %q", dupErr.Key, "future")
		}
	})

	t.Run("quiet keeps first occurrence without overwrite", func(t *testing.T) {
		var cfg ufDupConfig
		if err := Unmarshal(ufDupVector, &cfg); err != nil {
			t.Fatalf("Unmarshal with default DupMapKeyQuiet: unexpected error: %v", err)
		}
		if len(cfg.Extra) != 1 {
			t.Fatalf("collector has %d entries, want 1 (duplicate key must not overwrite/add)", len(cfg.Extra))
		}
		assertUfFutureRaw(t, cfg.Extra) // first value is a1 61 78 02
	})
}

// TestUnknownFieldsStrictUnknownOption verifies that the existing
// ExtraDecErrorUnknownField option keeps its contract and takes precedence
// over collection.
func TestUnknownFieldsStrictUnknownOption(t *testing.T) {
	dm := mustDecMode(t, DecOptions{ExtraReturnErrors: ExtraDecErrorUnknownField})
	var cfg ufFixedConfig
	err := dm.Unmarshal(ufFixedVector, &cfg)
	var unknownErr *UnknownFieldError
	if !errors.As(err, &unknownErr) {
		t.Fatalf("error = %T (%v), want *UnknownFieldError", err, err)
	}
	if unknownErr.Index != 1 {
		t.Fatalf("UnknownFieldError.Index = %d, want 1 (the future pair)", unknownErr.Index)
	}
}

func TestUnknownFieldsInvalidRawValue(t *testing.T) {
	t.Run("malformed raw value is rejected on encode", func(t *testing.T) {
		cfg := ufRawOnlyConfig{Extra: UnknownFields{"bad": RawMessage{0xff}}} // break code alone
		if _, err := Marshal(cfg); err == nil || !strings.Contains(err.Error(), "invalid raw CBOR value") {
			t.Fatalf("Marshal error = %v, want invalid raw CBOR value error", err)
		}

		truncated := ufRawOnlyConfig{Extra: UnknownFields{"bad": RawMessage{0xa1}}} // map head without pairs
		if _, err := Marshal(truncated); err == nil || !strings.Contains(err.Error(), "invalid raw CBOR value") {
			t.Fatalf("Marshal truncated raw error = %v, want invalid raw CBOR value error", err)
		}
	})

	t.Run("empty raw value encodes as CBOR null", func(t *testing.T) {
		cfg := ufRawOnlyConfig{Extra: UnknownFields{"n": nil}}
		out, err := Marshal(cfg)
		if err != nil {
			t.Fatalf("Marshal: unexpected error: %v", err)
		}
		want := mustHexDecode("a1616ef6") // map{ "n": null }
		if !bytes.Equal(out, want) {
			t.Fatalf("empty raw encode = %x, want %x", out, want)
		}
	})
}

// TestUnknownFieldsDeterministicOrdering verifies collected keys are emitted
// in bytewise key order so re-encoding is deterministic.
func TestUnknownFieldsDeterministicOrdering(t *testing.T) {
	// a3 { "id": 1, "z": 1, "a": 2 } — unknown keys arrive out of order.
	input := mustHexDecode("a362696401617a01616102")
	var cfg ufFixedConfig
	if err := Unmarshal(input, &cfg); err != nil {
		t.Fatalf("Unmarshal: unexpected error: %v", err)
	}
	if got := []byte(cfg.Extra["a"]); !bytes.Equal(got, []byte{0x02}) {
		t.Fatalf("Extra[a] = %x, want 02", got)
	}
	if got := []byte(cfg.Extra["z"]); !bytes.Equal(got, []byte{0x01}) {
		t.Fatalf("Extra[z] = %x, want 01", got)
	}

	out, err := Marshal(cfg)
	if err != nil {
		t.Fatalf("Marshal: unexpected error: %v", err)
	}
	// Known field first (declaration order), then collected keys bytewise: a, z.
	want := mustHexDecode("a362696401616102617a01")
	if !bytes.Equal(out, want) {
		t.Fatalf("ordered encode = %x, want %x", out, want)
	}

	// The deterministic output round-trips back to the same data.
	var back ufFixedConfig
	if err := Unmarshal(out, &back); err != nil {
		t.Fatalf("roundtrip Unmarshal: %v", err)
	}
	if back.ID != 1 || len(back.Extra) != 2 {
		t.Fatalf("roundtrip result = id %d extra %v", back.ID, back.Extra)
	}
}

// ufManyCollectorConfig exercises the map-head rewrite/shift when the
// collector contributes more entries than the field slot it occupies.
type ufManyCollectorConfig struct {
	ID  int           `cbor:"id,omitempty"`
	Unk UnknownFields `cbor:",unknown"`
}

func TestUnknownFieldsManyEntriesHeadRewrite(t *testing.T) {
	cfg := ufManyCollectorConfig{Unk: UnknownFields{}}
	for i := range 23 {
		cfg.Unk[string(rune('a'+i))] = RawMessage{0x01}
	}
	out, err := Marshal(cfg)
	if err != nil {
		t.Fatalf("Marshal: unexpected error: %v", err)
	}
	// id is omitted (zero + omitempty), so the map has 23 pairs and the head
	// must be the one-byte map(23) encoding 0xb7 (the reserved head for the
	// 24-slot upper bound was two bytes and is shifted).
	if out[0] != 0xb7 {
		t.Fatalf("first byte = %02x, want b7 (map(23))", out[0])
	}

	var back ufManyCollectorConfig
	if err := Unmarshal(out, &back); err != nil {
		t.Fatalf("Unmarshal: unexpected error: %v", err)
	}
	if len(back.Unk) != 23 {
		t.Fatalf("collected %d entries, want 23", len(back.Unk))
	}
}

func TestUnknownFieldsDecoderStream(t *testing.T) {
	dec := NewDecoder(bytes.NewReader(ufFixedVector))
	var cfg ufFixedConfig
	if err := dec.Decode(&cfg); err != nil {
		t.Fatalf("Decoder.Decode: unexpected error: %v", err)
	}
	if cfg.ID != 1 {
		t.Fatalf("id = %d, want 1", cfg.ID)
	}
	assertUfFutureRaw(t, cfg.Extra)

	// The streaming decoder copies raw values into its own buffer management,
	// so a second Decode of a fresh reader still works.
	dec2 := mustDecMode(t, DecOptions{}).NewDecoder(bytes.NewReader(ufNestedVector))
	var nested ufNestedOuter
	if err := dec2.Decode(&nested); err != nil {
		t.Fatalf("nested Decoder.Decode: unexpected error: %v", err)
	}
	assertUfFutureRaw(t, nested.Inner.More)
}

// ufEmbeddedExtra is embedded (promoted) into ufPromoted so its collector
// receives keys at the outer map level.
type ufEmbeddedExtra struct {
	Extra UnknownFields `cbor:",unknown"`
}

type ufPromoted struct {
	ID int `cbor:"id"`
	ufEmbeddedExtra
}

func TestUnknownFieldsEmbeddedPromotion(t *testing.T) {
	var cfg ufPromoted
	if err := Unmarshal(ufFixedVector, &cfg); err != nil {
		t.Fatalf("Unmarshal promoted: unexpected error: %v", err)
	}
	if cfg.ID != 1 {
		t.Fatalf("id = %d, want 1", cfg.ID)
	}
	assertUfFutureRaw(t, cfg.Extra)

	out, err := Marshal(cfg)
	if err != nil {
		t.Fatalf("Marshal promoted: unexpected error: %v", err)
	}
	if !bytes.Equal(out, ufFixedVector) {
		t.Fatalf("promoted roundtrip = %x, want %x", out, ufFixedVector)
	}
}

func TestUnknownFieldsReusesExistingMap(t *testing.T) {
	cfg := ufFixedConfig{
		ID:    1,
		Extra: UnknownFields{"keep": RawMessage{0x01}}, // pre-existing entry
	}
	if err := Unmarshal(ufFixedVector, &cfg); err != nil {
		t.Fatalf("Unmarshal: unexpected error: %v", err)
	}
	if _, ok := cfg.Extra["keep"]; !ok {
		t.Fatalf("pre-existing collector entry was lost: %v", cfg.Extra)
	}
	assertUfFutureRaw(t, cfg.Extra)

	out, err := Marshal(cfg)
	if err != nil {
		t.Fatalf("Marshal: unexpected error: %v", err)
	}
	var back ufFixedConfig
	if err := Unmarshal(out, &back); err != nil {
		t.Fatalf("roundtrip Unmarshal: %v", err)
	}
	if len(back.Extra) != 2 {
		t.Fatalf("roundtrip collector entries = %d, want 2 (keep + future)", len(back.Extra))
	}
	if _, ok := back.Extra["keep"]; !ok {
		t.Fatal("roundtrip lost keep entry")
	}
	assertUfFutureRaw(t, back.Extra)
}

func TestUnknownFieldsEncodingSortModes(t *testing.T) {
	input := mustHexDecode("a362696401617a01616102")
	var cfg ufFixedConfig
	if err := Unmarshal(input, &cfg); err != nil {
		t.Fatalf("Unmarshal: unexpected error: %v", err)
	}

	for _, sortCase := range []struct {
		name string
		mode SortMode
	}{
		{"SortNone", SortNone},
		{"SortBytewiseLexical", SortBytewiseLexical},
		{"SortLengthFirst", SortLengthFirst},
		{"SortFastShuffle", SortFastShuffle},
	} {
		t.Run(sortCase.name, func(t *testing.T) {
			em := mustEncMode(t, EncOptions{Sort: sortCase.mode})
			out, err := em.Marshal(cfg)
			if err != nil {
				t.Fatalf("Marshal with Sort=%v: unexpected error: %v", sortCase.mode, err)
			}
			var back ufFixedConfig
			if err := Unmarshal(out, &back); err != nil {
				t.Fatalf("roundtrip Unmarshal after Sort=%v: %v", sortCase.mode, err)
			}
			if back.ID != 1 || len(back.Extra) != 2 {
				t.Fatalf("roundtrip after Sort=%v: id=%d extra=%v", sortCase.mode, back.ID, back.Extra)
			}
			if got := []byte(back.Extra["a"]); !bytes.Equal(got, []byte{0x02}) {
				t.Fatalf("Extra[a] after Sort=%v = %x, want 02", sortCase.mode, got)
			}
		})
	}
}

// TestUnknownFieldsCaseInsensitiveKnownMatch ensures the collector only
// receives keys that match no known field, including the case-insensitive
// fallback.
func TestUnknownFieldsCaseInsensitiveKnownMatch(t *testing.T) {
	// {"ID": 2} matches field "id" via the default case-insensitive fallback.
	input := mustHexDecode("a162494402")
	var cfg ufFixedConfig
	if err := Unmarshal(input, &cfg); err != nil {
		t.Fatalf("Unmarshal: unexpected error: %v", err)
	}
	if cfg.ID != 2 {
		t.Fatalf("id = %d, want 2", cfg.ID)
	}
	if len(cfg.Extra) != 0 {
		t.Fatalf("case-insensitive known key was collected: %v", cfg.Extra)
	}
}

func TestUnknownFieldsCollectorOmitEmpty(t *testing.T) {
	type cfg struct {
		ID    int           `cbor:"id"`
		Extra UnknownFields `cbor:",unknown,omitempty"`
	}

	// Nil/empty collector with omitempty emits only the known field.
	var empty cfg
	out, err := Marshal(empty)
	if err != nil {
		t.Fatalf("Marshal empty: unexpected error: %v", err)
	}
	if want := mustHexDecode("a162696400"); !bytes.Equal(out, want) {
		t.Fatalf("empty collector encode = %x, want %x", out, want)
	}

	// A populated collector still emits all entries despite omitempty.
	populated := cfg{ID: 1, Extra: UnknownFields{"future": RawMessage(ufFutureRaw)}}
	out, err = Marshal(populated)
	if err != nil {
		t.Fatalf("Marshal populated: unexpected error: %v", err)
	}
	if !bytes.Equal(out, ufFixedVector) {
		t.Fatalf("populated omitempty collector encode = %x, want %x", out, ufFixedVector)
	}
}

// TestUnknownFieldsByteStringKeyNotCollected ensures only text-string keys
// are collected; byte-string keys keep the existing unmatched-key behavior.
func TestUnknownFieldsByteStringKeyNotCollected(t *testing.T) {
	// { h'x': 1 } with byte-string field-name matching allowed; "x" matches
	// no field, so it is skipped rather than collected as a string key.
	input := mustHexDecode("a1417801")
	dm := mustDecMode(t, DecOptions{FieldNameByteString: FieldNameByteStringAllowed})
	var cfg ufFixedConfig
	if err := dm.Unmarshal(input, &cfg); err != nil {
		t.Fatalf("Unmarshal: unexpected error: %v", err)
	}
	if len(cfg.Extra) != 0 {
		t.Fatalf("byte-string key was collected: %v", cfg.Extra)
	}
}

// ufPtrCollectorConfig uses a pointer to the collector map type.
type ufPtrCollectorConfig struct {
	ID    int            `cbor:"id"`
	Extra *UnknownFields `cbor:",unknown"`
}

// ufTaggedNameConfig gives the collector an explicit, non-colliding field
// name, which still marks it as the collector because of the "unknown" option.
type ufTaggedNameConfig struct {
	ID    int                   `cbor:"id"`
	Extra map[string]RawMessage `cbor:"Extra,unknown"`
}

// ufRawBytes is a named byte-slice element type.
type ufRawBytes []byte

type ufNamedElemConfig struct {
	ID    int                   `cbor:"id"`
	Extra map[string]ufRawBytes `cbor:",unknown"`
}

func TestUnknownFieldsCollectorTypeVariants(t *testing.T) {
	t.Run("pointer to UnknownFields", func(t *testing.T) {
		var cfg ufPtrCollectorConfig
		if err := Unmarshal(ufFixedVector, &cfg); err != nil {
			t.Fatalf("Unmarshal: unexpected error: %v", err)
		}
		if cfg.Extra == nil {
			t.Fatal("pointer collector was not allocated")
		}
		assertUfFutureRaw(t, *cfg.Extra)
		out, err := Marshal(cfg)
		if err != nil {
			t.Fatalf("Marshal: unexpected error: %v", err)
		}
		if !bytes.Equal(out, ufFixedVector) {
			t.Fatalf("pointer collector roundtrip = %x, want %x", out, ufFixedVector)
		}
	})

	t.Run("collector with explicit field name", func(t *testing.T) {
		var cfg ufTaggedNameConfig
		if err := Unmarshal(ufFixedVector, &cfg); err != nil {
			t.Fatalf("Unmarshal: unexpected error: %v", err)
		}
		if got := cfg.Extra["future"]; !bytes.Equal(got, ufFutureRaw) {
			t.Fatalf("collected raw = %x, want %x", got, ufFutureRaw)
		}
		out, err := Marshal(cfg)
		if err != nil {
			t.Fatalf("Marshal: unexpected error: %v", err)
		}
		if !bytes.Equal(out, ufFixedVector) {
			t.Fatalf("tagged-name collector roundtrip = %x, want %x", out, ufFixedVector)
		}
	})

	t.Run("named byte-slice element type", func(t *testing.T) {
		var cfg ufNamedElemConfig
		if err := Unmarshal(ufFixedVector, &cfg); err != nil {
			t.Fatalf("Unmarshal: unexpected error: %v", err)
		}
		raw, ok := cfg.Extra["future"]
		if !ok {
			t.Fatalf("missing future: %v", cfg.Extra)
		}
		if !bytes.Equal([]byte(raw), ufFutureRaw) {
			t.Fatalf("named elem raw = %x, want %x", raw, ufFutureRaw)
		}
		out, err := Marshal(cfg)
		if err != nil {
			t.Fatalf("Marshal: unexpected error: %v", err)
		}
		if !bytes.Equal(out, ufFixedVector) {
			t.Fatalf("named elem roundtrip = %x, want %x", out, ufFixedVector)
		}
	})
}

// UfEmbeddedPtrExtra is embedded as a pointer into ufPromotedPtr. The embedded
// type name is exported so the anonymous pointer field is settable by reflect
// when it starts nil.
type UfEmbeddedPtrExtra struct {
	Extra UnknownFields `cbor:",unknown"`
}

type ufPromotedPtr struct {
	ID int `cbor:"id"`
	*UfEmbeddedPtrExtra
}

func TestUnknownFieldsNilPointerEmbeddedCollector(t *testing.T) {
	// Decoding allocates the nil embedded pointer and its collector.
	var cfg ufPromotedPtr
	if err := Unmarshal(ufFixedVector, &cfg); err != nil {
		t.Fatalf("Unmarshal: unexpected error: %v", err)
	}
	if cfg.UfEmbeddedPtrExtra == nil {
		t.Fatal("nil pointer to embedded struct was not allocated")
	}
	assertUfFutureRaw(t, cfg.Extra)
	out, err := Marshal(cfg)
	if err != nil {
		t.Fatalf("Marshal decoded: unexpected error: %v", err)
	}
	if !bytes.Equal(out, ufFixedVector) {
		t.Fatalf("pointer embedded roundtrip = %x, want %x", out, ufFixedVector)
	}

	// Encoding a zero value with a nil embedded pointer must not mutate or
	// panic; the absent collector contributes no entries.
	var zero ufPromotedPtr
	outZero, err := Marshal(zero)
	if err != nil {
		t.Fatalf("Marshal zero: unexpected error: %v", err)
	}
	wantZero := mustHexDecode("a162696400") // map{ "id": 0 }
	if !bytes.Equal(outZero, wantZero) {
		t.Fatalf("zero pointer-embedded encode = %x, want %x", outZero, wantZero)
	}
	if zero.UfEmbeddedPtrExtra != nil {
		t.Fatal("encoding must not allocate a nil embedded pointer")
	}
}

// TestUnknownFieldsCanonicalSort verifies collected entries participate in the
// global map ordering for canonical sort modes, rather than being appended as
// an out-of-order block after the known fields.
func TestUnknownFieldsCanonicalSort(t *testing.T) {
	type Config struct {
		Z     int           `cbor:"z"`
		Extra UnknownFields `cbor:",unknown"`
	}
	// Known field "z" (1-byte key) and collected keys "a" (1-byte) and "bb"
	// (2-byte) force the collected entries to be interleaved with the known
	// field under both canonical orders.
	cfg := Config{Z: 1, Extra: UnknownFields{
		"a":  RawMessage{0x02},
		"bb": RawMessage{0x03},
	}}

	cases := []struct {
		name    string
		mode    SortMode
		wantHex string
	}{
		{"SortBytewiseLexical", SortBytewiseLexical, "a3616102617a0162626203"},
		{"SortLengthFirst", SortLengthFirst, "a3616102617a0162626203"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			em := mustEncMode(t, EncOptions{Sort: tc.mode})
			out, err := em.Marshal(cfg)
			if err != nil {
				t.Fatalf("Marshal: unexpected error: %v", err)
			}
			if got, want := hex.EncodeToString(out), tc.wantHex; got != want {
				t.Fatalf("encoded = %s, want %s", got, want)
			}
			// The output must still be valid and round-trip.
			var back Config
			if err := Unmarshal(out, &back); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			if back.Z != 1 || len(back.Extra) != 2 {
				t.Fatalf("roundtrip = z %d extra %v", back.Z, back.Extra)
			}
		})
	}
}

// TestUnknownFieldsEncodeCollision verifies that a collected key colliding with
// an actually-encoded known field key is rejected instead of emitting a map
// containing a duplicate key. A known field omitted by omitempty does not
// collide.
func TestUnknownFieldsEncodeCollision(t *testing.T) {
	type Config struct {
		ID    int           `cbor:"id"`
		Extra UnknownFields `cbor:",unknown"`
	}

	cfg := Config{ID: 1, Extra: UnknownFields{"id": RawMessage{0x02}}}
	if _, err := Marshal(cfg); err == nil || !strings.Contains(err.Error(), "conflicts with known field") {
		t.Fatalf("Marshal error = %v, want conflict error", err)
	}

	type OmitConfig struct {
		ID    int           `cbor:"id,omitempty"`
		Extra UnknownFields `cbor:",unknown"`
	}
	// ID is zero and omitted, so collecting "id" is well-defined.
	omit := OmitConfig{Extra: UnknownFields{"id": RawMessage{0x02}}}
	out, err := Marshal(omit)
	if err != nil {
		t.Fatalf("Marshal omitempty collision: unexpected error: %v", err)
	}
	if got, want := hex.EncodeToString(out), "a162696402"; got != want {
		t.Fatalf("omitempty encode = %s, want %s", got, want)
	}
}

// TestUnknownFieldsNestedConflict verifies a collector/known-field name
// conflict inside a nested struct is reported, not silently resolved.
func TestUnknownFieldsNestedConflict(t *testing.T) {
	type Inner struct {
		ID    int           `cbor:"id"`
		Extra UnknownFields `cbor:"id,unknown"`
	}
	type Outer struct {
		Inner Inner `cbor:"inner"`
	}
	var v Outer
	if err := Unmarshal(mustHexDecode("a165696e6e6572a0"), &v); err == nil ||
		!strings.Contains(err.Error(), "conflicts with field") {
		t.Fatalf("nested conflict Unmarshal error = %v, want conflict error", err)
	}
	if _, err := Marshal(v); err == nil || !strings.Contains(err.Error(), "conflicts with field") {
		t.Fatalf("nested conflict Marshal error = %v, want conflict error", err)
	}
}
