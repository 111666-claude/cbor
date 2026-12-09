// Copyright (c) Faye Amacker. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package cbor

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"math/big"
	"strconv"
	"unicode/utf8"

	"github.com/x448/float16"
)

// TokenType describes the type of a Token returned by TokenReader.
type TokenType int

const (
	// TokenTypeInvalid is the zero value of TokenType and indicates no token.
	TokenTypeInvalid TokenType = iota
	// TokenTypeMapStart indicates the start of a CBOR map. Token.Len holds the
	// number of key-value pairs, or -1 for an indefinite-length map.
	TokenTypeMapStart
	// TokenTypeMapEnd indicates the end of a CBOR map. It is reported for both
	// definite-length and indefinite-length maps.
	TokenTypeMapEnd
	// TokenTypeArrayStart indicates the start of a CBOR array. Token.Len holds
	// the number of elements, or -1 for an indefinite-length array.
	TokenTypeArrayStart
	// TokenTypeArrayEnd indicates the end of a CBOR array. It is reported for
	// both definite-length and indefinite-length arrays.
	TokenTypeArrayEnd
	// TokenTypeTag indicates a CBOR tag. Token.Value holds the tag number (uint64).
	TokenTypeTag
	// TokenTypeUint indicates a CBOR positive integer. Token.Value holds a uint64.
	TokenTypeUint
	// TokenTypeNegInt indicates a CBOR negative integer. Token.Value holds an
	// int64, or a *big.Int if the value doesn't fit in an int64.
	TokenTypeNegInt
	// TokenTypeBytes indicates a CBOR byte string. Token.Value holds a []byte.
	// Indefinite-length byte strings are assembled from their chunks and
	// reported as a single token.
	TokenTypeBytes
	// TokenTypeString indicates a CBOR text string. Token.Value holds a string.
	// Indefinite-length text strings are assembled from their chunks and
	// reported as a single token.
	TokenTypeString
	// TokenTypeBool indicates a CBOR boolean. Token.Value holds a bool.
	TokenTypeBool
	// TokenTypeNil indicates a CBOR null. Token.Value is nil.
	TokenTypeNil
	// TokenTypeUndefined indicates a CBOR undefined. Token.Value is nil.
	TokenTypeUndefined
	// TokenTypeSimple indicates a CBOR simple value. Token.Value holds a SimpleValue.
	TokenTypeSimple
	// TokenTypeFloat indicates a CBOR floating-point number (half, single, or
	// double precision). Token.Value holds a float64.
	TokenTypeFloat
)

func (t TokenType) String() string {
	switch t {
	case TokenTypeMapStart:
		return "MapStart"
	case TokenTypeMapEnd:
		return "MapEnd"
	case TokenTypeArrayStart:
		return "ArrayStart"
	case TokenTypeArrayEnd:
		return "ArrayEnd"
	case TokenTypeTag:
		return "Tag"
	case TokenTypeUint:
		return "Uint"
	case TokenTypeNegInt:
		return "NegInt"
	case TokenTypeBytes:
		return "Bytes"
	case TokenTypeString:
		return "String"
	case TokenTypeBool:
		return "Bool"
	case TokenTypeNil:
		return "Nil"
	case TokenTypeUndefined:
		return "Undefined"
	case TokenTypeSimple:
		return "Simple"
	case TokenTypeFloat:
		return "Float"
	default:
		return "Invalid"
	}
}

// Token is a single event read from a CBOR data stream by TokenReader.
//
// Maps and arrays are reported as matching pairs of start and end tokens for
// both definite-length and indefinite-length containers, so the caller can
// track (or skip) a complete subtree regardless of how it was encoded.
//
// The content of a map is reported as alternating key and value items;
// IsKey is set on the first token of each key item.
type Token struct {
	// Type describes the kind of event this token represents.
	Type TokenType

	// Value holds the token value for scalar tokens and tags:
	// uint64 (TokenTypeUint and TokenTypeTag), int64 or *big.Int
	// (TokenTypeNegInt), []byte (TokenTypeBytes), string (TokenTypeString),
	// bool (TokenTypeBool), SimpleValue (TokenTypeSimple), float64
	// (TokenTypeFloat), and nil (TokenTypeNil and TokenTypeUndefined).
	Value any

	// Len is set for TokenTypeMapStart and TokenTypeArrayStart tokens: the
	// number of key-value pairs (map) or elements (array), or -1 for
	// indefinite-length containers.
	Len int64

	// IsKey is true if this token is (or starts) a key of the enclosing map.
	IsKey bool
}

// tokenContainer tracks an open array or map while reading tokens.
type tokenContainer struct {
	typ        cborType // cborTypeArray or cborTypeMap
	indefinite bool
	remaining  int64 // remaining items of definite-length container (map counts key and value separately)
	count      int64 // items completed so far
	tagDepth   int   // number of tags wrapping this container
}

// TokenReader reads CBOR data items from an io.Reader as a stream of tokens
// (events), in the spirit of encoding/xml's Token API. Unlike Decoder, which
// delivers each data item as a complete Go value, TokenReader reports
// container boundaries, map keys, scalars, and tags one at a time, allowing
// the caller to inspect an item incrementally and skip irrelevant subtrees.
//
// Resource limits and serialization restrictions of the underlying DecMode
// (MaxNestedLevels, MaxArrayElements, MaxMapPairs, IndefLength, TagsMd, etc.)
// are enforced the same way as by Decoder.
//
// A token is never delivered before it has been read completely: short reads
// from the underlying reader simply cause more data to be read. If the stream
// is truncated in the middle of a data item, Next returns io.ErrUnexpectedEOF.
// Once Next returns an error other than io.EOF, all subsequent calls return
// the same error; use Reset to reuse the TokenReader with a new stream.
type TokenReader struct {
	r           io.Reader
	dm          *decMode
	buf         []byte // unread data
	off         int    // next read offset in buf
	stack       []tokenContainer
	depth       int // current nesting depth (containers and pending tags)
	tagsPending int // tags read but not yet attached to their content
	err         error
}

// NewTokenReader returns a new token reader that reads CBOR tokens from r
// using the default decoding options.
func NewTokenReader(r io.Reader) *TokenReader {
	return defaultDecMode.NewTokenReader(r)
}

// NewTokenReader returns a new token reader that reads CBOR tokens from r
// using dm DecMode.
func (dm *decMode) NewTokenReader(r io.Reader) *TokenReader {
	return &TokenReader{r: r, dm: dm}
}

// Reset resets the TokenReader to read tokens from a new stream r,
// discarding any state (and any unread data) of the previous stream.
func (tr *TokenReader) Reset(r io.Reader) {
	tr.r = r
	tr.buf = tr.buf[:0]
	tr.off = 0
	tr.stack = tr.stack[:0]
	tr.depth = 0
	tr.tagsPending = 0
	tr.err = nil
}

// Next returns the next token in the stream. It returns io.EOF when the
// stream ends at a data item boundary, and io.ErrUnexpectedEOF if the stream
// ends in the middle of a data item.
func (tr *TokenReader) Next() (Token, error) {
	if tr.err != nil {
		return Token{}, tr.err
	}
	tok, err := tr.next()
	if err != nil && err != io.EOF {
		// Errors other than io.EOF are sticky: the stream position is
		// undefined after a syntax error, a resource limit violation, or
		// a read error.
		tr.err = err
	}
	return tok, err
}

// Skip discards the next complete data item (including any nested content)
// and returns after it, so the following call to Next returns the first
// token of the next item. Skip returns io.EOF if there is no next item.
func (tr *TokenReader) Skip() error {
	depth := 0
	for {
		tok, err := tr.Next()
		if err != nil {
			return err
		}
		switch tok.Type {
		case TokenTypeMapStart, TokenTypeArrayStart:
			depth++
		case TokenTypeMapEnd, TokenTypeArrayEnd:
			depth--
			if depth == 0 {
				return nil
			}
		case TokenTypeTag:
			// The tag content hasn't started yet; keep going.
		default:
			if depth == 0 {
				return nil
			}
		}
	}
}

func (tr *TokenReader) next() (Token, error) {
	if n := len(tr.stack); n > 0 {
		top := &tr.stack[n-1]
		if top.indefinite {
			// Peek ahead for the "break" code terminating the container.
			if err := tr.fillItem(1); err != nil {
				return Token{}, err
			}
			if tr.buf[tr.off] == cborBreakFlag {
				tr.off++
				if top.typ == cborTypeMap && top.count%2 != 0 {
					return Token{}, &SyntaxError{"cbor: unexpected \"break\" code"}
				}
				return tr.closeContainer()
			}
		} else if top.remaining == 0 {
			return tr.closeContainer()
		}
	}
	return tr.readItem()
}

// closeContainer pops the innermost open container and reports its end token.
func (tr *TokenReader) closeContainer() (Token, error) {
	top := tr.stack[len(tr.stack)-1]
	tr.stack = tr.stack[:len(tr.stack)-1]
	tr.depth -= 1 + top.tagDepth
	if err := tr.completeItem(); err != nil {
		return Token{}, err
	}
	if top.typ == cborTypeMap {
		return Token{Type: TokenTypeMapEnd}, nil
	}
	return Token{Type: TokenTypeArrayEnd}, nil
}

// completeItem accounts for one completed item in the enclosing container.
func (tr *TokenReader) completeItem() error {
	if n := len(tr.stack); n > 0 {
		top := &tr.stack[n-1]
		top.count++
		if top.indefinite {
			switch top.typ {
			case cborTypeArray:
				if top.count > int64(tr.dm.maxArrayElements) {
					return &MaxArrayElementsError{tr.dm.maxArrayElements}
				}
			case cborTypeMap:
				if top.count%2 == 0 && top.count/2 > int64(tr.dm.maxMapPairs) {
					return &MaxMapPairsError{tr.dm.maxMapPairs}
				}
			}
		} else {
			top.remaining--
		}
	}
	return nil
}

// isMapKey reports whether the next item is a key of the enclosing map.
func (tr *TokenReader) isMapKey() bool {
	if n := len(tr.stack); n > 0 {
		top := &tr.stack[n-1]
		return top.typ == cborTypeMap && top.count%2 == 0
	}
	return false
}

// scalar reports a completed scalar token.
func (tr *TokenReader) scalar(tok Token) (Token, error) {
	tr.depth -= tr.tagsPending
	tr.tagsPending = 0
	if err := tr.completeItem(); err != nil {
		return Token{}, err
	}
	return tok, nil
}

// startContainer pushes a new open container and reports its start token.
// length is the number of elements (array) or key-value pairs (map),
// or -1 for indefinite-length containers.
func (tr *TokenReader) startContainer(t cborType, length int64, isKey bool) (Token, error) {
	tr.depth++
	if tr.depth > tr.dm.maxNestedLevels {
		return Token{}, &MaxNestedLevelError{tr.dm.maxNestedLevels}
	}
	c := tokenContainer{typ: t, tagDepth: tr.tagsPending}
	tr.tagsPending = 0
	if length < 0 {
		c.indefinite = true
	} else {
		c.remaining = length
		if t == cborTypeMap {
			c.remaining = length * 2
		}
	}
	tr.stack = append(tr.stack, c)
	if t == cborTypeMap {
		return Token{Type: TokenTypeMapStart, Len: length, IsKey: isKey}, nil
	}
	return Token{Type: TokenTypeArrayStart, Len: length, IsKey: isKey}, nil
}

// readItem reads and reports the next token starting at tr.buf[tr.off].
func (tr *TokenReader) readItem() (Token, error) { //nolint:gocyclo
	// End of stream is a clean io.EOF only at a top-level item boundary;
	// inside an open container or after a tag it means the data item is
	// truncated.
	if len(tr.stack) > 0 || tr.tagsPending > 0 {
		if err := tr.fillItem(1); err != nil {
			return Token{}, err
		}
	} else if err := tr.fill(1); err != nil {
		return Token{}, err
	}

	isKey := tr.isMapKey()

	b := tr.buf[tr.off]
	if b == cborBreakFlag {
		return Token{}, &SyntaxError{"cbor: unexpected \"break\" code"}
	}

	t, ai := parseInitialByte(b)

	if additionalInformation(ai).isIndefiniteLength() {
		switch t {
		case cborTypeByteString, cborTypeTextString:
			if tr.dm.indefLength == IndefLengthForbidden {
				return Token{}, &IndefiniteLengthError{t}
			}
			tr.off++
			return tr.readIndefiniteString(t, isKey)
		case cborTypeArray, cborTypeMap:
			if tr.dm.indefLength == IndefLengthForbidden {
				return Token{}, &IndefiniteLengthError{t}
			}
			tr.off++
			return tr.startContainer(t, -1, isKey)
		default:
			return Token{}, &SyntaxError{"cbor: invalid additional information " + strconv.Itoa(int(ai)) + " for type " + t.String()}
		}
	}

	tr.off++ // Consume initial byte.

	val, err := tr.readArgument(t, ai)
	if err != nil {
		return Token{}, err
	}

	switch t {
	case cborTypePositiveInt:
		return tr.scalar(Token{Type: TokenTypeUint, Value: val, IsKey: isKey})

	case cborTypeNegativeInt:
		if val <= math.MaxInt64 {
			return tr.scalar(Token{Type: TokenTypeNegInt, Value: int64(-1 - int64(val)), IsKey: isKey}) //nolint:gosec
		}
		bi := new(big.Int).SetUint64(val)
		bi.Add(bi, big.NewInt(1))
		bi.Neg(bi)
		return tr.scalar(Token{Type: TokenTypeNegInt, Value: bi, IsKey: isKey})

	case cborTypeByteString, cborTypeTextString:
		return tr.readDefiniteString(t, val, isKey)

	case cborTypeArray, cborTypeMap:
		if val > math.MaxInt64 {
			return Token{}, errors.New("cbor: " + t.String() + " length " + strconv.FormatUint(val, 10) + " is too large, it would cause integer overflow")
		}
		if t == cborTypeArray {
			if val > uint64(tr.dm.maxArrayElements) {
				return Token{}, &MaxArrayElementsError{tr.dm.maxArrayElements}
			}
		} else {
			if val > uint64(tr.dm.maxMapPairs) {
				return Token{}, &MaxMapPairsError{tr.dm.maxMapPairs}
			}
		}
		return tr.startContainer(t, int64(val), isKey) //nolint:gosec

	case cborTypeTag:
		if tr.dm.tagsMd == TagsForbidden {
			return Token{}, &TagsMdError{}
		}
		if tr.dm.bignumTag == BignumTagForbidden && (val == 2 || val == 3) {
			return Token{}, &UnacceptableDataItemError{
				CBORType: cborTypeTag.String(),
				Message:  "bignum",
			}
		}
		tr.tagsPending++
		tr.depth++
		if tr.depth > tr.dm.maxNestedLevels {
			return Token{}, &MaxNestedLevelError{tr.dm.maxNestedLevels}
		}
		return Token{Type: TokenTypeTag, Value: val, IsKey: isKey}, nil

	case cborTypePrimitives:
		return tr.readPrimitive(ai, val, isKey)
	}

	return Token{}, &SyntaxError{"cbor: invalid type " + t.String()}
}

// readArgument reads the argument of a head whose initial byte (with
// additional information ai) has already been consumed.
func (tr *TokenReader) readArgument(t cborType, ai byte) (uint64, error) {
	if ai <= maxAdditionalInformationWithoutArgument {
		return uint64(ai), nil
	}

	var argSize int
	switch ai {
	case additionalInformationWith1ByteArgument:
		argSize = 1
	case additionalInformationWith2ByteArgument:
		argSize = 2
	case additionalInformationWith4ByteArgument:
		argSize = 4
	case additionalInformationWith8ByteArgument:
		argSize = 8
	default: // ai == 28, 29, 30
		return 0, &SyntaxError{"cbor: invalid additional information " + strconv.Itoa(int(ai)) + " for type " + t.String()}
	}

	if err := tr.fillItem(argSize); err != nil {
		return 0, err
	}
	var val uint64
	switch argSize {
	case 1:
		val = uint64(tr.buf[tr.off])
	case 2:
		val = uint64(binary.BigEndian.Uint16(tr.buf[tr.off:]))
	case 4:
		val = uint64(binary.BigEndian.Uint32(tr.buf[tr.off:]))
	case 8:
		val = binary.BigEndian.Uint64(tr.buf[tr.off:])
	}
	tr.off += argSize
	return val, nil
}

// readDefiniteString reads a definite-length byte or text string of val bytes
// and reports it as a single token.
func (tr *TokenReader) readDefiniteString(t cborType, val uint64, isKey bool) (Token, error) {
	if val > math.MaxInt64 {
		return Token{}, errors.New("cbor: " + t.String() + " length " + strconv.FormatUint(val, 10) + " is too large, causing integer overflow")
	}
	n := int(val) //nolint:gosec
	if err := tr.fillItem(n); err != nil {
		return Token{}, err
	}
	data := tr.buf[tr.off : tr.off+n]
	tr.off += n
	if t == cborTypeTextString {
		if tr.dm.utf8 == UTF8RejectInvalid && !utf8.Valid(data) {
			return Token{}, &SemanticError{"cbor: invalid UTF-8 string"}
		}
		return tr.scalar(Token{Type: TokenTypeString, Value: string(data), IsKey: isKey})
	}
	b := make([]byte, n)
	copy(b, data)
	return tr.scalar(Token{Type: TokenTypeBytes, Value: b, IsKey: isKey})
}

// readIndefiniteString reads an indefinite-length byte or text string
// (the indefinite-length head has already been consumed), assembles its
// chunks, and reports the result as a single token.
func (tr *TokenReader) readIndefiniteString(t cborType, isKey bool) (Token, error) {
	var data []byte
	for {
		if err := tr.fillItem(1); err != nil {
			return Token{}, err
		}
		b := tr.buf[tr.off]
		if b == cborBreakFlag {
			tr.off++
			break
		}
		nt, ai := parseInitialByte(b)
		if nt != t {
			return Token{}, &SyntaxError{"cbor: wrong element type " + nt.String() + " for indefinite-length " + t.String()}
		}
		if additionalInformation(ai).isIndefiniteLength() {
			return Token{}, &SyntaxError{"cbor: indefinite-length " + t.String() + " chunk is not definite-length"}
		}
		tr.off++
		val, err := tr.readArgument(nt, ai)
		if err != nil {
			return Token{}, err
		}
		if val > math.MaxInt64 {
			return Token{}, errors.New("cbor: " + t.String() + " length " + strconv.FormatUint(val, 10) + " is too large, causing integer overflow")
		}
		n := int(val) //nolint:gosec
		if err := tr.fillItem(n); err != nil {
			return Token{}, err
		}
		data = append(data, tr.buf[tr.off:tr.off+n]...)
		tr.off += n
	}
	if t == cborTypeTextString {
		if tr.dm.utf8 == UTF8RejectInvalid && !utf8.Valid(data) {
			return Token{}, &SemanticError{"cbor: invalid UTF-8 string"}
		}
		return tr.scalar(Token{Type: TokenTypeString, Value: string(data), IsKey: isKey})
	}
	if data == nil {
		data = []byte{}
	}
	return tr.scalar(Token{Type: TokenTypeBytes, Value: data, IsKey: isKey})
}

// readPrimitive reports a token for a CBOR primitive (major type 7) item
// whose head has already been read.
func (tr *TokenReader) readPrimitive(ai byte, val uint64, isKey bool) (Token, error) {
	switch ai {
	case additionalInformationAsFalse:
		return tr.scalar(Token{Type: TokenTypeBool, Value: false, IsKey: isKey})
	case additionalInformationAsTrue:
		return tr.scalar(Token{Type: TokenTypeBool, Value: true, IsKey: isKey})
	case additionalInformationAsNull:
		return tr.scalar(Token{Type: TokenTypeNil, IsKey: isKey})
	case additionalInformationAsUndefined:
		return tr.scalar(Token{Type: TokenTypeUndefined, IsKey: isKey})
	case additionalInformationAsFloat16:
		f := float64(float16.Frombits(uint16(val)).Float32()) //nolint:gosec
		if err := tr.acceptableFloat(f); err != nil {
			return Token{}, err
		}
		return tr.scalar(Token{Type: TokenTypeFloat, Value: f, IsKey: isKey})
	case additionalInformationAsFloat32:
		f := float64(math.Float32frombits(uint32(val))) //nolint:gosec
		if err := tr.acceptableFloat(f); err != nil {
			return Token{}, err
		}
		return tr.scalar(Token{Type: TokenTypeFloat, Value: f, IsKey: isKey})
	case additionalInformationAsFloat64:
		f := math.Float64frombits(val)
		if err := tr.acceptableFloat(f); err != nil {
			return Token{}, err
		}
		return tr.scalar(Token{Type: TokenTypeFloat, Value: f, IsKey: isKey})
	}

	// Simple values: ai < 20 encodes the value directly, ai == 24 encodes it
	// in the argument byte.
	if ai == additionalInformationWith1ByteArgument && val < 32 {
		return Token{}, &SyntaxError{"cbor: invalid simple value " + strconv.Itoa(int(val)) + " for type " + cborTypePrimitives.String()}
	}
	if tr.dm.simpleValues != nil && tr.dm.simpleValues.rejected[SimpleValue(val)] { //nolint:gosec
		return Token{}, &UnacceptableDataItemError{
			CBORType: cborTypePrimitives.String(),
			Message:  "simple value " + strconv.FormatInt(int64(val), 10) + " is not recognized", //nolint:gosec
		}
	}
	return tr.scalar(Token{Type: TokenTypeSimple, Value: SimpleValue(val), IsKey: isKey}) //nolint:gosec
}

func (tr *TokenReader) acceptableFloat(f float64) error {
	d := decoder{dm: tr.dm}
	return d.acceptableFloat(f)
}

// fill reads from the underlying reader until at least n bytes are buffered
// or an error occurs. It returns io.EOF only if the stream ended before n
// bytes could be buffered.
func (tr *TokenReader) fill(n int) error {
	var readErr error
	for len(tr.buf)-tr.off < n {
		if readErr != nil {
			// More data is needed and the last read returned an error.
			return readErr
		}
		readErr = tr.readMore()
	}
	return nil
}

// fillItem is like fill, but reports end of stream as io.ErrUnexpectedEOF
// because it is only called in the middle of a data item.
func (tr *TokenReader) fillItem(n int) error {
	err := tr.fill(n)
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// readMore reads more data from the underlying reader into the buffer.
func (tr *TokenReader) readMore() error {
	// Copy unread data over read data and reset off to 0.
	if tr.off > 0 {
		tr.buf = append(tr.buf[:0], tr.buf[tr.off:]...)
		tr.off = 0
	}

	// Grow buf if needed.
	const minRead = 512
	if cap(tr.buf)-len(tr.buf) < minRead {
		newBuf := make([]byte, len(tr.buf), 2*cap(tr.buf)+minRead)
		copy(newBuf, tr.buf)
		tr.buf = newBuf
	}

	n, err := tr.r.Read(tr.buf[len(tr.buf):cap(tr.buf)])
	tr.buf = tr.buf[:len(tr.buf)+n]
	return err
}
