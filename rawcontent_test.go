// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"bytes"
	"encoding/hex"
	"io"
	"testing"
)

// rawContentPoint is a struct with a reserved RawContent field that must
// receive the exact CBOR bytes decoded into the struct.
type rawContentPoint struct {
	X          int        `cbor:"x"`
	RawContent RawMessage `cbor:"-"`
}

// rawContentPointNoTag exercises RawContent without an explicit tag.
type rawContentPointNoTag struct {
	X          int
	RawContent RawMessage
}

type rawContentInner struct {
	Y          int        `cbor:"y"`
	RawContent RawMessage `cbor:"-"`
}

type rawContentOuter struct {
	Inner      rawContentInner `cbor:"inner"`
	RawContent RawMessage      `cbor:"-"`
}

type rawContentArrayStruct struct {
	_          struct{} `cbor:",toarray"`
	X          int
	RawContent RawMessage `cbor:"-"`
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("hex.DecodeString(%q): %v", s, err)
	}
	return b
}

// TestRawContentNonPreferredInteger verifies the fixed case from the issue:
// a1 61 78 18 01 is a map {"x": 1} using the non-preferred one-byte uint
// encoding for 1. X must decode to 1 while RawContent keeps the exact bytes,
// and re-encoding must use the preferred encoding a1 61 78 01.
func TestRawContentNonPreferredInteger(t *testing.T) {
	data := mustHex(t, "a161781801")

	var p rawContentPoint
	if err := Unmarshal(data, &p); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if p.X != 1 {
		t.Errorf("X = %d, want 1", p.X)
	}
	if !bytes.Equal(p.RawContent, data) {
		t.Errorf("RawContent = %x, want %x", p.RawContent, data)
	}

	// Re-encoding uses the decoded type fields, not the stored RawContent,
	// so the non-preferred integer encoding is canonicalized.
	b, err := Marshal(p)
	if err != nil {
		t.Fatalf("Marshal() error: %v", err)
	}
	wantEncoded := mustHex(t, "a1617801")
	if !bytes.Equal(b, wantEncoded) {
		t.Errorf("Marshal() = %x, want %x", b, wantEncoded)
	}
	// Encoding must not mutate RawContent.
	if !bytes.Equal(p.RawContent, data) {
		t.Errorf("RawContent changed after Marshal(): %x, want %x", p.RawContent, data)
	}
}

// TestRawContentUntaggedField checks that RawContent works without a cbor
// tag and is not matched as a regular map key.
func TestRawContentUntaggedField(t *testing.T) {
	data := mustHex(t, "a161581801") // {"X": 1} with non-preferred uint encoding

	var p rawContentPointNoTag
	if err := Unmarshal(data, &p); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if p.X != 1 {
		t.Errorf("X = %d, want 1", p.X)
	}
	if !bytes.Equal(p.RawContent, data) {
		t.Errorf("RawContent = %x, want %x", p.RawContent, data)
	}
}

// TestRawContentWithTag verifies that enclosing CBOR tags are part of the
// captured bytes and are not normalized away.
func TestRawContentWithTag(t *testing.T) {
	// 55799(a1 61 78 18 01): self-described CBOR tag wrapping the non-preferred map.
	data := mustHex(t, "d9d9f7a161781801")

	var p rawContentPoint
	if err := Unmarshal(data, &p); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if p.X != 1 {
		t.Errorf("X = %d, want 1", p.X)
	}
	if !bytes.Equal(p.RawContent, data) {
		t.Errorf("RawContent = %x, want %x (including tag)", p.RawContent, data)
	}
}

// TestRawContentNested verifies that nested structs each capture their own
// exact CBOR bytes independently.
func TestRawContentNested(t *testing.T) {
	// {"inner": {"y": 18 02}} with non-preferred uint encoding inside.
	innerHex := "a161791802"
	outerHex := "a165696e6e6572" + innerHex
	data := mustHex(t, outerHex)

	var o rawContentOuter
	if err := Unmarshal(data, &o); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if o.Inner.Y != 2 {
		t.Errorf("Inner.Y = %d, want 2", o.Inner.Y)
	}
	if !bytes.Equal(o.RawContent, data) {
		t.Errorf("outer RawContent = %x, want %x", o.RawContent, data)
	}
	if want := mustHex(t, innerHex); !bytes.Equal(o.Inner.RawContent, want) {
		t.Errorf("inner RawContent = %x, want %x", o.Inner.RawContent, want)
	}
}

// TestRawContentToArrayStruct verifies RawContent works for toarray structs,
// where the field is not counted as an array element.
func TestRawContentToArrayStruct(t *testing.T) {
	data := mustHex(t, "811801") // [1] with non-preferred uint encoding

	var a rawContentArrayStruct
	if err := Unmarshal(data, &a); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if a.X != 1 {
		t.Errorf("X = %d, want 1", a.X)
	}
	if !bytes.Equal(a.RawContent, data) {
		t.Errorf("RawContent = %x, want %x", a.RawContent, data)
	}
}

// TestRawContentStreaming verifies that consecutive Decoder.Decode calls fill
// independent, stable RawContent values even when the reader delivers one
// byte at a time (forcing buffer reuse and compaction).
func TestRawContentStreaming(t *testing.T) {
	item1 := mustHex(t, "a161781801") // {"x": 1} non-preferred
	item2 := mustHex(t, "a1617802")   // {"x": 2} preferred
	stream := append(append([]byte{}, item1...), item2...)

	dec := NewDecoder(newNBytesReader(stream, 1))

	var p1 rawContentPoint
	if err := dec.Decode(&p1); err != nil {
		t.Fatalf("first Decode() error: %v", err)
	}
	if p1.X != 1 || !bytes.Equal(p1.RawContent, item1) {
		t.Fatalf("first item: X=%d RawContent=%x, want X=1 RawContent=%x", p1.X, p1.RawContent, item1)
	}

	var p2 rawContentPoint
	if err := dec.Decode(&p2); err != nil {
		t.Fatalf("second Decode() error: %v", err)
	}
	if p2.X != 2 || !bytes.Equal(p2.RawContent, item2) {
		t.Fatalf("second item: X=%d RawContent=%x, want X=2 RawContent=%x", p2.X, p2.RawContent, item2)
	}

	// The first RawContent must remain stable after the second decode
	// (no aliasing onto the decoder's reused buffer).
	if !bytes.Equal(p1.RawContent, item1) {
		t.Errorf("first RawContent mutated after second decode: %x, want %x", p1.RawContent, item1)
	}

	if err := dec.Decode(&p2); err != io.EOF {
		t.Errorf("third Decode() error = %v, want io.EOF", err)
	}
}

// TestRawContentTruncated verifies that a truncated data item errors out and
// never delivers a fabricated partial RawContent.
func TestRawContentTruncated(t *testing.T) {
	// a1 61 78 18 declares a 1-pair map with text key "x" and a 1-byte
	// uint argument that is missing.
	truncated := mustHex(t, "a1617818")

	var p rawContentPoint
	p.X = 42
	if err := Unmarshal(truncated, &p); err == nil {
		t.Fatalf("Unmarshal(truncated) error = nil, want error")
	}
	if len(p.RawContent) != 0 {
		t.Errorf("RawContent = %x on truncated input, want empty", p.RawContent)
	}

	// Same via the streaming Decoder.
	dec := NewDecoder(bytes.NewReader(truncated))
	var q rawContentPoint
	if err := dec.Decode(&q); err != io.ErrUnexpectedEOF {
		t.Errorf("Decode(truncated) error = %v, want io.ErrUnexpectedEOF", err)
	}
	if len(q.RawContent) != 0 {
		t.Errorf("RawContent = %x on truncated stream, want empty", q.RawContent)
	}
}

// TestRawContentInnerBadData verifies that malformed content inside the map
// errors out and does not populate RawContent.
func TestRawContentInnerBadData(t *testing.T) {
	// a1 61 78 19 declares a 2-byte uint but provides only one trailing byte.
	bad := mustHex(t, "a161781901")

	var p rawContentPoint
	if err := Unmarshal(bad, &p); err == nil {
		t.Fatalf("Unmarshal(bad) error = nil, want error")
	}
	if len(p.RawContent) != 0 {
		t.Errorf("RawContent = %x on bad inner data, want empty", p.RawContent)
	}
}

// TestRawContentNotOverwrittenOnEncode verifies that encoding a struct never
// consumes or mutates a previously decoded RawContent.
func TestRawContentNotOverwrittenOnEncode(t *testing.T) {
	data := mustHex(t, "a161781801")

	var p rawContentPoint
	if err := Unmarshal(data, &p); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	p.X = 5

	b, err := Marshal(p)
	if err != nil {
		t.Fatalf("Marshal() error: %v", err)
	}
	wantEncoded := mustHex(t, "a1617805")
	if !bytes.Equal(b, wantEncoded) {
		t.Errorf("Marshal() = %x, want %x", b, wantEncoded)
	}
	if !bytes.Equal(p.RawContent, data) {
		t.Errorf("RawContent = %x after Marshal, want original %x", p.RawContent, data)
	}
}

// TestRawContentFreshValue verifies that reusing a struct overwrites a stale
// RawContent with the bytes of the new data item.
func TestRawContentReusedStruct(t *testing.T) {
	first := mustHex(t, "a161781801")
	second := mustHex(t, "a1617802")

	var p rawContentPoint
	if err := Unmarshal(first, &p); err != nil {
		t.Fatalf("first Unmarshal() error: %v", err)
	}
	if err := Unmarshal(second, &p); err != nil {
		t.Fatalf("second Unmarshal() error: %v", err)
	}
	if p.X != 2 {
		t.Errorf("X = %d, want 2", p.X)
	}
	if !bytes.Equal(p.RawContent, second) {
		t.Errorf("RawContent = %x, want %x", p.RawContent, second)
	}
}

// TestRawContentTypeMismatch verifies that a well-formed item of the wrong
// type leaves RawContent untouched.
func TestRawContentTypeMismatch(t *testing.T) {
	var p rawContentPoint
	p.RawContent = RawMessage{0xde, 0xad}
	if err := Unmarshal(mustHex(t, "01"), &p); err == nil {
		t.Fatalf("Unmarshal(int into struct) error = nil, want error")
	}
	if !bytes.Equal(p.RawContent, []byte{0xde, 0xad}) {
		t.Errorf("RawContent = %x after failed decode, want stale value preserved", p.RawContent)
	}
}

// TestRawContentPointerDestination verifies capture when decoding through a
// pointer to a struct, including nil pointers that must be allocated.
func TestRawContentPointerDestination(t *testing.T) {
	data := mustHex(t, "a161781801")

	var p *rawContentPoint
	if err := Unmarshal(data, &p); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if p == nil || p.X != 1 {
		t.Fatalf("decoded pointer = %+v, want allocated struct with X=1", p)
	}
	if !bytes.Equal(p.RawContent, data) {
		t.Errorf("RawContent = %x, want %x", p.RawContent, data)
	}
}

// TestRawContentIndefiniteLengthMap verifies exact-byte capture of an
// indefinite-length map (including the break code), which must not be
// converted to a definite-length encoding inside RawContent.
func TestRawContentIndefiniteLengthMap(t *testing.T) {
	// bf 61 78 18 01 ff: indefinite {"x": 1} with non-preferred uint.
	data := mustHex(t, "bf61781801ff")

	var p rawContentPoint
	if err := Unmarshal(data, &p); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if p.X != 1 {
		t.Errorf("X = %d, want 1", p.X)
	}
	if !bytes.Equal(p.RawContent, data) {
		t.Errorf("RawContent = %x, want exact indefinite bytes %x", p.RawContent, data)
	}
}

// TestRawContentNestedPointer verifies capture through a nested pointer
// struct field.
type rawContentInnerPtr struct {
	Y          int        `cbor:"y"`
	RawContent RawMessage `cbor:"-"`
}

type rawContentOuterPtr struct {
	Inner      *rawContentInnerPtr `cbor:"inner"`
	RawContent RawMessage          `cbor:"-"`
}

func TestRawContentNestedPointer(t *testing.T) {
	innerHex := "a161791802"
	outerHex := "a165696e6e6572" + innerHex
	data := mustHex(t, outerHex)

	var o rawContentOuterPtr
	if err := Unmarshal(data, &o); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if o.Inner == nil || o.Inner.Y != 2 {
		t.Fatalf("Inner = %+v, want allocated struct with Y=2", o.Inner)
	}
	if !bytes.Equal(o.RawContent, data) {
		t.Errorf("outer RawContent = %x, want %x", o.RawContent, data)
	}
	if want := mustHex(t, innerHex); !bytes.Equal(o.Inner.RawContent, want) {
		t.Errorf("inner RawContent = %x, want %x", o.Inner.RawContent, want)
	}
}

// TestRawContentMapKeyCollision verifies that a CBOR map key named
// "RawContent" is treated as an unknown key rather than filling the field.
func TestRawContentMapKeyCollision(t *testing.T) {
	// {"RawContent": 1, "x": 1}
	data := mustHex(t, "a26a526177436f6e74656e7401617801")

	var p rawContentPoint
	if err := Unmarshal(data, &p); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if p.X != 1 {
		t.Errorf("X = %d, want 1", p.X)
	}
	if !bytes.Equal(p.RawContent, data) {
		t.Errorf("RawContent = %x, want whole item %x", p.RawContent, data)
	}
}

// TestRawContentUnmarshalFirst verifies capture leaves the remaining bytes
// untouched after the first data item.
func TestRawContentUnmarshalFirst(t *testing.T) {
	first := mustHex(t, "a161781801")
	second := mustHex(t, "02")
	data := append(append([]byte{}, first...), second...)

	var p rawContentPoint
	rest, err := UnmarshalFirst(data, &p)
	if err != nil {
		t.Fatalf("UnmarshalFirst() error: %v", err)
	}
	if p.X != 1 || !bytes.Equal(p.RawContent, first) {
		t.Errorf("X=%d RawContent=%x, want X=1 RawContent=%x", p.X, p.RawContent, first)
	}
	if !bytes.Equal(rest, second) {
		t.Errorf("rest = %x, want %x", rest, second)
	}
}
