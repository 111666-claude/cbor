// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"bytes"
	"io"
	"testing"
)

// buildLargeThenSmallStream encodes an 8 MiB byte string followed by 100
// small integers (0..99) and returns the concatenated CBOR data items.
func buildLargeThenSmallStream(tb testing.TB) []byte {
	tb.Helper()

	large := make([]byte, 8<<20)
	for i := range large {
		large[i] = byte(i % 251)
	}
	bigItem, err := Marshal(large)
	if err != nil {
		tb.Fatalf("Marshal(%d-byte byte string): %v", len(large), err)
	}

	stream := make([]byte, 0, len(bigItem)+200)
	stream = append(stream, bigItem...)
	for i := range 100 {
		smallItem, err := Marshal(i)
		if err != nil {
			tb.Fatalf("Marshal(%d): %v", i, err)
		}
		stream = append(stream, smallItem...)
	}
	return stream
}

// TestDecoderShrinkBufAfterLargeDataItem verifies that after decoding a large
// data item, the Decoder reclaims the idle buffer capacity while continuing
// to decode subsequent small data items without loss or duplication.
func TestDecoderShrinkBufAfterLargeDataItem(t *testing.T) {
	for _, r := range streamTestReaders {
		t.Run(r.name, func(t *testing.T) {
			stream := buildLargeThenSmallStream(t)

			// Length of the leading 8 MiB byte string data item (5-byte head + payload).
			bigItemLen := 5 + (8 << 20)

			decoder := NewDecoder(r.newReader(stream))

			// Read the large data item into the buffer without consuming it,
			// to observe the capacity it required before reclamation.
			n, err := decoder.readNext(decoder.d.dm)
			if err != nil {
				t.Fatalf("readNext(large byte string): %v", err)
			}
			if n != bigItemLen {
				t.Fatalf("readNext returned n = %d, want %d", n, bigItemLen)
			}
			if cap(decoder.buf) <= maxRetainedBufCap {
				t.Fatalf("cap(buf) while holding large data item = %d, want > %d", cap(decoder.buf), maxRetainedBufCap)
			}

			// Decode the 8 MiB byte string.
			var got []byte
			if err := decoder.Decode(&got); err != nil {
				t.Fatalf("Decode(large byte string): %v", err)
			}
			if len(got) != 8<<20 {
				t.Fatalf("decoded byte string length = %d, want %d", len(got), 8<<20)
			}
			for i, b := range got {
				if b != byte(i%251) {
					t.Fatalf("decoded byte string mismatch at index %d: got %d, want %d", i, b, byte(i%251))
				}
			}

			// Decode the 100 small integers in order, checking every value.
			for i := range 100 {
				var v int
				if err := decoder.Decode(&v); err != nil {
					t.Fatalf("Decode(small integer #%d): %v", i, err)
				}
				if v != i {
					t.Fatalf("small integer #%d = %d, want %d", i, v, i)
				}
			}

			// All data items have been consumed; only EOF remains.
			var v any
			if err := decoder.Decode(&v); err != io.EOF {
				t.Fatalf("Decode() after stream end = %v, want io.EOF", err)
			}
			if got := decoder.NumBytesRead(); got != len(stream) {
				t.Fatalf("NumBytesRead() = %d, want %d", got, len(stream))
			}

			if cap(decoder.buf) > maxRetainedBufCap {
				t.Fatalf("cap(buf) after sequence = %d, want <= %d", cap(decoder.buf), maxRetainedBufCap)
			}
		})
	}
}

// TestDecoderShrinkBufPreservesUnreadTail verifies that buffer reclamation
// moves, rather than discards, the unread tail left after a large data item.
func TestDecoderShrinkBufPreservesUnreadTail(t *testing.T) {
	const trailingItems = 5

	for _, r := range streamTestReaders {
		t.Run(r.name, func(t *testing.T) {
			stream := buildLargeThenSmallStream(t)

			// Append extra CBOR integers that stay unread after the main
			// sequence is decoded.
			tail := make([]byte, 0, 16)
			for i := 100; i < 100+trailingItems; i++ {
				item, err := Marshal(i)
				if err != nil {
					t.Fatalf("Marshal(%d): %v", i, err)
				}
				tail = append(tail, item...)
			}
			stream = append(stream, tail...)

			decoder := NewDecoder(r.newReader(stream))

			var got []byte
			if err := decoder.Decode(&got); err != nil {
				t.Fatalf("Decode(large byte string): %v", err)
			}
			for i := range 100 {
				var v int
				if err := decoder.Decode(&v); err != nil {
					t.Fatalf("Decode(small integer #%d): %v", i, err)
				}
				if v != i {
					t.Fatalf("small integer #%d = %d, want %d", i, v, i)
				}
			}

			// Idle capacity is reclaimed even though a tail remains unread.
			if cap(decoder.buf) > maxRetainedBufCap {
				t.Fatalf("cap(buf) = %d, want <= %d", cap(decoder.buf), maxRetainedBufCap)
			}

			// Buffered() exposes whichever tail bytes have already been read
			// (none may be buffered yet with a small-read reader); they must
			// match the corresponding prefix of the expected tail.
			buffered, err := io.ReadAll(decoder.Buffered())
			if err != nil {
				t.Fatalf("io.ReadAll(Buffered()): %v", err)
			}
			if !bytes.HasPrefix(tail, buffered) {
				t.Fatalf("Buffered() = %x, want a prefix of %x", buffered, tail)
			}

			// The tail can still be decoded correctly.
			for i := 100; i < 100+trailingItems; i++ {
				var v int
				if err := decoder.Decode(&v); err != nil {
					t.Fatalf("Decode(tail integer #%d): %v", i, err)
				}
				if v != i {
					t.Fatalf("tail integer = %d, want %d", v, i)
				}
			}
			if got := decoder.NumBytesRead(); got != len(stream) {
				t.Fatalf("NumBytesRead() = %d, want %d", got, len(stream))
			}
		})
	}
}

// TestDecoderShrinkBufWithDecodeSkipAlternation verifies buffer reclamation
// when Decode and Skip are used alternately on the small data items following
// a large data item.
func TestDecoderShrinkBufWithDecodeSkipAlternation(t *testing.T) {
	for _, r := range streamTestReaders {
		t.Run(r.name, func(t *testing.T) {
			stream := buildLargeThenSmallStream(t)
			decoder := NewDecoder(r.newReader(stream))

			var got []byte
			if err := decoder.Decode(&got); err != nil {
				t.Fatalf("Decode(large byte string): %v", err)
			}
			if len(got) != 8<<20 {
				t.Fatalf("decoded byte string length = %d, want %d", len(got), 8<<20)
			}

			for i := range 100 {
				if i%2 == 0 {
					var v int
					if err := decoder.Decode(&v); err != nil {
						t.Fatalf("Decode(small integer #%d): %v", i, err)
					}
					if v != i {
						t.Fatalf("small integer #%d = %d, want %d", i, v, i)
					}
				} else {
					if err := decoder.Skip(); err != nil {
						t.Fatalf("Skip(small integer #%d): %v", i, err)
					}
				}
			}

			if err := decoder.Skip(); err != io.EOF {
				t.Fatalf("Skip() after stream end = %v, want io.EOF", err)
			}
			if got := decoder.NumBytesRead(); got != len(stream) {
				t.Fatalf("NumBytesRead() = %d, want %d", got, len(stream))
			}
			if cap(decoder.buf) > maxRetainedBufCap {
				t.Fatalf("cap(buf) = %d, want <= %d", cap(decoder.buf), maxRetainedBufCap)
			}
		})
	}
}

// TestDecoderShrinkBufWithLargeUnreadTail verifies the geometric sizing path
// when the unread tail itself is larger than maxRetainedBufCap: with a reader
// that delivers the whole stream up front, the buffer is shrunk to the next
// geometric step that fits the tail instead of being pinned at ~16 MiB, and
// draining the tail eventually reclaims all idle capacity.
func TestDecoderShrinkBufWithLargeUnreadTail(t *testing.T) {
	stream := buildLargeThenSmallStream(t)

	// Append a second byte string whose size exceeds the retained cap.
	second := make([]byte, 600<<10)
	for i := range second {
		second[i] = byte(i / 7)
	}
	secondItem, err := Marshal(second)
	if err != nil {
		t.Fatalf("Marshal(second byte string): %v", err)
	}
	stream = append(stream, secondItem...)

	t.Run("geometric shrink retains buffered tail", func(t *testing.T) {
		// bytes.Reader can deliver the whole stream in one Read, so the second
		// byte string is already in dec.buf when shrinkBuf runs.
		decoder := NewDecoder(bytes.NewReader(stream))

		var first []byte
		if err := decoder.Decode(&first); err != nil {
			t.Fatalf("Decode(first byte string): %v", err)
		}
		for i := range 100 {
			var v int
			if err := decoder.Decode(&v); err != nil {
				t.Fatalf("Decode(small integer #%d): %v", i, err)
			}
			if v != i {
				t.Fatalf("small integer #%d = %d, want %d", i, v, i)
			}
		}

		// The 600 KiB tail doesn't fit in the retained cap, so the buffer is
		// shrunk geometrically instead of being pinned at ~16 MiB, while
		// remaining large enough to hold the complete unread tail.
		if cap(decoder.buf) >= 16<<20 {
			t.Fatalf("cap(buf) with large unread tail = %d, want geometric shrink", cap(decoder.buf))
		}
		if cap(decoder.buf) < len(secondItem) {
			t.Fatalf("cap(buf) = %d, want >= unread tail length %d", cap(decoder.buf), len(secondItem))
		}
		if cap(decoder.buf) <= maxRetainedBufCap {
			t.Fatalf("cap(buf) = %d, want geometric step above retained cap", cap(decoder.buf))
		}

		// The tail is intact and decodes to the original data.
		var gotSecond []byte
		if err := decoder.Decode(&gotSecond); err != nil {
			t.Fatalf("Decode(second byte string): %v", err)
		}
		if !bytes.Equal(gotSecond, second) {
			t.Fatalf("decoded second byte string doesn't match original (len %d vs %d)", len(gotSecond), len(second))
		}

		if got := decoder.NumBytesRead(); got != len(stream) {
			t.Fatalf("NumBytesRead() = %d, want %d", got, len(stream))
		}
		if cap(decoder.buf) > maxRetainedBufCap {
			t.Fatalf("cap(buf) after draining tail = %d, want <= %d", cap(decoder.buf), maxRetainedBufCap)
		}
	})

	t.Run("draining tail works with small reads", func(t *testing.T) {
		for _, r := range streamTestReaders {
			t.Run(r.name, func(t *testing.T) {
				decoder := NewDecoder(r.newReader(stream))

				var first []byte
				if err := decoder.Decode(&first); err != nil {
					t.Fatalf("Decode(first byte string): %v", err)
				}
				for i := range 100 {
					var v int
					if err := decoder.Decode(&v); err != nil {
						t.Fatalf("Decode(small integer #%d): %v", i, err)
					}
					if v != i {
						t.Fatalf("small integer #%d = %d, want %d", i, v, i)
					}
				}

				// The tail decodes correctly regardless of read size.
				var gotSecond []byte
				if err := decoder.Decode(&gotSecond); err != nil {
					t.Fatalf("Decode(second byte string): %v", err)
				}
				if !bytes.Equal(gotSecond, second) {
					t.Fatalf("decoded second byte string doesn't match original (len %d vs %d)", len(gotSecond), len(second))
				}

				if got := decoder.NumBytesRead(); got != len(stream) {
					t.Fatalf("NumBytesRead() = %d, want %d", got, len(stream))
				}
				if cap(decoder.buf) > maxRetainedBufCap {
					t.Fatalf("cap(buf) after draining tail = %d, want <= %d", cap(decoder.buf), maxRetainedBufCap)
				}
			})
		}
	})
}

// TestDecoderShrinkBufErrorRecovery verifies that buffer reclamation doesn't
// change error recovery semantics: a rejected data item still advances to the
// next data item, and a malformed data item still doesn't advance.
func TestDecoderShrinkBufErrorRecovery(t *testing.T) {
	t.Run("rejected data item advances", func(t *testing.T) {
		dm := mustDecMode(t, DecOptions{IndefLength: IndefLengthForbidden})

		stream := buildLargeThenSmallStream(t)
		// Append a forbidden indefinite-length array followed by a valid int.
		stream = append(stream, 0x9f, 0x01, 0xff) // [_ 1]
		validItem, err := Marshal(42)
		if err != nil {
			t.Fatalf("Marshal(42): %v", err)
		}
		stream = append(stream, validItem...)

		decoder := dm.NewDecoder(bytes.NewReader(stream))

		var big []byte
		if err := decoder.Decode(&big); err != nil {
			t.Fatalf("Decode(large byte string): %v", err)
		}
		for i := range 100 {
			var v int
			if err := decoder.Decode(&v); err != nil {
				t.Fatalf("Decode(small integer #%d): %v", i, err)
			}
			if v != i {
				t.Fatalf("small integer #%d = %d, want %d", i, v, i)
			}
		}

		// The forbidden data item returns an error but advances to the next item.
		var rejected any
		err = decoder.Decode(&rejected)
		checkErrorType(t, "Decode(forbidden indefinite array)", err, (*IndefiniteLengthError)(nil))

		var v int
		if err := decoder.Decode(&v); err != nil {
			t.Fatalf("Decode(item after rejected item): %v", err)
		}
		if v != 42 {
			t.Fatalf("item after rejected item = %d, want 42", v)
		}
		if got := decoder.NumBytesRead(); got != len(stream) {
			t.Fatalf("NumBytesRead() = %d, want %d", got, len(stream))
		}
		if cap(decoder.buf) > maxRetainedBufCap {
			t.Fatalf("cap(buf) = %d, want <= %d", cap(decoder.buf), maxRetainedBufCap)
		}
	})

	t.Run("malformed data item does not advance", func(t *testing.T) {
		stream := buildLargeThenSmallStream(t)
		stream = append(stream, 0xc0) // tag with no content: incomplete data item

		decoder := NewDecoder(bytes.NewReader(stream))

		var big []byte
		if err := decoder.Decode(&big); err != nil {
			t.Fatalf("Decode(large byte string): %v", err)
		}
		for i := range 100 {
			var v int
			if err := decoder.Decode(&v); err != nil {
				t.Fatalf("Decode(small integer #%d): %v", i, err)
			}
			if v != i {
				t.Fatalf("small integer #%d = %d, want %d", i, v, i)
			}
		}

		wantBytesRead := decoder.NumBytesRead()
		for range 2 {
			var v any
			err := decoder.Decode(&v)
			if err != io.ErrUnexpectedEOF {
				t.Fatalf("Decode(malformed item) error = %v, want io.ErrUnexpectedEOF", err)
			}
			if got := decoder.NumBytesRead(); got != wantBytesRead {
				t.Fatalf("NumBytesRead() = %d, want unchanged %d", got, wantBytesRead)
			}
		}
		if cap(decoder.buf) > maxRetainedBufCap {
			t.Fatalf("cap(buf) = %d, want <= %d", cap(decoder.buf), maxRetainedBufCap)
		}
	})
}

// BenchmarkDecoderShrinkLargeItemThenSmallItems measures the sequence of one
// 8 MiB byte string followed by 100 small integers, including the buffer
// reclamation after the large data item.
func BenchmarkDecoderShrinkLargeItemThenSmallItems(b *testing.B) {
	stream := buildLargeThenSmallStream(b)
	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		decoder := NewDecoder(bytes.NewReader(stream))
		var big []byte
		if err := decoder.Decode(&big); err != nil {
			b.Fatalf("Decode(large byte string): %v", err)
		}
		for i := range 100 {
			var v int
			if err := decoder.Decode(&v); err != nil {
				b.Fatalf("Decode(small integer #%d): %v", i, err)
			}
			if v != i {
				b.Fatalf("small integer #%d = %d, want %d", i, v, i)
			}
		}
		if cap(decoder.buf) > maxRetainedBufCap {
			b.Fatalf("cap(buf) = %d, want <= %d", cap(decoder.buf), maxRetainedBufCap)
		}
	}
}
