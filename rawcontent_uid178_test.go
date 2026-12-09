// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor_test

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

// This file verifies the optional cbor.RawContent struct-field marker feature
// requested for UID-178.  Names are prefixed to avoid colliding with other
// test files applied by the evaluation harness.

func uid178Hex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("invalid hex %q: %v", s, err)
	}
	return b
}

// uid178SlowReader returns exactly one byte per Read to exercise streaming
// reads that do not deliver a whole CBOR item at once.
type uid178SlowReader struct {
	data []byte
	off  int
}

func (r *uid178SlowReader) Read(p []byte) (int, error) {
	if r.off >= len(r.data) {
		return 0, io.EOF
	}
	p[0] = r.data[r.off]
	r.off++
	return 1, nil
}

// uid178VectorStruct mirrors the task's fixed vector:
// a1 61 78 18 01 = map{ "x": 1 } where 1 uses the non-preferred head 18 01.
type uid178VectorStruct struct {
	X   int `cbor:"x"`
	Raw cbor.RawContent
}

// TestUID178RawContentFixedVector checks the exact acceptance vector from the
// task: X decodes to 1 while RawContent keeps every original byte, and
// re-encoding the decoded struct produces canonical a1 61 78 01.
func TestUID178RawContentFixedVector(t *testing.T) {
	original := uid178Hex(t, "a161781801")

	var v uid178VectorStruct
	if err := cbor.Unmarshal(original, &v); err != nil {
		t.Fatalf("Unmarshal returned error: %v", err)
	}
	if v.X != 1 {
		t.Fatalf("X = %d, want 1", v.X)
	}
	if got := []byte(v.Raw); !bytes.Equal(got, original) {
		t.Fatalf("RawContent = %x, want exact original %x", got, original)
	}

	// The captured bytes must be an independent copy of the input.
	original[0] ^= 0xff
	if !bytes.Equal([]byte(v.Raw), uid178Hex(t, "a161781801")) {
		t.Fatalf("RawContent aliases the input slice: %x", v.Raw)
	}
	original[0] = 0xa1 // restore

	reencoded, err := cbor.Marshal(v)
	if err != nil {
		t.Fatalf("Marshal returned error: %v", err)
	}
	if want := uid178Hex(t, "a1617801"); !bytes.Equal(reencoded, want) {
		t.Fatalf("re-encoded = %x, want canonical %x", reencoded, want)
	}

	// Encoding is driven by typed fields and must not modify RawContent.
	if got := []byte(v.Raw); !bytes.Equal(got, uid178Hex(t, "a161781801")) {
		t.Fatalf("RawContent changed after Marshal: %x", got)
	}

	// A zero-value struct (RawContent nil/empty) still encodes from typed
	// fields; the marker contributes no map entry.
	var zero uid178VectorStruct
	zero.X = 1
	out, err := cbor.Marshal(zero)
	if err != nil {
		t.Fatalf("Marshal zero marker struct returned error: %v", err)
	}
	if want := uid178Hex(t, "a1617801"); !bytes.Equal(out, want) {
		t.Fatalf("zero-Raw re-encode = %x, want %x", out, want)
	}
}

// TestUID178RawContentModifyX verifies that changing decoded typed fields
// changes encoding while the old RawContent stays untouched.
func TestUID178RawContentModifyX(t *testing.T) {
	original := uid178Hex(t, "a161781801")

	var v uid178VectorStruct
	if err := cbor.Unmarshal(original, &v); err != nil {
		t.Fatal(err)
	}

	v.X = 2
	out, err := cbor.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if want := uid178Hex(t, "a1617802"); !bytes.Equal(out, want) {
		t.Fatalf("after X=2 encode = %x, want %x", out, want)
	}
	if got := []byte(v.Raw); !bytes.Equal(got, original) {
		t.Fatalf("old RawContent overwritten after modifying X: %x", got)
	}

	// 42 has a canonical 1-byte argument head (18 2a), unlike value 1/2.
	v.X = 42
	out, err = cbor.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if want := uid178Hex(t, "a16178182a"); !bytes.Equal(out, want) {
		t.Fatalf("after X=42 encode = %x, want %x", out, want)
	}
	if got := []byte(v.Raw); !bytes.Equal(got, original) {
		t.Fatalf("RawContent changed after second modification: %x", got)
	}
}

// UID178 nested fixtures.  The outer item contains a nested struct with its
// own RawContent, a tagged value, and several non-preferred integer heads.
type uid178AuthenticatedData struct {
	Raw cbor.RawContent
	Foo int    `cbor:"foo"`
	Bar string `cbor:"bar"`
}

type uid178ToBeSigned struct {
	Raw    cbor.RawContent         `cbor:"raw"`
	X      int                     `cbor:"x"`
	Inner  uid178AuthenticatedData `cbor:"inner"`
	Tagged cbor.Tag                `cbor:"tagged"`
}

func TestUID178RawContentNestedAndTags(t *testing.T) {
	innerWant := uid178Hex(t, "a263666f6f1802636261726362617a")
	outerWant := uid178Hex(t,
		"a3"+
			"61781801"+
			"65696e6e6572"+
			"a263666f6f1802636261726362617a"+
			"66746167676564"+
			"d82a1803")

	var v uid178ToBeSigned
	if err := cbor.Unmarshal(outerWant, &v); err != nil {
		t.Fatalf("nested Unmarshal error: %v", err)
	}

	if v.X != 1 {
		t.Errorf("outer X = %d, want 1", v.X)
	}
	if v.Inner.Foo != 2 {
		t.Errorf("inner Foo = %d, want 2", v.Inner.Foo)
	}
	if v.Inner.Bar != "baz" {
		t.Errorf("inner Bar = %q, want %q", v.Inner.Bar, "baz")
	}
	if v.Tagged.Number != 42 || fmt.Sprint(v.Tagged.Content) != "3" {
		t.Errorf("Tagged = {Num:%d Content:%v}, want {Number:42 3}", v.Tagged.Number, v.Tagged.Content)
	}

	// Each struct level captures exactly its own item's original bytes.
	if got := []byte(v.Raw); !bytes.Equal(got, outerWant) {
		t.Errorf("outer RawContent = %x\nwant %x", got, outerWant)
	}
	if got := []byte(v.Inner.Raw); !bytes.Equal(got, innerWant) {
		t.Errorf("inner RawContent = %x\nwant %x", got, innerWant)
	}

	// The raw spans must contain the verbatim tag and non-canonical heads.
	if !bytes.Contains([]byte(v.Raw), uid178Hex(t, "d82a1803")) {
		t.Error("outer RawContent missing verbatim tagged bytes d8 2a 18 03")
	}
	if !bytes.Contains([]byte(v.Raw), uid178Hex(t, "1801")) {
		t.Error("outer RawContent missing non-preferred head 18 01")
	}
	if !bytes.Contains([]byte(v.Inner.Raw), uid178Hex(t, "1802")) {
		t.Error("inner RawContent missing non-preferred head 18 02")
	}

	// Re-encoding from typed fields normalizes integer heads but keeps values
	// and the tag.  The marker fields are absent from the output.
	out, err := cbor.Marshal(v)
	if err != nil {
		t.Fatalf("nested Marshal error: %v", err)
	}
	wantCanonical := uid178Hex(t,
		"a3"+
			"617801"+ // x: 1 canonical
			"65696e6e6572"+
			"a263666f6f02636261726362617a"+ // foo: 2 canonical
			"66746167676564"+
			"d82a03") // tag 42 + canonical 3
	if !bytes.Equal(out, wantCanonical) {
		t.Errorf("canonical re-encode = %x\nwant %x", out, wantCanonical)
	}

	// Round-trip the canonical output and confirm typed values survive.
	var v2 uid178ToBeSigned
	if err := cbor.Unmarshal(out, &v2); err != nil {
		t.Fatalf("re-decode canonical output: %v", err)
	}
	if v2.X != 1 || v2.Inner.Foo != 2 || v2.Inner.Bar != "baz" || v2.Tagged.Number != 42 {
		t.Errorf("round-trip values wrong: %+v %+v %+v", v2.X, v2.Inner, v2.Tagged)
	}
}

// TestUID178RawContentDecoderStreamIndependent reads two concatenated items
// through a streaming Decoder, reusing the same destination struct, and
// verifies each RawContent is independent and stable.
func TestUID178RawContentDecoderStreamIndependent(t *testing.T) {
	item1 := uid178Hex(t, "a161781801")
	item2 := uid178Hex(t, "a161781802")
	stream := bytes.Join([][]byte{item1, item2}, nil)

	dec := cbor.NewDecoder(bytes.NewReader(stream))
	var v uid178VectorStruct

	if err := dec.Decode(&v); err != nil {
		t.Fatalf("first Decode error: %v", err)
	}
	if v.X != 1 || !bytes.Equal([]byte(v.Raw), item1) {
		t.Fatalf("first decode: X=%d Raw=%x", v.X, v.Raw)
	}
	// Retain the first capture's own slice (no clone) so the second Decode
	// can't mutate or reuse its backing array through the decoder buffer.
	firstRaw := []byte(v.Raw)

	if err := dec.Decode(&v); err != nil {
		t.Fatalf("second Decode error: %v", err)
	}
	if v.X != 2 || !bytes.Equal([]byte(v.Raw), item2) {
		t.Fatalf("second decode: X=%d Raw=%x want item2 %x", v.X, v.Raw, item2)
	}
	if !bytes.Equal(firstRaw, item1) {
		t.Fatalf("first RawContent was mutated/reused by second Decode: %x", firstRaw)
	}
	// Each capture is a fresh allocation; the second decode must not reuse
	// the first capture's backing array.
	if &v.Raw[0] == &firstRaw[0] {
		t.Fatal("second RawContent shares backing storage with the first capture")
	}

	// A byte-at-a-time reader must deliver the same exact bytes.
	slow := cbor.NewDecoder(&uid178SlowReader{data: stream})
	var v2 uid178VectorStruct
	if err := slow.Decode(&v2); err != nil {
		t.Fatalf("slow first Decode error: %v", err)
	}
	if !bytes.Equal([]byte(v2.Raw), item1) || v2.X != 1 {
		t.Fatalf("slow first decode wrong: X=%d Raw=%x", v2.X, v2.Raw)
	}
	if err := slow.Decode(&v2); err != nil {
		t.Fatalf("slow second Decode error: %v", err)
	}
	if !bytes.Equal([]byte(v2.Raw), item2) || v2.X != 2 {
		t.Fatalf("slow second decode wrong: X=%d Raw=%x", v2.X, v2.Raw)
	}
}

// TestUID178RawContentShortReadAndBadData ensures truncation and inner decode
// errors are reported and no complete RawContent is delivered.
func TestUID178RawContentShortReadAndBadData(t *testing.T) {
	cases := []struct {
		name string
		hex  string
	}{
		{"missing integer argument byte", "a1617818"},
		{"missing map value", "a16178"},
		{"truncated nested array element", "a1616e8161"},
		{"type mismatch inner value", "a161786131"}, // {"x": "1"} into int X
	}

	for _, tc := range cases {
		t.Run("Unmarshal/"+tc.name, func(t *testing.T) {
			data := uid178Hex(t, tc.hex)
			var v uid178VectorStruct
			err := cbor.Unmarshal(data, &v)
			if err == nil {
				t.Fatalf("expected error for %s, got nil (X=%d Raw=%x)", tc.name, v.X, v.Raw)
			}
			if len(v.Raw) != 0 {
				t.Fatalf("RawContent delivered despite error %v: %x", err, v.Raw)
			}
		})

		t.Run("Decoder/"+tc.name, func(t *testing.T) {
			data := uid178Hex(t, tc.hex)
			dec := cbor.NewDecoder(bytes.NewReader(data))
			var v uid178VectorStruct
			err := dec.Decode(&v)
			if err == nil {
				t.Fatalf("expected error for %s, got nil (X=%d Raw=%x)", tc.name, v.X, v.Raw)
			}
			if len(v.Raw) != 0 {
				t.Fatalf("RawContent delivered despite Decode error %v: %x", err, v.Raw)
			}
		})
	}

	// A genuinely truncated stream through the streaming Decoder reports
	// io.ErrUnexpectedEOF (or io.EOF) rather than a forged item.
	truncated := uid178Hex(t, "a1617818") // ends after head 18, argument missing
	dec := cbor.NewDecoder(strings.NewReader(string(truncated)))
	var v uid178VectorStruct
	err := dec.Decode(&v)
	if err == nil {
		t.Fatal("expected truncation error, got nil")
	}
	if !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		t.Fatalf("truncation error = %v, want io.ErrUnexpectedEOF or io.EOF", err)
	}
	if len(v.Raw) != 0 {
		t.Fatalf("RawContent must be empty on truncation, got %x", v.Raw)
	}
}

// TestUID178RawContentForms covers pointer marker fields, arbitrary field
// names, the "rawcontent" tag option on []byte, and multiple markers.
func TestUID178RawContentForms(t *testing.T) {
	original := uid178Hex(t, "a161781801")

	t.Run("pointer marker", func(t *testing.T) {
		type T struct {
			X   int              `cbor:"x"`
			Raw *cbor.RawContent `cbor:"raw"`
		}
		var v T
		if err := cbor.Unmarshal(original, &v); err != nil {
			t.Fatal(err)
		}
		if v.Raw == nil || !bytes.Equal([]byte(*v.Raw), original) {
			t.Fatalf("pointer Raw = %v", v.Raw)
		}
		out, err := cbor.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if want := uid178Hex(t, "a1617801"); !bytes.Equal(out, want) {
			t.Fatalf("encode = %x want %x", out, want)
		}
	})

	t.Run("arbitrary field name", func(t *testing.T) {
		type T struct {
			Count int `cbor:"count"`
			Bytes cbor.RawContent
		}
		data := uid178Hex(t, "a165636f756e741801") // {"count": 1 via 18 01}
		var v T
		if err := cbor.Unmarshal(data, &v); err != nil {
			t.Fatal(err)
		}
		if v.Count != 1 || !bytes.Equal([]byte(v.Bytes), data) {
			t.Fatalf("Count=%d Bytes=%x", v.Count, v.Bytes)
		}
		out, err := cbor.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if want := uid178Hex(t, "a165636f756e7401"); !bytes.Equal(out, want) {
			t.Fatalf("encode = %x want %x", out, want)
		}
	})

	t.Run("rawcontent tag option on []byte", func(t *testing.T) {
		type T struct {
			X   int    `cbor:"x"`
			Raw []byte `cbor:",rawcontent"`
		}
		var v T
		if err := cbor.Unmarshal(original, &v); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(v.Raw, original) {
			t.Fatalf("tag-option Raw = %x want %x", v.Raw, original)
		}
		out, err := cbor.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if want := uid178Hex(t, "a1617801"); !bytes.Equal(out, want) {
			t.Fatalf("encode = %x want %x", out, want)
		}
	})

	t.Run("multiple markers", func(t *testing.T) {
		type T struct {
			X  int `cbor:"x"`
			R1 cbor.RawContent
			R2 cbor.RawContent
		}
		var v T
		if err := cbor.Unmarshal(original, &v); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal([]byte(v.R1), original) || !bytes.Equal([]byte(v.R2), original) {
			t.Fatalf("markers = %x / %x", v.R1, v.R2)
		}
		out, err := cbor.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if want := uid178Hex(t, "a1617801"); !bytes.Equal(out, want) {
			t.Fatalf("encode = %x want %x", out, want)
		}
	})
}

// TestUID178RawContentUnmarshalFirst checks capture with UnmarshalFirst when
// extra bytes follow the item.
func TestUID178RawContentUnmarshalFirst(t *testing.T) {
	item := uid178Hex(t, "a161781801")
	extra := uid178Hex(t, "02") // trailing CBOR integer
	data := append(bytes.Clone(item), extra...)

	var v uid178VectorStruct
	rest, err := cbor.UnmarshalFirst(data, &v)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rest, extra) {
		t.Fatalf("rest = %x want %x", rest, extra)
	}
	if v.X != 1 || !bytes.Equal([]byte(v.Raw), item) {
		t.Fatalf("X=%d Raw=%x want item %x", v.X, v.Raw, item)
	}
}

// TestUID178RawContentStructShapes checks pointer-to-struct destinations,
// RawContent promoted from an embedded struct, and the toarray option.
func TestUID178RawContentStructShapes(t *testing.T) {
	vector := uid178Hex(t, "a161781801")

	t.Run("pointer to struct destination", func(t *testing.T) {
		var p *uid178VectorStruct
		if err := cbor.Unmarshal(vector, &p); err != nil {
			t.Fatal(err)
		}
		if p == nil || p.X != 1 || !bytes.Equal([]byte(p.Raw), vector) {
			t.Fatalf("p=%+v", p)
		}
	})

	t.Run("embedded promoted marker", func(t *testing.T) {
		type EmbInner struct {
			Raw cbor.RawContent
			Val int `cbor:"val"`
		}
		type EmbOuter struct {
			EmbInner
			Other string `cbor:"other"`
		}
		// a2 {"val": 5 via 18 05, "other": "ok"}
		data := uid178Hex(t, "a26376616c1805656f74686572626f6b")
		var v EmbOuter
		if err := cbor.Unmarshal(data, &v); err != nil {
			t.Fatal(err)
		}
		if v.Val != 5 || v.Other != "ok" {
			t.Fatalf("Val=%d Other=%q", v.Val, v.Other)
		}
		if !bytes.Equal([]byte(v.Raw), data) {
			t.Fatalf("promoted Raw=%x want outer item %x", v.Raw, data)
		}
	})

	t.Run("toarray marker", func(t *testing.T) {
		type ArrayStruct struct {
			_   struct{} `cbor:",toarray"`
			X   int
			Raw cbor.RawContent
		}
		// 81 18 01 = [1] with non-preferred integer head.
		data := uid178Hex(t, "811801")
		var v ArrayStruct
		if err := cbor.Unmarshal(data, &v); err != nil {
			t.Fatal(err)
		}
		if v.X != 1 || !bytes.Equal([]byte(v.Raw), data) {
			t.Fatalf("X=%d Raw=%x want %x", v.X, v.Raw, data)
		}
		out, err := cbor.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if want := uid178Hex(t, "8101"); !bytes.Equal(out, want) {
			t.Fatalf("toarray re-encode=%x want %x", out, want)
		}
	})
}
