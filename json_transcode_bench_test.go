// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor_test

import (
	"bytes"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

// BenchmarkCBORToJSON measures the direct CBOR->JSON entry point on the fixed
// 10000-record fixture (229743 CBOR bytes -> 378924 JSON bytes). The
// acceptance budget is an average of at most 4 MiB allocated per operation.
func BenchmarkCBORToJSON(b *testing.B) {
	data := buildTranscodeCBORFixture(b)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()

	b.ResetTimer()
	for b.Loop() {
		out, err := cbor.CBORToJSON(data)
		if err != nil {
			b.Fatal(err)
		}
		if len(out) != transcodeJSONSize {
			b.Fatalf("output size = %d, want %d", len(out), transcodeJSONSize)
		}
	}
}

// BenchmarkJSONToCBOR measures the reverse direction on the same document in
// its compact JSON form.
func BenchmarkJSONToCBOR(b *testing.B) {
	cborData := buildTranscodeCBORFixture(b)
	jsonData, err := cbor.CBORToJSON(cborData)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(jsonData)))
	b.ReportAllocs()

	b.ResetTimer()
	for b.Loop() {
		out, err := cbor.JSONToCBOR(jsonData)
		if err != nil {
			b.Fatal(err)
		}
		if len(out) == 0 {
			b.Fatal("empty CBOR output")
		}
	}
}

// BenchmarkCBORToJSONStream measures the streaming reader/writer entry point
// with a bytes.Reader and bytes.Buffer, including buffered I/O wrappers.
func BenchmarkCBORToJSONStream(b *testing.B) {
	data := buildTranscodeCBORFixture(b)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()

	b.ResetTimer()
	for b.Loop() {
		var out bytes.Buffer
		if err := cbor.TranscodeCBORToJSON(&out, bytes.NewReader(data)); err != nil {
			b.Fatal(err)
		}
		if out.Len() != transcodeJSONSize {
			b.Fatalf("output size = %d, want %d", out.Len(), transcodeJSONSize)
		}
	}
}

// BenchmarkJSONToCBORStream measures the streaming JSON->CBOR entry point.
func BenchmarkJSONToCBORStream(b *testing.B) {
	cborData := buildTranscodeCBORFixture(b)
	jsonData, err := cbor.CBORToJSON(cborData)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(jsonData)))
	b.ReportAllocs()

	b.ResetTimer()
	for b.Loop() {
		var out bytes.Buffer
		if err := cbor.TranscodeJSONToCBOR(&out, bytes.NewReader(jsonData)); err != nil {
			b.Fatal(err)
		}
		if out.Len() == 0 {
			b.Fatal("empty CBOR output")
		}
	}
}
