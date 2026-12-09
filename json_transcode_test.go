// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

func mustDecodeHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("decode hex %q: %v", s, err)
	}
	return b
}

// transcodeRecord is the fixed {id,name,ok} record used by the size and
// allocation fixtures.
type transcodeRecord struct {
	ID   int64  `cbor:"id" json:"id"`
	Name string `cbor:"name" json:"name"`
	Ok   bool   `cbor:"ok" json:"ok"`
}

// transcodeFixture mirrors the fixed benchmark fixture: 10000 records plus
// the precision-sensitive integer 9007199254740993 (2^53+1). The chosen
// field names and fixed-width record names reproduce the spec's byte counts
// exactly: CBOR 229743 bytes and compact JSON 378924 bytes.
type transcodeFixture struct {
	Items []transcodeRecord `cbor:"items" json:"items"`
	Big   int64             `cbor:"big" json:"big"`
}

const (
	transcodeRecordCount       = 10000
	transcodeCBORSize          = 229743
	transcodeJSONSize          = 378924
	transcodeBigInt      int64 = 9007199254740993
)

func buildTranscodeCBORFixture(tb testing.TB) []byte {
	tb.Helper()
	records := make([]transcodeRecord, transcodeRecordCount)
	for i := range transcodeRecordCount {
		records[i] = transcodeRecord{
			ID:   int64(i),
			Name: fmt.Sprintf("n-%04d", i),
			Ok:   true,
		}
	}
	data, err := cbor.Marshal(transcodeFixture{Items: records, Big: transcodeBigInt})
	if err != nil {
		tb.Fatalf("marshal fixture: %v", err)
	}
	return data
}

func TestJSONToCBORLeafValues(t *testing.T) {
	testCases := []struct {
		name     string
		json     string
		wantCBOR string // hex
		wantJSON string // compact JSON after CBOR->JSON
	}{
		{name: "null", json: `null`, wantCBOR: "f6", wantJSON: "null"},
		{name: "true", json: `true`, wantCBOR: "f5", wantJSON: "true"},
		{name: "false", json: `false`, wantCBOR: "f4", wantJSON: "false"},
		{name: "empty string", json: `""`, wantCBOR: "60", wantJSON: `""`},
		{name: "ascii string", json: `"hello"`, wantCBOR: "6568656c6c6f", wantJSON: `"hello"`},
		{name: "escaped string", json: `"a\nb\t\"\\\r\f"`, wantJSON: `"a\nb\t\"\\\r\f"`},
		{name: "unicode string", json: `"é中😀"`, wantJSON: `"é中😀"`},
		{name: "zero", json: `0`, wantCBOR: "00", wantJSON: "0"},
		{name: "small int", json: `23`, wantCBOR: "17", wantJSON: "23"},
		{name: "uint8 boundary", json: `24`, wantCBOR: "1818", wantJSON: "24"},
		{name: "uint16 boundary", json: `256`, wantCBOR: "190100", wantJSON: "256"},
		{name: "uint32 boundary", json: `65536`, wantCBOR: "1a00010000", wantJSON: "65536"},
		{name: "big safe-ish int", json: `9007199254740993`, wantCBOR: "1b0020000000000001", wantJSON: "9007199254740993"},
		{name: "negative big int", json: `-9007199254740993`, wantCBOR: "3b0020000000000000", wantJSON: "-9007199254740993"},
		{name: "min cbor negative", json: `-18446744073709551616`, wantCBOR: "3bffffffffffffffff", wantJSON: "-18446744073709551616"},
		{name: "max cbor positive", json: `18446744073709551615`, wantCBOR: "1bffffffffffffffff", wantJSON: "18446744073709551615"},
		{name: "negative zero", json: `-0`, wantCBOR: "00", wantJSON: "0"},
		{name: "float", json: `3.14`, wantJSON: "3.14"},
		{name: "exponent integer-like", json: `1e3`, wantJSON: "1000"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cb, err := cbor.JSONToCBOR([]byte(tc.json))
			if err != nil {
				t.Fatalf("JSONToCBOR: %v", err)
			}
			if tc.wantCBOR != "" {
				if got := hex.EncodeToString(cb); got != tc.wantCBOR {
					t.Errorf("CBOR hex = %s, want %s", got, tc.wantCBOR)
				}
			}
			gotJSON, err := cbor.CBORToJSON(cb)
			if err != nil {
				t.Fatalf("CBORToJSON: %v", err)
			}
			if string(gotJSON) != tc.wantJSON {
				t.Errorf("CBORToJSON = %q, want %q (CBOR hex %s)", gotJSON, tc.wantJSON, hex.EncodeToString(cb))
			}
		})
	}
}

func TestJSONToCBORContainers(t *testing.T) {
	jsonInputs := []string{
		`[]`,
		`[1,2,3]`,
		`{}`,
		`{"a":1,"b":"two","c":true,"d":null,"e":[1,2,{"f":3}]}`,
		`{"items":[{"id":0,"name":"n-0000","ok":true},{"id":1,"name":"n-0001","ok":false}],"big":9007199254740993}`,
	}
	for i, in := range jsonInputs {
		cb, err := cbor.JSONToCBOR([]byte(in))
		if err != nil {
			t.Fatalf("case %d JSONToCBOR: %v", i, err)
		}

		// The produced CBOR must decode with the stock decoder and preserve
		// the value (using json.Number-equivalent exact integer handling on
		// the JSON side).
		var viaCBOR any
		if unmarshalErr := cbor.Unmarshal(cb, &viaCBOR); unmarshalErr != nil {
			t.Fatalf("case %d cbor.Unmarshal: %v (hex %s)", i, unmarshalErr, hex.EncodeToString(cb))
		}

		out, err := cbor.CBORToJSON(cb)
		if err != nil {
			t.Fatalf("case %d CBORToJSON: %v", i, err)
		}

		// Compare JSON semantics with UseNumber so 9007199254740993 stays exact.
		want := decodeJSONUseNumber(t, in)
		got := decodeJSONUseNumber(t, string(out))
		if !reflect.DeepEqual(want, got) {
			t.Errorf("case %d JSON value mismatch\ninput:  %s\noutput: %s", i, in, out)
		}

		// And a second JSON->CBOR->JSON cycle is stable at the JSON level.
		cb2, err := cbor.JSONToCBOR(out)
		if err != nil {
			t.Fatalf("case %d second JSONToCBOR: %v", i, err)
		}
		out2, err := cbor.CBORToJSON(cb2)
		if err != nil {
			t.Fatalf("case %d second CBORToJSON: %v", i, err)
		}
		if !bytes.Equal(out2, out) {
			t.Errorf("case %d JSON not stable across cycles:\nfirst:  %s\nsecond: %s", i, out, out2)
		}
	}
}

func decodeJSONUseNumber(t *testing.T, s string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode JSON %q: %v", s, err)
	}
	return v
}

func TestTranscodeFixtureSizesAndBigInt(t *testing.T) {
	cb := buildTranscodeCBORFixture(t)
	if len(cb) != transcodeCBORSize {
		t.Fatalf("fixture CBOR size = %d, want %d", len(cb), transcodeCBORSize)
	}

	jb, err := cbor.CBORToJSON(cb)
	if err != nil {
		t.Fatalf("CBORToJSON fixture: %v", err)
	}
	if len(jb) != transcodeJSONSize {
		t.Fatalf("fixture JSON size = %d, want %d", len(jb), transcodeJSONSize)
	}

	// The big integer must appear as an exact decimal integer, not a string
	// and not a rounded float.
	if !bytes.Contains(jb, []byte(`"big":9007199254740993`)) {
		t.Errorf("JSON does not contain exact big integer field: ...%s...", tailAround(jb, `"big"`))
	}
	if bytes.Contains(jb, []byte(`"9007199254740993"`)) {
		t.Errorf("big integer was encoded as a JSON string")
	}
	if bytes.Contains(jb, []byte("9007199254740992")) {
		t.Errorf("big integer appears rounded to 9007199254740992")
	}

	// Every record has the three required keys and the fixed name shape.
	for i := range transcodeRecordCount {
		wantName := fmt.Sprintf(`"name":"n-%04d"`, i)
		if !bytes.Contains(jb, []byte(wantName)) {
			t.Fatalf("missing record name %s", wantName)
		}
	}
	if bytes.Count(jb, []byte(`"ok":true`)) != transcodeRecordCount {
		t.Errorf("expected %d \"ok\":true fields", transcodeRecordCount)
	}

	// JSON -> CBOR -> JSON preserves the exact JSON document.
	cb2, err := cbor.JSONToCBOR(jb)
	if err != nil {
		t.Fatalf("JSONToCBOR fixture: %v", err)
	}
	jb2, err := cbor.CBORToJSON(cb2)
	if err != nil {
		t.Fatalf("second CBORToJSON: %v", err)
	}
	if !bytes.Equal(jb2, jb) {
		t.Fatalf("JSON document changed after a round trip")
	}
}

func tailAround(b []byte, needle string) string {
	idx := bytes.Index(b, []byte(needle))
	if idx < 0 {
		return string(b)
	}
	start := idx
	if start > 40 {
		start -= 40
	}
	end := idx + len(needle) + 40
	if end > len(b) {
		end = len(b)
	}
	return string(b[start:end])
}

func TestCBORToJSONErrors(t *testing.T) {
	testCases := []struct {
		name    string
		cborHex string
		want    string // substring expected in error
	}{
		{name: "empty", cborHex: "", want: "empty"},
		{name: "truncated uint argument", cborHex: "18", want: "truncated"},
		{name: "truncated string", cborHex: "6361", want: "truncated"},
		{name: "truncated array", cborHex: "8201", want: "truncated"},
		{name: "trailing bytes", cborHex: "0102", want: "trailing"},
		{name: "integer map key", cborHex: "a10102", want: "non-string map key"},
		{name: "array map key", cborHex: "a18001", want: "non-string map key"},
		{name: "byte string", cborHex: "4101", want: "byte string"},
		{name: "tag 1", cborHex: "c101", want: "tag number 1"},
		{name: "tag 2 bignum", cborHex: "c249010000000000000000", want: "tag number 2"},
		{name: "undefined", cborHex: "f7", want: "undefined"},
		{name: "simple value 42", cborHex: "f82a", want: "simple value 42"},
		{name: "break at top level", cborHex: "ff", want: "break"},
		{name: "invalid utf8 string", cborHex: "62fffe", want: "invalid UTF-8"},
		{name: "float16 nan", cborHex: "f97e00", want: "NaN"},
		{name: "float64 infinity", cborHex: "fb7ff0000000000000", want: "infinity"},
		{name: "reserved ai 28", cborHex: "fc", want: "invalid"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			data, err := hex.DecodeString(tc.cborHex)
			if err != nil {
				t.Fatal(err)
			}
			_, err = cbor.CBORToJSON(data)
			if err == nil {
				t.Fatalf("CBORToJSON(%s) expected error containing %q, got nil", tc.cborHex, tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.want)
			}
		})
	}
}

func TestJSONToCBORErrors(t *testing.T) {
	testCases := []struct {
		name    string
		json    string
		want    string   // substring expected in error
		wantAny []string // any substring expected (stdlib wording varies by Go version)
	}{
		{name: "empty", json: "", want: "empty"},
		{name: "malformed object", json: `{"a":}`, wantAny: []string{"invalid", "missing value after object key"}},
		{name: "malformed array", json: `[1,`, want: "unexpected"},
		{name: "trailing value", json: `1 2`, want: "trailing"},
		{name: "trailing garbage", json: `{}x`, want: "invalid"},
		{name: "integer above cbor range", json: `18446744073709551616`, want: "outside the CBOR integer range"},
		{name: "negative integer below cbor range", json: `-18446744073709551617`, want: "outside the CBOR integer range"},
		{name: "whitespace only", json: "   \n\t", want: "unexpected end of JSON"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := cbor.JSONToCBOR([]byte(tc.json))
			if err == nil {
				t.Fatalf("JSONToCBOR(%q) expected error", tc.json)
			}
			msg := err.Error()
			if tc.want != "" && !strings.Contains(msg, tc.want) {
				t.Fatalf("error = %q, want substring %q", msg, tc.want)
			}
			if len(tc.wantAny) > 0 {
				matched := false
				for _, w := range tc.wantAny {
					if strings.Contains(msg, w) {
						matched = true
						break
					}
				}
				if !matched {
					t.Fatalf("error = %q, want one of substrings %v", msg, tc.wantAny)
				}
			}
		})
	}
}

// oneByteReader delivers at most one byte per Read to exercise the streaming
// refill logic.
type oneByteReader struct {
	data []byte
	pos  int
}

func (r *oneByteReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	p[0] = r.data[r.pos]
	r.pos++
	return 1, nil
}

func TestTranscodeStreamBoundariesJSONToCBOR(t *testing.T) {
	messages := []string{
		`{"id":1,"name":"a","ok":true}`,
		`[1,2,3]`,
		`9007199254740993`,
		`"hello"`,
		`null`,
		`{"nested":{"x":[true,false,null]}}`,
	}
	// Whitespace (including newlines) between messages must be ignored and
	// each JSON value must become exactly one CBOR item.
	stream := strings.Join(messages, "\n")

	var cborBuf bytes.Buffer
	if err := cbor.TranscodeJSONToCBOR(&cborBuf, strings.NewReader(stream)); err != nil {
		t.Fatalf("TranscodeJSONToCBOR: %v", err)
	}

	dec := cbor.NewDecoder(&cborBuf)
	var raw cbor.RawMessage
	var gotJSON []string
	for {
		err := dec.Decode(&raw)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("decode CBOR stream: %v", err)
		}
		j, err := cbor.CBORToJSON(raw)
		if err != nil {
			t.Fatalf("CBORToJSON message %d: %v", len(gotJSON), err)
		}
		gotJSON = append(gotJSON, string(j))
	}
	if len(gotJSON) != len(messages) {
		t.Fatalf("got %d CBOR messages, want %d: %v", len(gotJSON), len(messages), gotJSON)
	}
	for i, want := range messages {
		// Messages are re-serialized compactly; compare JSON semantics with
		// UseNumber.
		if !reflect.DeepEqual(decodeJSONUseNumber(t, want), decodeJSONUseNumber(t, gotJSON[i])) {
			t.Errorf("message %d mismatch\nwant %s\n got %s", i, want, gotJSON[i])
		}
	}
}

func TestTranscodeStreamBoundariesCBORToJSON(t *testing.T) {
	// Build a CBOR stream from independently marshaled messages, including
	// the big integer and nested containers.
	values := []any{
		map[string]any{"id": int64(1), "name": "a", "ok": true},
		[]any{uint64(1), uint64(2), uint64(3)},
		uint64(9007199254740993),
		"hello",
		nil,
		map[string]any{"nested": map[string]any{"x": []any{true, false, nil}}},
	}
	var cborStream bytes.Buffer
	for _, v := range values {
		b, err := cbor.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		cborStream.Write(b)
	}
	wantJSON := []string{
		`{"id":1,"name":"a","ok":true}`,
		`[1,2,3]`,
		`9007199254740993`,
		`"hello"`,
		`null`,
		`{"nested":{"x":[true,false,null]}}`,
	}

	// Use a chunked reader to exercise incremental refill.
	var jsonBuf bytes.Buffer
	chunked := &chunkReader{data: cborStream.Bytes(), chunk: 4096}
	if err := cbor.TranscodeCBORToJSON(&jsonBuf, chunked); err != nil {
		t.Fatalf("TranscodeCBORToJSON chunked: %v", err)
	}

	dec := json.NewDecoder(&jsonBuf)
	dec.UseNumber()
	var got []any
	for {
		var v any
		if err := dec.Decode(&v); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("decode JSON stream: %v (output: %s)", err, jsonBuf.String())
		}
		got = append(got, v)
	}
	if len(got) != len(wantJSON) {
		t.Fatalf("got %d JSON messages, want %d", len(got), len(wantJSON))
	}
	for i, want := range wantJSON {
		if !reflect.DeepEqual(decodeJSONUseNumber(t, want), got[i]) {
			t.Errorf("message %d mismatch\nwant %s\n got %#v", i, want, got[i])
		}
	}

	// One-byte reads on a small stream must also preserve boundaries.
	var oneByteJSON bytes.Buffer
	smallCBOR := mustMarshal(t, map[string]any{"a": 1})
	smallCBOR = append(smallCBOR, mustMarshal(t, []any{true, "x"})...)
	if err := cbor.TranscodeCBORToJSON(&oneByteJSON, &oneByteReader{data: smallCBOR}); err != nil {
		t.Fatalf("one-byte reader transcode: %v", err)
	}
	if want := `{"a":1}[true,"x"]`; oneByteJSON.String() != want {
		t.Fatalf("one-byte stream output = %q, want %q", oneByteJSON.String(), want)
	}
}

type chunkReader struct {
	data  []byte
	pos   int
	chunk int
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := len(p)
	if r.chunk > 0 && n > r.chunk {
		n = r.chunk
	}
	if remaining := len(r.data) - r.pos; n > remaining {
		n = remaining
	}
	copy(p, r.data[r.pos:r.pos+n])
	r.pos += n
	return n, nil
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := cbor.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTranscodeStreamEmpty(t *testing.T) {
	var out bytes.Buffer
	if err := cbor.TranscodeJSONToCBOR(&out, strings.NewReader("")); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Errorf("JSON->CBOR empty stream wrote %d bytes", out.Len())
	}
	if err := cbor.TranscodeCBORToJSON(&out, strings.NewReader("")); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Errorf("CBOR->JSON empty stream wrote %d bytes", out.Len())
	}
}

func TestTranscodeStreamErrorStops(t *testing.T) {
	// A valid message followed by a CBOR byte string (unsupported) must error.
	stream := append(mustMarshal(t, 1), 0x41, 0x01)
	var out bytes.Buffer
	err := cbor.TranscodeCBORToJSON(&out, bytes.NewReader(stream))
	if err == nil || !strings.Contains(err.Error(), "byte string") {
		t.Fatalf("expected byte-string error, got %v", err)
	}

	// Invalid JSON mid-stream must error.
	err = cbor.TranscodeJSONToCBOR(&out, strings.NewReader(`1 {"ok":`))
	if err == nil {
		t.Fatal("expected invalid JSON error")
	}
}

func TestTranscoderAdaptersWithOptions(t *testing.T) {
	// JSONMarshalerTranscoder hook: encode json.RawMessage through the
	// public adapter.
	enc, err := cbor.EncOptions{
		JSONMarshalerTranscoder: cbor.JSONToCBORTranscoder,
	}.EncMode()
	if err != nil {
		t.Fatal(err)
	}
	rawJSON := json.RawMessage(`{"a":1,"b":[false,true,null]}`)
	cb, err := enc.Marshal(rawJSON)
	if err != nil {
		t.Fatalf("EncMode.Marshal json.RawMessage: %v", err)
	}
	gotJSON, err := cbor.CBORToJSON(cb)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"a":1,"b":[false,true,null]}`; string(gotJSON) != want {
		t.Fatalf("hook JSON->CBOR->JSON = %s, want %s (CBOR %s)", gotJSON, want, hex.EncodeToString(cb))
	}

	// JSONUnmarshalerTranscoder hook: decode CBOR into json.RawMessage via
	// the public adapter.
	dec, err := cbor.DecOptions{
		DefaultMapType:            reflect.TypeFor[map[string]any](),
		JSONUnmarshalerTranscoder: cbor.CBORToJSONTranscoder,
	}.DecMode()
	if err != nil {
		t.Fatal(err)
	}
	cborData := mustDecodeHex(t, "a2616101616283f4f5f6")
	var gotRaw json.RawMessage
	if err := dec.Unmarshal(cborData, &gotRaw); err != nil {
		t.Fatalf("DecMode.Unmarshal json.RawMessage: %v", err)
	}
	if want := `{"a":1,"b":[false,true,null]}`; string(gotRaw) != want {
		t.Fatalf("hook CBOR->JSON = %s, want %s", gotRaw, want)
	}
}

func TestCBORToJSONAllocationBudget(t *testing.T) {
	data := buildTranscodeCBORFixture(t)

	// Warm up and validate.
	for range 10 {
		out, err := cbor.CBORToJSON(data)
		if err != nil || len(out) != transcodeJSONSize {
			t.Fatalf("warmup failed: err=%v len=%d", err, len(out))
		}
	}

	const rounds = 3
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for range rounds {
		out, err := cbor.CBORToJSON(data)
		if err != nil {
			t.Fatal(err)
		}
		if len(out) != transcodeJSONSize {
			t.Fatalf("output size = %d", len(out))
		}
		_ = out
	}
	runtime.ReadMemStats(&after)

	bytesPerOp := float64(after.TotalAlloc-before.TotalAlloc) / rounds
	t.Logf("CBORToJSON average allocation: %.0f bytes/op (budget 4 MiB)", bytesPerOp)
	if bytesPerOp > 4<<20 {
		t.Fatalf("CBORToJSON allocations %.0f B/op exceed 4 MiB budget", bytesPerOp)
	}
}

func ExampleJSONToCBOR() {
	cb, err := cbor.JSONToCBOR([]byte(`{"id":9007199254740993,"tags":["a",true,null]}`))
	if err != nil {
		panic(err)
	}
	diag, err := cbor.Diagnose(cb)
	if err != nil {
		panic(err)
	}
	fmt.Println(diag)
	// Output: {_ "id": 9007199254740993, "tags": [_ "a", true, null]}
}

func ExampleCBORToJSON() {
	// a2 61 69 1b 00 20 00 00 00 00 00 01 61 74 83 61 61 f5 f6
	cborData, err := hex.DecodeString("a261691b00200000000000016174836161f5f6")
	if err != nil {
		panic(err)
	}
	jsonData, err := cbor.CBORToJSON(cborData)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(jsonData))
	// Output: {"i":9007199254740993,"t":["a",true,null]}
}
