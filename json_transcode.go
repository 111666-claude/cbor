// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"unicode/utf8"

	"github.com/x448/float16"
)

// This file provides direct, streaming-friendly transcoding between JSON and
// the JSON-compatible subset of CBOR.
//
// The supported data model is:
//
//   - objects with text-string keys,
//   - arrays,
//   - UTF-8 text strings,
//   - booleans,
//   - null,
//   - integers in the CBOR integer range (0..2^64-1 and -2^64..-1), which are
//     preserved exactly (including integers larger than float64 can represent
//     exactly, such as 9007199254740993),
//   - floating-point numbers (encoded/decoded as CBOR float16/float32/float64
//     and emitted as shortest round-trip JSON numbers).
//
// CBOR data items that have no JSON representation (byte strings, tags,
// undefined and other non-boolean/non-null simple values, and NaN/Infinity)
// and CBOR maps whose keys are not text strings are rejected with a clear
// error instead of being coerced or staged through a generic value tree.
//
// The byte-slice entry points transcode exactly one data item and reject
// trailing data. The streaming entry points transcode a sequence of
// concatenated messages, preserving one-to-one message boundaries.

// maxJSONTranscodeDepth bounds container nesting while transcoding. It is
// deliberately larger than the default DecOptions.MaxNestedLevels so valid
// deeply nested messages are accepted while malformed input cannot exhaust
// the goroutine stack.
const maxJSONTranscodeDepth = 10000

// JSONToCBORTranscoder adapts [TranscodeJSONToCBOR] to the [Transcoder]
// interface, so it can be assigned to
// [EncOptions.JSONMarshalerTranscoder]. It transcodes one JSON data item
// (which is all a json.Marshaler produces) into one CBOR data item.
var JSONToCBORTranscoder Transcoder = jsonToCBORTranscoder{}

// CBORToJSONTranscoder adapts [TranscodeCBORToJSON] to the [Transcoder]
// interface, so it can be assigned to
// [DecOptions.JSONUnmarshalerTranscoder]. It transcodes one CBOR data item
// into one compact JSON value.
var CBORToJSONTranscoder Transcoder = cborToJSONTranscoder{}

type jsonToCBORTranscoder struct{}

func (jsonToCBORTranscoder) Transcode(dst io.Writer, src io.Reader) error {
	return TranscodeJSONToCBOR(dst, src)
}

type cborToJSONTranscoder struct{}

func (cborToJSONTranscoder) Transcode(dst io.Writer, src io.Reader) error {
	return TranscodeCBORToJSON(dst, src)
}

// JSON2CBOR is an alias for [JSONToCBOR].
func JSON2CBOR(jsonData []byte) ([]byte, error) {
	return JSONToCBOR(jsonData)
}

// CBOR2JSON is an alias for [CBORToJSON].
func CBOR2JSON(cborData []byte) ([]byte, error) {
	return CBORToJSON(cborData)
}

// JSONToCBOR converts exactly one JSON-encoded data item in jsonData into
// its CBOR encoding.
//
// JSON object keys must be strings (as guaranteed by the JSON grammar).
// Integer literals are parsed and encoded as CBOR integers without going
// through float64, so precision is preserved for every integer in the CBOR
// integer range, including 9007199254740993 (2^53+1). Non-integral JSON
// numbers are encoded as CBOR float64. JSON containers are emitted with
// indefinite-length CBOR heads, which keeps the conversion streaming and
// avoids buffering or counting container elements.
//
// It returns an error if jsonData is empty, contains invalid JSON, contains
// trailing data after the first value, or contains an integer that cannot be
// represented as a CBOR integer.
func JSONToCBOR(jsonData []byte) ([]byte, error) {
	if len(jsonData) == 0 {
		return nil, errors.New("cbor: JSONToCBOR: empty JSON input")
	}

	var out []byte
	tx := newJSONToCBORTx(json.NewDecoder(bytes.NewReader(jsonData)), func(p []byte) error {
		out = append(out, p...)
		return nil
	})
	tx.dec.UseNumber()

	if err := tx.value(); err != nil {
		// A single top-level value was expected; an EOF here means empty or
		// truncated JSON (encoding/json may report it as io.EOF on some Go
		// versions and as a *json.SyntaxError on others).
		if errors.Is(err, io.EOF) {
			return nil, errors.New("cbor: JSONToCBOR: unexpected end of JSON input")
		}
		return nil, fmt.Errorf("cbor: JSONToCBOR: %w", err)
	}

	// Reject trailing JSON values or garbage after the single top-level value.
	if _, err := tx.dec.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("cbor: JSONToCBOR: trailing JSON data after the first value")
		}
		return nil, fmt.Errorf("cbor: JSONToCBOR: invalid JSON after top-level value: %w", err)
	}

	return out, nil
}

// CBORToJSON converts exactly one CBOR data item in cborData into compact
// JSON. The conversion is a direct recursive scan: no generic Go value tree
// is allocated, which keeps allocation and peak memory low for large
// documents.
//
// CBOR maps must have text-string keys; non-string keys are rejected. CBOR
// types without a JSON equivalent (byte strings, tags, undefined/simple
// values other than true/false/null, and NaN/Infinity) are rejected with a
// descriptive error. Integers are emitted as exact decimal literals.
//
// It returns an error if cborData is empty, truncated or malformed, contains
// more than one data item (trailing bytes), or uses an unsupported type.
func CBORToJSON(cborData []byte) ([]byte, error) { //nolint:revive // cbor.CBORToJSON is the intended cross-format entry name
	if len(cborData) == 0 {
		return nil, errors.New("cbor: CBORToJSON: empty CBOR input")
	}

	dst := make([]byte, 0, cborJSONOutputCapHint(len(cborData)))
	out, off, err := appendCBORJSONItem(dst, cborData)
	if err != nil {
		return nil, err
	}
	if off != len(cborData) {
		return nil, fmt.Errorf("cbor: CBORToJSON: %d trailing byte(s) after CBOR value at offset %d",
			len(cborData)-off, off)
	}
	return out, nil
}

// TranscodeJSONToCBOR reads a stream of concatenated JSON values from src and
// writes each value as one CBOR data item to dst. Message boundaries are
// preserved one-to-one: every JSON value (including nested containers) maps
// to exactly one self-delimiting CBOR item, and a value that fails to
// transcode stops the stream with an error.
//
// Input may contain whitespace between values, as produced by json.Encoder.
// The output is a concatenation of CBOR data items suitable for cbor.Decoder.
func TranscodeJSONToCBOR(dst io.Writer, src io.Reader) error {
	if dst == nil {
		return errors.New("cbor: TranscodeJSONToCBOR: nil destination writer")
	}
	if src == nil {
		return errors.New("cbor: TranscodeJSONToCBOR: nil source reader")
	}

	bw, ok := dst.(*bufio.Writer)
	if !ok {
		bw = bufio.NewWriterSize(dst, jsonTranscodeBufferSize)
	}

	tx := newJSONToCBORTx(json.NewDecoder(src), func(p []byte) error {
		_, err := bw.Write(p)
		return err
	})
	tx.dec.UseNumber()

	if err := tx.run(); err != nil {
		_ = bw.Flush()
		return err
	}
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("cbor: TranscodeJSONToCBOR: write failed: %w", err)
	}
	return nil
}

// TranscodeCBORToJSON reads a stream of concatenated CBOR data items from src
// and writes each item as one compact JSON value to dst. Message boundaries
// are preserved one-to-one. The output is a concatenation of compact JSON
// values (a JSON stream readable by encoding/json.Decoder); no separators
// or newlines are inserted.
//
// Truncated or malformed items and unsupported types stop the stream with a
// descriptive error. A clean EOF after a complete item ends successfully.
func TranscodeCBORToJSON(dst io.Writer, src io.Reader) error {
	if dst == nil {
		return errors.New("cbor: TranscodeCBORToJSON: nil destination writer")
	}
	if src == nil {
		return errors.New("cbor: TranscodeCBORToJSON: nil source reader")
	}

	bw, ok := dst.(*bufio.Writer)
	if !ok {
		bw = bufio.NewWriterSize(dst, jsonTranscodeBufferSize)
	}

	var in []byte
	readBuf := make([]byte, jsonTranscodeReadSize)
	out := make([]byte, 0, jsonTranscodeOutputInitCap)

	for {
		out = out[:0]
		var off int
		var err error
		out, off, err = appendCBORJSONItem(out, in)
		if err == nil {
			if _, werr := bw.Write(out); werr != nil {
				return fmt.Errorf("cbor: TranscodeCBORToJSON: write failed: %w", werr)
			}
			in = in[off:]
			continue
		}

		var truncated *cb2jsonTruncatedError
		if !errors.As(err, &truncated) {
			return err
		}

		// The buffered input does not yet contain a complete item. Read more.
		n, rerr := src.Read(readBuf)
		if n > 0 {
			in = append(in, readBuf[:n]...)
			continue
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				if len(in) == 0 {
					return bw.Flush()
				}
				// End of input with a partial CBOR item: flush complete
				// messages already written and report the truncation.
				_ = bw.Flush()
				return err
			}
			return fmt.Errorf("cbor: TranscodeCBORToJSON: read failed: %w", rerr)
		}
	}
}

// JSONToCBORStream is an alias for [TranscodeJSONToCBOR].
func JSONToCBORStream(dst io.Writer, src io.Reader) error {
	return TranscodeJSONToCBOR(dst, src)
}

// CBORToJSONStream is an alias for [TranscodeCBORToJSON].
func CBORToJSONStream(dst io.Writer, src io.Reader) error { //nolint:revive // consistent with CBORToJSON naming
	return TranscodeCBORToJSON(dst, src)
}

const (
	jsonTranscodeBufferSize    = 64 << 10
	jsonTranscodeReadSize      = 64 << 10
	jsonTranscodeOutputInitCap = 4 << 10
)

func cborJSONOutputCapHint(n int) int {
	// Compact JSON is typically a little larger than the corresponding CBOR
	// (decimal integers and escaped strings). 2x covers the common case in a
	// single allocation; append growth handles anything larger.
	if n > 1<<62 {
		return 0
	}
	return n*2 + 16
}

// jsonToCBORTx drives encoding/json's token stream and emits CBOR bytes.
type jsonToCBORTx struct {
	dec  *json.Decoder
	emit func(p []byte) error
	// containerDepth is the number of JSON containers whose opening delimiter
	// has been written but whose closing delimiter has not yet been consumed.
	// It lets run distinguish a clean EOF between top-level messages from an
	// EOF that truncates a value inside a container (encoding/json reports
	// both as io.EOF from Token in some truncated states). On an error the
	// transaction is aborted, so leaving the depth elevated is harmless.
	containerDepth int
	scratch        [9]byte
}

func newJSONToCBORTx(dec *json.Decoder, emit func(p []byte) error) *jsonToCBORTx {
	return &jsonToCBORTx{dec: dec, emit: emit}
}

// run transcodes every top-level JSON value until EOF.
func (tx *jsonToCBORTx) run() error {
	for {
		err := tx.value()
		if err == nil {
			continue
		}
		if errors.Is(err, io.EOF) && tx.containerDepth == 0 {
			return nil
		}
		if errors.Is(err, io.EOF) {
			return errors.New("cbor: TranscodeJSONToCBOR: unexpected end of JSON input inside a container")
		}
		return fmt.Errorf("cbor: TranscodeJSONToCBOR: %w", err)
	}
}

// value consumes one complete JSON value (including nested containers) and
// writes its CBOR encoding.
func (tx *jsonToCBORTx) value() error {
	tok, err := tx.dec.Token()
	if err != nil {
		return err
	}

	switch v := tok.(type) {
	case json.Delim:
		return tx.delim(v)
	case string:
		return tx.textString(v)
	case json.Number:
		return tx.number(v)
	case bool:
		if v {
			return tx.emitByte(cborTrue)
		}
		return tx.emitByte(cborFalse)
	case nil:
		return tx.emitByte(cborNil)
	default:
		return fmt.Errorf("unsupported JSON token type %T", tok)
	}
}

func (tx *jsonToCBORTx) delim(d json.Delim) error {
	switch d {
	case '{':
		// Indefinite-length map: 0xbf ... 0xff.
		if err := tx.emitByte(byte(cborTypeMap) | additionalInformationAsIndefiniteLengthFlag); err != nil {
			return err
		}
		tx.containerDepth++
		for tx.dec.More() {
			keyTok, err := tx.dec.Token()
			if err != nil {
				return err
			}
			key, ok := keyTok.(string)
			if !ok {
				return fmt.Errorf("JSON object key is %T, want string", keyTok)
			}
			if err := tx.textString(key); err != nil {
				return err
			}
			if err := tx.value(); err != nil {
				return err
			}
		}
		if _, err := tx.dec.Token(); err != nil { // consume '}'
			return err
		}
		if err := tx.emitByte(cborBreakFlag); err != nil {
			return err
		}
		tx.containerDepth--
		return nil

	case '[':
		// Indefinite-length array: 0x9f ... 0xff.
		if err := tx.emitByte(byte(cborTypeArray) | additionalInformationAsIndefiniteLengthFlag); err != nil {
			return err
		}
		tx.containerDepth++
		for tx.dec.More() {
			if err := tx.value(); err != nil {
				return err
			}
		}
		if _, err := tx.dec.Token(); err != nil { // consume ']'
			return err
		}
		if err := tx.emitByte(cborBreakFlag); err != nil {
			return err
		}
		tx.containerDepth--
		return nil

	case '}', ']':
		return fmt.Errorf("unexpected JSON closing delimiter %q", d)
	default:
		return fmt.Errorf("unsupported JSON delimiter %q", d)
	}
}

func (tx *jsonToCBORTx) textString(s string) error {
	if !utf8.ValidString(s) {
		return errors.New("JSON string is not valid UTF-8")
	}
	head := appendHead(tx.scratch[:0], byte(cborTypeTextString), uint64(len(s)))
	if err := tx.emit(head); err != nil {
		return err
	}
	return tx.emitString(s)
}

func (tx *jsonToCBORTx) number(n json.Number) error {
	s := n.String()
	if isJSONIntegerLiteral(s) {
		head, err := appendJSONIntegerCBOR(tx.scratch[:0], s)
		if err != nil {
			return err
		}
		return tx.emit(head)
	}

	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("invalid JSON number %q: %w", s, err)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return fmt.Errorf("JSON number %q is not a finite number", s)
	}
	head := appendFloat64(tx.scratch[:0], f)
	return tx.emit(head)
}

func (tx *jsonToCBORTx) emitByte(b byte) error {
	tx.scratch[0] = b
	return tx.emit(tx.scratch[:1])
}

func (tx *jsonToCBORTx) emitString(s string) error {
	// Emit the string bytes without copying through the scratch array.
	return tx.emit([]byte(s))
}

// isJSONIntegerLiteral reports whether s is a JSON number consisting solely
// of an optional minus sign and decimal digits (no fraction or exponent).
// encoding/json has already validated the number grammar.
func isJSONIntegerLiteral(s string) bool {
	if s == "" {
		return false
	}
	i := 0
	if s[0] == '-' {
		i = 1
		if len(s) == 1 {
			return false
		}
	}
	for ; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// appendJSONIntegerCBOR appends the CBOR integer encoding of a JSON integer
// literal to dst. Only integers in the CBOR integer range are accepted;
// values outside it return an error rather than being rounded or stringified.
func appendJSONIntegerCBOR(dst []byte, s string) ([]byte, error) {
	if s[0] == '-' {
		mag := s[1:]
		if mag == "0" { // "-0" is zero.
			return appendHead(dst, byte(cborTypePositiveInt), 0), nil
		}
		u, err := strconv.ParseUint(mag, 10, 64)
		if err == nil {
			// CBOR negative integer encodes value -1-n where n is the head
			// argument, so for value -u the argument is u-1.
			return appendHead(dst, byte(cborTypeNegativeInt), u-1), nil
		}
		// The only negative magnitude that fits CBOR negative integers but not
		// ParseUint is 2^64 (value -2^64, head argument MaxUint64).
		if mag == "18446744073709551616" {
			return appendHead(dst, byte(cborTypeNegativeInt), math.MaxUint64), nil
		}
		return nil, fmt.Errorf("integer %s is outside the CBOR integer range (-2^64..2^64-1)", s)
	}

	u, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("integer %s is outside the CBOR integer range (0..2^64-1)", s)
	}
	return appendHead(dst, byte(cborTypePositiveInt), u), nil
}

// cb2jsonScanner is a zero-tree recursive CBOR-to-JSON scanner.
type cb2jsonScanner struct {
	src []byte
	off int
	dst []byte
}

// cb2jsonTruncatedError indicates that src ended before a CBOR item was fully
// read. The streaming wrapper uses errors.As to distinguish it from hard
// errors and refill its input buffer.
type cb2jsonTruncatedError struct {
	offset int
}

func (e *cb2jsonTruncatedError) Error() string {
	return fmt.Sprintf("cbor: CBORToJSON: truncated CBOR data at offset %d (unexpected end of input)", e.offset)
}

func (s *cb2jsonScanner) truncated() error {
	return &cb2jsonTruncatedError{offset: s.off}
}

// appendCBORJSONItem appends the compact JSON encoding of exactly one CBOR
// data item at src[0:] to dst and returns the new destination slice and the
// offset immediately after the item.
func appendCBORJSONItem(dst []byte, src []byte) (out []byte, off int, err error) {
	s := &cb2jsonScanner{src: src, dst: dst}
	if valueErr := s.value(0); valueErr != nil {
		return s.dst, s.off, valueErr
	}
	return s.dst, s.off, nil
}

// readLength reads a CBOR length or element-count argument and returns it as
// an int. The value is checked against the remaining input before the
// conversion, so the conversion cannot overflow on any supported platform.
func (s *cb2jsonScanner) readLength(ai byte) (int, error) {
	n, err := s.readArgument(ai)
	if err != nil {
		return 0, err
	}
	remaining := len(s.src) - s.off
	if n > uint64(remaining) { //nolint:gosec // remaining is non-negative and bounded by len(src)
		return 0, s.truncated()
	}
	return int(n), nil //nolint:gosec // n <= remaining <= maxInt
}

func (s *cb2jsonScanner) value(depth int) error {
	if depth > maxJSONTranscodeDepth {
		return fmt.Errorf("cbor: CBORToJSON: nesting depth exceeds limit of %d", maxJSONTranscodeDepth)
	}
	if s.off >= len(s.src) {
		return s.truncated()
	}

	start := s.off
	b := s.src[s.off]
	s.off++

	t := getType(b)
	ai := getAdditionalInformation(b)

	switch t {
	case cborTypePositiveInt:
		n, err := s.readArgument(ai)
		if err != nil {
			return err
		}
		s.dst = strconv.AppendUint(s.dst, n, 10)
		return nil

	case cborTypeNegativeInt:
		n, err := s.readArgument(ai)
		if err != nil {
			return err
		}
		s.dst = append(s.dst, '-')
		if n == math.MaxUint64 {
			// n+1 overflows uint64; the magnitude is exactly 2^64.
			s.dst = append(s.dst, "18446744073709551616"...)
		} else {
			s.dst = strconv.AppendUint(s.dst, n+1, 10)
		}
		return nil

	case cborTypeTextString:
		return s.textString(ai)

	case cborTypeByteString:
		return fmt.Errorf("cbor: CBORToJSON: CBOR byte string at offset %d has no JSON equivalent", start)

	case cborTypeArray:
		return s.array(ai, depth)

	case cborTypeMap:
		return s.mapValue(ai, depth)

	case cborTypeTag:
		n, err := s.readArgument(ai)
		if err != nil {
			return err
		}
		return fmt.Errorf("cbor: CBORToJSON: CBOR tag number %d at offset %d has no JSON equivalent", n, start)

	case cborTypePrimitives:
		return s.primitive(b, ai, start)
	}

	return fmt.Errorf("cbor: CBORToJSON: unsupported CBOR initial byte 0x%02x at offset %d", b, start)
}

// readArgument reads the unsigned argument encoded after an initial byte.
// The caller has already consumed the initial byte.
func (s *cb2jsonScanner) readArgument(ai byte) (uint64, error) {
	switch {
	case ai <= maxAdditionalInformationWithoutArgument:
		return uint64(ai), nil
	case ai == additionalInformationWith1ByteArgument:
		if s.off+1 > len(s.src) {
			return 0, s.truncated()
		}
		n := uint64(s.src[s.off])
		s.off++
		return n, nil
	case ai == additionalInformationWith2ByteArgument:
		if s.off+2 > len(s.src) {
			return 0, s.truncated()
		}
		n := uint64(bigEndianUint16(s.src[s.off:]))
		s.off += 2
		return n, nil
	case ai == additionalInformationWith4ByteArgument:
		if s.off+4 > len(s.src) {
			return 0, s.truncated()
		}
		n := uint64(bigEndianUint32(s.src[s.off:]))
		s.off += 4
		return n, nil
	case ai == additionalInformationWith8ByteArgument:
		if s.off+8 > len(s.src) {
			return 0, s.truncated()
		}
		n := bigEndianUint64(s.src[s.off:])
		s.off += 8
		return n, nil
	default:
		return 0, fmt.Errorf("cbor: CBORToJSON: invalid additional information %d at offset %d", ai, s.off-1)
	}
}

func bigEndianUint16(b []byte) uint16 {
	return uint16(b[0])<<8 | uint16(b[1])
}

func bigEndianUint32(b []byte) uint32 {
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

func bigEndianUint64(b []byte) uint64 {
	return uint64(b[0])<<56 | uint64(b[1])<<48 | uint64(b[2])<<40 | uint64(b[3])<<32 |
		uint64(b[4])<<24 | uint64(b[5])<<16 | uint64(b[6])<<8 | uint64(b[7])
}

func (s *cb2jsonScanner) primitive(initial, ai byte, start int) error {
	switch ai {
	case additionalInformationAsFalse:
		s.dst = append(s.dst, "false"...)
		return nil
	case additionalInformationAsTrue:
		s.dst = append(s.dst, "true"...)
		return nil
	case additionalInformationAsNull:
		s.dst = append(s.dst, "null"...)
		return nil
	case additionalInformationAsUndefined:
		return fmt.Errorf("cbor: CBORToJSON: CBOR undefined simple value at offset %d has no JSON equivalent", start)
	case additionalInformationWith1ByteArgument: // ai == 24: one-byte simple value
		if s.off >= len(s.src) {
			return s.truncated()
		}
		sv := s.src[s.off]
		s.off++
		return fmt.Errorf("cbor: CBORToJSON: CBOR simple value %d at offset %d has no JSON equivalent", sv, start)
	case additionalInformationAsFloat16:
		if s.off+2 > len(s.src) {
			return s.truncated()
		}
		bits := bigEndianUint16(s.src[s.off:])
		s.off += 2
		f := float16.Float16(bits).Float32()
		if math.IsNaN(float64(f)) {
			return fmt.Errorf("cbor: CBORToJSON: CBOR float16 NaN at offset %d has no JSON equivalent", start)
		}
		if math.IsInf(float64(f), 0) {
			return fmt.Errorf("cbor: CBORToJSON: CBOR float16 infinity at offset %d has no JSON equivalent", start)
		}
		s.dst = strconv.AppendFloat(s.dst, float64(f), 'g', -1, 32)
		return nil
	case additionalInformationAsFloat32:
		if s.off+4 > len(s.src) {
			return s.truncated()
		}
		bits := bigEndianUint32(s.src[s.off:])
		s.off += 4
		f := math.Float32frombits(bits)
		if math.IsNaN(float64(f)) {
			return fmt.Errorf("cbor: CBORToJSON: CBOR float32 NaN at offset %d has no JSON equivalent", start)
		}
		if math.IsInf(float64(f), 0) {
			return fmt.Errorf("cbor: CBORToJSON: CBOR float32 infinity at offset %d has no JSON equivalent", start)
		}
		s.dst = strconv.AppendFloat(s.dst, float64(f), 'g', -1, 32)
		return nil
	case additionalInformationAsFloat64:
		if s.off+8 > len(s.src) {
			return s.truncated()
		}
		bits := bigEndianUint64(s.src[s.off:])
		s.off += 8
		f := math.Float64frombits(bits)
		if math.IsNaN(f) {
			return fmt.Errorf("cbor: CBORToJSON: CBOR float64 NaN at offset %d has no JSON equivalent", start)
		}
		if math.IsInf(f, 0) {
			return fmt.Errorf("cbor: CBORToJSON: CBOR float64 infinity at offset %d has no JSON equivalent", start)
		}
		s.dst = strconv.AppendFloat(s.dst, f, 'g', -1, 64)
		return nil
	case additionalInformationAsIndefiniteLengthFlag: // 0xff break outside a container
		return fmt.Errorf("cbor: CBORToJSON: unexpected CBOR break code at offset %d", start)
	default:
		if ai < additionalInformationAsFalse {
			return fmt.Errorf("cbor: CBORToJSON: CBOR simple value %d at offset %d has no JSON equivalent", ai, start)
		}
		return fmt.Errorf("cbor: CBORToJSON: invalid CBOR primitive initial byte 0x%02x at offset %d", initial, start)
	}
}

func (s *cb2jsonScanner) textString(ai byte) error {
	if ai == additionalInformationAsIndefiniteLengthFlag {
		s.dst = append(s.dst, '"')
		for {
			if s.off >= len(s.src) {
				return s.truncated()
			}
			chunkHead := s.src[s.off]
			if chunkHead == cborBreakFlag {
				s.off++
				break
			}
			if getType(chunkHead) != cborTypeTextString ||
				getAdditionalInformation(chunkHead) == additionalInformationAsIndefiniteLengthFlag {
				return fmt.Errorf("cbor: CBORToJSON: indefinite text string chunk at offset %d must be a definite text string, got %s",
					s.off, getType(chunkHead))
			}
			s.off++
			n, err := s.readLength(getAdditionalInformation(chunkHead))
			if err != nil {
				return err
			}
			if err := s.appendStringContent(n); err != nil {
				return err
			}
		}
		s.dst = append(s.dst, '"')
		return nil
	}

	n, err := s.readLength(ai)
	if err != nil {
		return err
	}
	s.dst = append(s.dst, '"')
	if err := s.appendStringContent(n); err != nil {
		return err
	}
	s.dst = append(s.dst, '"')
	return nil
}

// appendStringContent appends the JSON-escaped content of the CBOR text string
// of length n at the current offset (without surrounding quotes).
func (s *cb2jsonScanner) appendStringContent(n int) error {
	chunk := s.src[s.off : s.off+n]
	dst, err := appendJSONEscapedContent(s.dst, chunk)
	if err != nil {
		return fmt.Errorf("cbor: CBORToJSON: %w", err)
	}
	s.dst = dst
	s.off += n
	return nil
}

func (s *cb2jsonScanner) array(ai byte, depth int) error {
	if ai == additionalInformationAsIndefiniteLengthFlag {
		s.dst = append(s.dst, '[')
		first := true
		for {
			if s.off >= len(s.src) {
				return s.truncated()
			}
			if s.src[s.off] == cborBreakFlag {
				s.off++
				break
			}
			if !first {
				s.dst = append(s.dst, ',')
			}
			first = false
			if err := s.value(depth + 1); err != nil {
				return err
			}
		}
		s.dst = append(s.dst, ']')
		return nil
	}

	n, err := s.readLength(ai)
	if err != nil {
		return err
	}
	s.dst = append(s.dst, '[')
	for i := range n {
		if i > 0 {
			s.dst = append(s.dst, ',')
		}
		if err := s.value(depth + 1); err != nil {
			return err
		}
	}
	s.dst = append(s.dst, ']')
	return nil
}

func (s *cb2jsonScanner) mapValue(ai byte, depth int) error {
	if ai == additionalInformationAsIndefiniteLengthFlag {
		s.dst = append(s.dst, '{')
		first := true
		for {
			if s.off >= len(s.src) {
				return s.truncated()
			}
			if s.src[s.off] == cborBreakFlag {
				s.off++
				break
			}
			if !first {
				s.dst = append(s.dst, ',')
			}
			first = false
			if err := s.mapKey(); err != nil {
				return err
			}
			s.dst = append(s.dst, ':')
			if err := s.value(depth + 1); err != nil {
				return err
			}
		}
		s.dst = append(s.dst, '}')
		return nil
	}

	n, err := s.readLength(ai)
	if err != nil {
		return err
	}
	s.dst = append(s.dst, '{')
	for i := range n {
		if i > 0 {
			s.dst = append(s.dst, ',')
		}
		if err := s.mapKey(); err != nil {
			return err
		}
		s.dst = append(s.dst, ':')
		if err := s.value(depth + 1); err != nil {
			return err
		}
	}
	s.dst = append(s.dst, '}')
	return nil
}

// mapKey reads a CBOR text-string map key and appends its JSON-quoted form
// to s.dst. Any other key type is rejected because JSON object keys are
// always strings.
func (s *cb2jsonScanner) mapKey() error {
	if s.off >= len(s.src) {
		return s.truncated()
	}
	head := s.src[s.off]
	t := getType(head)
	ai := getAdditionalInformation(head)
	if t != cborTypeTextString {
		return fmt.Errorf("cbor: CBORToJSON: non-string map key at offset %d is %s (initial byte 0x%02x); JSON object keys must be text strings",
			s.off, t.String(), head)
	}

	s.off++
	s.dst = append(s.dst, '"')

	if ai == additionalInformationAsIndefiniteLengthFlag {
		for {
			if s.off >= len(s.src) {
				return s.truncated()
			}
			chunkHead := s.src[s.off]
			if chunkHead == cborBreakFlag {
				s.off++
				break
			}
			if getType(chunkHead) != cborTypeTextString ||
				getAdditionalInformation(chunkHead) == additionalInformationAsIndefiniteLengthFlag {
				return fmt.Errorf("cbor: CBORToJSON: indefinite map key chunk at offset %d must be a definite text string, got %s",
					s.off, getType(chunkHead))
			}
			s.off++
			n, err := s.readLength(getAdditionalInformation(chunkHead))
			if err != nil {
				return err
			}
			if err := s.appendStringContent(n); err != nil {
				return err
			}
		}
	} else {
		n, err := s.readLength(ai)
		if err != nil {
			return err
		}
		if err := s.appendStringContent(n); err != nil {
			return err
		}
	}

	s.dst = append(s.dst, '"')
	return nil
}

// appendJSONEscapedContent appends the JSON-escaped form of a CBOR text
// string's content (without surrounding quotes) to dst. It validates UTF-8
// and escapes the characters that JSON requires to be escaped.
func appendJSONEscapedContent(dst, b []byte) ([]byte, error) {
	const hexDigits = "0123456789abcdef"

	for i := 0; i < len(b); {
		c := b[i]

		if c < 0x20 {
			switch c {
			case '\b':
				dst = append(dst, '\\', 'b')
			case '\f':
				dst = append(dst, '\\', 'f')
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				dst = append(dst, '\\', 'u', '0', '0',
					hexDigits[c>>4], hexDigits[c&0x0f])
			}
			i++
			continue
		}

		switch c {
		case '"':
			dst = append(dst, '\\', '"')
			i++
			continue
		case '\\':
			dst = append(dst, '\\', '\\')
			i++
			continue
		}

		if c < 0x80 {
			// Printable ASCII (including DEL, which JSON permits unescaped).
			dst = append(dst, c)
			i++
			continue
		}

		r, size := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && size == 1 {
			return dst, fmt.Errorf("invalid UTF-8 byte 0x%02x at string offset %d", c, i)
		}
		dst = append(dst, b[i:i+size]...)
		i += size
	}

	return dst, nil
}
