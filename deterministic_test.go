// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"bytes"
	"errors"
	"math"
	"testing"
)

// coreDetDecMode returns a DecMode with CoreDeterministic enabled.
func coreDetDecMode(t *testing.T) DecMode {
	t.Helper()
	return mustDecMode(t, DecOptions{CoreDeterministic: true})
}

func TestCoreDeterministicReject(t *testing.T) {
	testCases := []struct {
		name    string
		hex     string
		wantErr error
	}{
		// 1800: integer 0 encoded with a non-preferred one-byte argument.
		{
			name:    "non-preferred positive integer 1800",
			hex:     "1800",
			wantErr: (*DeterministicError)(nil),
		},
		// 9f01ff: indefinite-length array [_ 1].
		{
			name:    "indefinite-length array 9f01ff",
			hex:     "9f01ff",
			wantErr: (*IndefiniteLengthError)(nil),
		},
		// a2616201616102: {"b":1,"a":2} with keys "b" then "a" (unsorted).
		{
			name:    "unsorted map keys a2616201616102",
			hex:     "a2616201616102",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "non-preferred negative integer 3817 (-24 encoded in one byte)",
			hex:     "3817",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "non-preferred array length 82180102 (length 2 in one byte)",
			hex:     "82180102",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "non-preferred map length a2180201 616101",
			hex:     "b802616101616202",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "non-preferred byte string length 5801 41 (h'a' with one-byte length)",
			hex:     "580141",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "non-preferred text string length 7801 61",
			hex:     "780161",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "non-preferred two-byte integer 1900ff",
			hex:     "1900ff",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "non-preferred four-byte integer 1a000000ff",
			hex:     "1a000000ff",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "non-preferred eight-byte integer 1b00000000000000ff",
			hex:     "1b00000000000000ff",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "non-preferred tag number d801 (tag 1 in one byte instead of c1)",
			hex:     "d80101",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "duplicate map keys a1-like a2616101616102",
			hex:     "a2616101616102",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "nested map unsorted a16161 a2616201616102 ({\"a\":{\"b\":1,\"a\":2}})",
			hex:     "a16161a2616201616102",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "non-preferred float32 fa00000000 (zero representable as float16)",
			hex:     "fa00000000",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "non-preferred float64 fb0000000000000000 (zero representable as float16)",
			hex:     "fb0000000000000000",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "non-preferred float16 NaN f97e01",
			hex:     "f97e01",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "non-preferred float32 NaN fa7fc00000",
			hex:     "fa7fc00000",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "non-preferred float64 NaN fb7ff8000000000000",
			hex:     "fb7ff8000000000000",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "non-preferred float32 fa3f800000 (1.0 representable as float16)",
			hex:     "fa3f800000",
			wantErr: (*DeterministicError)(nil),
		},
		{
			name:    "indefinite-length map bf616101ff",
			hex:     "bf616101ff",
			wantErr: (*IndefiniteLengthError)(nil),
		},
		{
			name:    "indefinite-length byte string 5f4101ff",
			hex:     "5f4101ff",
			wantErr: (*IndefiniteLengthError)(nil),
		},
		{
			name:    "indefinite-length text string 7f6161ff",
			hex:     "7f6161ff",
			wantErr: (*IndefiniteLengthError)(nil),
		},
		{
			name:    "non-preferred int nested in array 811800",
			hex:     "811800",
			wantErr: (*DeterministicError)(nil),
		},
	}

	dm := coreDetDecMode(t)
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			data := mustHexDecode(tc.hex)

			// Unmarshal rejects.
			var v any
			err := dm.Unmarshal(data, &v)
			checkErrorType(t, "Unmarshal", err, tc.wantErr)

			// UnmarshalFirst rejects.
			var v2 any
			_, err = dm.UnmarshalFirst(data, &v2)
			checkErrorType(t, "UnmarshalFirst", err, tc.wantErr)

			// Wellformed (with deterministic checks) rejects.
			err = dm.Wellformed(data)
			checkErrorType(t, "Wellformed", err, tc.wantErr)

			// Decoder rejects.
			dec := dm.NewDecoder(bytes.NewReader(data))
			var v3 any
			err = dec.Decode(&v3)
			checkErrorType(t, "Decoder.Decode", err, tc.wantErr)
		})
	}
}

func TestCoreDeterministicAccept(t *testing.T) {
	testCases := []struct {
		name string
		hex  string
		want any
	}{
		// 00: integer 0 in preferred single-byte form.
		{name: "preferred integer 00", hex: "00", want: uint64(0)},
		{name: "preferred integer 17", hex: "17", want: uint64(23)},
		{name: "preferred integer 1818", hex: "1818", want: uint64(24)},
		{name: "preferred integer 190100", hex: "190100", want: uint64(256)},
		{name: "preferred negative integer 20", hex: "20", want: int64(-1)},
		{name: "preferred negative integer 37", hex: "37", want: int64(-24)},
		{name: "preferred negative integer 3818", hex: "3818", want: int64(-25)},
		{name: "empty array 80", hex: "80", want: []any{}},
		{name: "empty map a0", hex: "a0", want: map[any]any{}},
		{name: "sorted map a2616101616202", hex: "a2616101616202", want: map[any]any{"a": uint64(1), "b": uint64(2)}},
		{name: "preferred byte string 4141", hex: "4141", want: []byte{0x41}},
		{name: "preferred text string 6161", hex: "6161", want: "a"},
		{name: "preferred tag 256 d90100", hex: "d9010001", want: Tag{Number: 256, Content: uint64(1)}},
		{name: "self-describe tag d9d9f7 01 (55799 in preferred 3-byte form)", hex: "d9d9f701", want: uint64(1)},
		{name: "bool true f5", hex: "f5", want: true},
		{name: "null f6", hex: "f6", want: nil},
		{name: "undefined f7", hex: "f7", want: nil},
		{name: "simple value f820 (32)", hex: "f820", want: SimpleValue(32)},
		{name: "float16 zero f90000", hex: "f90000", want: float64(0)},
		{name: "preferred float16 NaN f97e00", hex: "f97e00", want: math.NaN()},
		{name: "float16 infinity f97c00", hex: "f97c00", want: math.Inf(1)},
		{name: "nested sorted map a16161a1616101", hex: "a16161a1616101", want: map[any]any{"a": map[any]any{"a": uint64(1)}}},
		{name: "array of mixed 8301f5f6", hex: "8301f5f6", want: []any{uint64(1), true, nil}},
	}

	dm := coreDetDecMode(t)
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			data := mustHexDecode(tc.hex)

			// Unmarshal accepts.
			var v any
			err := dm.Unmarshal(data, &v)
			checkNoError(t, "Unmarshal", err)
			if !deepEqualLoose(v, tc.want) {
				t.Errorf("Unmarshal(0x%s) = %#v, want %#v", tc.hex, v, tc.want)
			}

			// UnmarshalFirst accepts.
			var v2 any
			rest, err := dm.UnmarshalFirst(data, &v2)
			checkNoError(t, "UnmarshalFirst", err)
			if len(rest) != 0 {
				t.Errorf("UnmarshalFirst(0x%s) returned %d rest bytes, want 0", tc.hex, len(rest))
			}

			// Wellformed accepts.
			checkNoError(t, "Wellformed", dm.Wellformed(data))

			// Decoder accepts.
			dec := dm.NewDecoder(bytes.NewReader(data))
			var v3 any
			err = dec.Decode(&v3)
			checkNoError(t, "Decoder.Decode", err)
		})
	}
}

// deepEqualLoose compares decoded values, treating NaN as equal to NaN and
// normalizing empty containers.
func deepEqualLoose(got, want any) bool {
	switch g := got.(type) {
	case float64:
		if w, ok := want.(float64); ok {
			if math.IsNaN(g) && math.IsNaN(w) {
				return true
			}
			return g == w
		}
	case map[any]any:
		w, ok := want.(map[any]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for k, vv := range w {
			gv, ok := g[k]
			if !ok || !deepEqualLoose(gv, vv) {
				return false
			}
		}
		return true
	case []any:
		w, ok := want.([]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for i := range g {
			if !deepEqualLoose(g[i], w[i]) {
				return false
			}
		}
		return true
	case []byte:
		w, ok := want.([]byte)
		return ok && bytes.Equal(g, w)
	case Tag:
		w, ok := want.(Tag)
		return ok && g.Number == w.Number && deepEqualLoose(g.Content, w.Content)
	case nil:
		return want == nil
	}
	return got == want
}

// TestCoreDeterministicMapKeyOrdering covers bytewise lexicographic ordering
// across different key major types, nested validation, and tag content.
func TestCoreDeterministicMapKeyOrdering(t *testing.T) {
	dm := coreDetDecMode(t)
	cases := []struct {
		name    string
		hex     string
		wantErr error
	}{
		{"sorted int keys {1,2}", "a2016178026179", nil},
		{"unsorted int keys {2,1}", "a2026179016178", (*DeterministicError)(nil)},
		{"duplicate int keys {1,1}", "a2016178016179", (*DeterministicError)(nil)},
		// 0x41 < 0x61: byte-string key h'a' sorts before text-string key "a".
		{"byte key before text key (sorted)", "a2414101616102", nil},
		{"text key before byte key (unsorted)", "a2616102414101", (*DeterministicError)(nil)},
		{"non-preferred int nested in array", "8281180001", (*DeterministicError)(nil)},
		{"unsorted nested map value", "a1616ba2616201616102", (*DeterministicError)(nil)},
		{"tag wrapping non-preferred content", "c11800", (*DeterministicError)(nil)},
		{"empty indefinite text string 7fff", "7fff", (*IndefiniteLengthError)(nil)},
		{"chained preferred tags d9d9f7 01", "d9d9f701", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := mustHexDecode(tc.hex)
			var v any
			err := dm.Unmarshal(data, &v)
			if tc.wantErr == nil {
				checkNoError(t, "Unmarshal", err)
			} else {
				checkErrorType(t, "Unmarshal", err, tc.wantErr)
			}
		})
	}
}

// TestCoreDeterministicDefaultCompatible verifies that input rejected under
// CoreDeterministic is still accepted by the default decoding entry points,
// and that default modes don't run deterministic checks.
func TestCoreDeterministicDefaultCompatible(t *testing.T) {
	rejected := []string{
		"1800",           // non-preferred integer
		"9f01ff",         // indefinite-length array
		"a2616201616102", // unsorted map
		"a2616101616102", // duplicate keys
		"fa00000000",     // non-preferred float
	}

	for _, h := range rejected {
		data := mustHexDecode(h)

		// Package-level Unmarshal (default mode) accepts well-formed input.
		var v any
		if err := Unmarshal(data, &v); err != nil {
			t.Errorf("default Unmarshal(0x%s) returned unexpected error: %v", h, err)
		}

		// Default DecMode's Wellformed only checks well-formedness.
		defaultDM, err := DecOptions{}.DecMode()
		checkNoError(t, "DecOptions{}.DecMode()", err)
		if err := defaultDM.Wellformed(data); err != nil {
			t.Errorf("default Wellformed(0x%s) returned unexpected error: %v", h, err)
		}

		// Default Decoder accepts.
		dec := NewDecoder(bytes.NewReader(data))
		var v2 any
		if err := dec.Decode(&v2); err != nil {
			t.Errorf("default Decoder.Decode(0x%s) returned unexpected error: %v", h, err)
		}
	}
}

// TestCoreDeterministicRoundtrip verifies that samples produced by
// CoreDetEncOptions round-trip through the CoreDeterministic DecMode.
func TestCoreDeterministicRoundtrip(t *testing.T) {
	em := mustEncMode(t, CoreDetEncOptions())
	dm := coreDetDecMode(t)

	samples := []any{
		uint64(0),
		uint64(23),
		uint64(24),
		uint64(255),
		uint64(256),
		uint64(math.MaxUint32),
		int64(-1),
		int64(-24),
		int64(-25),
		int64(math.MinInt64),
		[]byte{1, 2, 3},
		"hello",
		"",
		[]any{uint64(1), "two", true, nil, float64(5.5)},
		map[any]any{"a": uint64(1), "b": uint64(2), "c": []any{uint64(3), uint64(4)}},
		map[string]any{"z": float64(1.5), "a": math.NaN(), "m": math.Inf(-1)},
		struct {
			X int    `cbor:"x"`
			Y string `cbor:"y"`
		}{X: 7, Y: "v"},
	}

	for i, sample := range samples {
		b, err := em.Marshal(sample)
		checkNoError(t, "em.Marshal", err)

		// Every encoded sample passes deterministic validation.
		if err := dm.Wellformed(b); err != nil {
			t.Fatalf("sample %d: encoded 0x%x failed deterministic Wellformed: %v", i, b, err)
		}

		// Round-trip via Unmarshal into a fresh any.
		var v any
		if err := dm.Unmarshal(b, &v); err != nil {
			t.Fatalf("sample %d: dm.Unmarshal(0x%x) returned error: %v", i, b, err)
		}

		// Round-trip via the streaming Decoder.
		dec := dm.NewDecoder(bytes.NewReader(b))
		var v2 any
		if err := dec.Decode(&v2); err != nil {
			t.Fatalf("sample %d: Decoder.Decode(0x%x) returned error: %v", i, b, err)
		}
	}
}

// TestCoreDeterministicFloats checks width-selection boundary behavior.
func TestCoreDeterministicFloats(t *testing.T) {
	dm := coreDetDecMode(t)

	accept := []string{
		"f90000",     // float16 0
		"f98000",     // float16 negative zero
		"f93c00",     // float16 1.0
		"f97e00",     // the single preferred NaN
		"f97c00",     // +Inf
		"f9fc00",     // -Inf
		"fa45ad9c00", // 5555.5, needs float32
	}

	for _, h := range accept {
		data := mustHexDecode(h)
		var v any
		if err := dm.Unmarshal(data, &v); err != nil {
			t.Errorf("Unmarshal(0x%s) returned unexpected error: %v", h, err)
		}
	}

	reject := []string{
		"fa00000000",         // 0.0 as float32 (fits float16)
		"fa3f800000",         // 1.0 as float32 (fits float16)
		"fb0000000000000000", // 0.0 as float64
		"fb3ff0000000000000", // 1.0 as float64 (fits float32 and float16)
		"f97e01",             // non-preferred float16 NaN
		"fa7fc00000",         // float32 NaN
		"fb7ff8000000000000", // float64 NaN
		"fb7ff0000000000001", // float64 NaN with payload
		"fa7f800000",         // float32 +Inf (fits float16)
	}
	for _, h := range reject {
		data := mustHexDecode(h)
		var v any
		err := dm.Unmarshal(data, &v)
		checkErrorType(t, "Unmarshal(0x"+h+")", err, (*DeterministicError)(nil))
	}
}

// TestCoreDeterministicDecoderAdvance verifies that Decoder.Decode, after
// rejecting a well-formed-but-non-deterministic data item, advances to the
// next data item.
func TestCoreDeterministicDecoderAdvance(t *testing.T) {
	dm := coreDetDecMode(t)

	// 1800 (rejected integer) followed by 6161 ("a").
	data := append(mustHexDecode("1800"), mustHexDecode("6161")...)
	dec := dm.NewDecoder(bytes.NewReader(data))

	var v1 any
	err := dec.Decode(&v1)
	checkErrorType(t, "first Decode", err, (*DeterministicError)(nil))
	if got := dec.NumBytesRead(); got != 2 {
		t.Errorf("NumBytesRead() after rejected item = %d, want 2", got)
	}

	var v2 any
	err = dec.Decode(&v2)
	checkUnmarshal(t, "second Decode", v2, err, "a")
	if got := dec.NumBytesRead(); got != len(data) {
		t.Errorf("NumBytesRead() = %d, want %d", got, len(data))
	}

	// Skip ignores serialization restrictions and still works.
	dec2 := dm.NewDecoder(bytes.NewReader(data))
	if err := dec2.Skip(); err != nil {
		t.Errorf("Skip() returned unexpected error: %v", err)
	}
	if got := dec2.NumBytesRead(); got != 2 {
		t.Errorf("NumBytesRead() after Skip = %d, want 2", got)
	}
}

// TestCoreDeterministicExtraneousData verifies extra-data handling parity
// between Unmarshal and UnmarshalFirst under deterministic mode.
func TestCoreDeterministicExtraneousData(t *testing.T) {
	dm := coreDetDecMode(t)
	data := mustHexDecode("0102") // 1 followed by 2

	var v any
	err := dm.Unmarshal(data, &v)
	checkErrorType(t, "Unmarshal", err, (*ExtraneousDataError)(nil))

	var v2 any
	rest, err := dm.UnmarshalFirst(data, &v2)
	checkNoError(t, "UnmarshalFirst", err)
	checkUnmarshal(t, "UnmarshalFirst value", v2, err, uint64(1))
	if !bytes.Equal(rest, mustHexDecode("02")) {
		t.Errorf("UnmarshalFirst rest = 0x%x, want 0x02", rest)
	}
}

// TestCoreDeterministicOptionRoundtrip verifies the option survives
// DecMode -> DecOptions round-trip and defaults to disabled.
func TestCoreDeterministicOptionRoundtrip(t *testing.T) {
	opts := DecOptions{CoreDeterministic: true}
	dm := mustDecMode(t, opts)
	if got := dm.DecOptions().CoreDeterministic; got != true {
		t.Errorf("DecOptions().CoreDeterministic = %v, want true", got)
	}

	defaultDM, err := DecOptions{}.DecMode()
	checkNoError(t, "default DecMode", err)
	if got := defaultDM.DecOptions().CoreDeterministic; got != false {
		t.Errorf("default DecOptions().CoreDeterministic = %v, want false", got)
	}
}

// TestCoreDeterministicUnspecifiedReaders exercises the Decoder path through
// the 1-byte and toggled readers used elsewhere in the test suite.
func TestCoreDeterministicUnspecifiedReaders(t *testing.T) {
	dm := coreDetDecMode(t)
	data := mustHexDecode("a2616201616102") // unsorted map

	for _, r := range streamTestReaders {
		t.Run(r.name, func(t *testing.T) {
			dec := dm.NewDecoder(r.newReader(data))
			var v any
			err := dec.Decode(&v)
			checkErrorType(t, "Decode", err, (*DeterministicError)(nil))
		})
	}
}

// TestCoreDeterministicMalformedStillSyntaxError verifies malformed input
// produces syntax/truncation errors, not deterministic errors.
func TestCoreDeterministicMalformedStillSyntaxError(t *testing.T) {
	dm := coreDetDecMode(t)
	malformed := [][]byte{
		{0x18},             // truncated one-byte argument
		{0x82, 0x01},       // truncated array
		{0x41},             // truncated byte string
		{0xbf, 0x61, 0x61}, // truncated indefinite map (no break)
	}
	for i, data := range malformed {
		var v any
		err := dm.Unmarshal(data, &v)
		if err == nil {
			t.Errorf("case %d: expected error for malformed input 0x%x, got nil", i, data)
			continue
		}
		var detErr *DeterministicError
		if errors.As(err, &detErr) {
			t.Errorf("case %d: got DeterministicError for malformed input, want syntax/EOF error: %v", i, err)
		}
	}
}
