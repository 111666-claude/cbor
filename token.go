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

// TokenType identifies the kind of a Token read by TokenReader.
type TokenType uint8

const (
	// TokenTypeInvalid is the zero value and never identifies a delivered token.
	TokenTypeInvalid TokenType = iota

	// TokenTypeUint is an unsigned integer (CBOR major type 0). Its value is in Token.Uint.
	TokenTypeUint

	// TokenTypeInt is a negative integer (CBOR major type 1) that fits in int64.
	// Its value is in Token.Int. Negative integers below math.MinInt64 are
	// delivered as TokenTypeBigInt.
	TokenTypeInt

	// TokenTypeBigInt is a negative integer (CBOR major type 1) that overflows
	// int64. Its value is in Token.Big.
	TokenTypeBigInt

	// TokenTypeByteString is a CBOR byte string (major type 2). Its value is in
	// Token.Bytes. Indefinite-length byte strings are coalesced into a single
	// token, so callers see no per-chunk events.
	TokenTypeByteString

	// TokenTypeTextString is a CBOR text string (major type 3). Its value is in
	// Token.Text. Indefinite-length text strings are coalesced into a single
	// token, so callers see no per-chunk events.
	TokenTypeTextString

	// TokenTypeArrayStart marks the beginning of a CBOR array (major type 4).
	// The declared number of elements is in Token.Length; Length is -1 for an
	// indefinite-length array, which is terminated by TokenTypeArrayEnd.
	TokenTypeArrayStart

	// TokenTypeArrayEnd marks the end of an array opened with TokenTypeArrayStart.
	TokenTypeArrayEnd

	// TokenTypeMapStart marks the beginning of a CBOR map (major type 5). The
	// declared number of key-value pairs is in Token.Length; Length is -1 for an
	// indefinite-length map, which is terminated by TokenTypeMapEnd.
	TokenTypeMapStart

	// TokenTypeMapEnd marks the end of a map opened with TokenTypeMapStart.
	TokenTypeMapEnd

	// TokenTypeTag is a CBOR tag (major type 6). The tag number is in Token.Tag.
	// The tagged content follows as the next token (or subtree of tokens).
	TokenTypeTag

	// TokenTypeBool is a CBOR boolean. Its value is in Token.Bool.
	TokenTypeBool

	// TokenTypeNull is the CBOR null value (0xf6).
	TokenTypeNull

	// TokenTypeUndefined is the CBOR undefined value (0xf7).
	TokenTypeUndefined

	// TokenTypeSimple is a CBOR simple value other than false, true, null, and
	// undefined. Its value is in Token.Simple.
	TokenTypeSimple

	// TokenTypeFloat is a CBOR floating-point number. Its value is in Token.Float.
	TokenTypeFloat
)

// String returns the name of the token type.
func (t TokenType) String() string {
	switch t {
	case TokenTypeUint:
		return "uint"
	case TokenTypeInt:
		return "int"
	case TokenTypeBigInt:
		return "big int"
	case TokenTypeByteString:
		return "byte string"
	case TokenTypeTextString:
		return "text string"
	case TokenTypeArrayStart:
		return "array start"
	case TokenTypeArrayEnd:
		return "array end"
	case TokenTypeMapStart:
		return "map start"
	case TokenTypeMapEnd:
		return "map end"
	case TokenTypeTag:
		return "tag"
	case TokenTypeBool:
		return "bool"
	case TokenTypeNull:
		return "null"
	case TokenTypeUndefined:
		return "undefined"
	case TokenTypeSimple:
		return "simple value"
	case TokenTypeFloat:
		return "float"
	default:
		return "invalid"
	}
}

// Token is a single CBOR syntax event read by TokenReader.
//
// Only the field matching Type is meaningful:
//   - TokenTypeUint: Uint
//   - TokenTypeInt: Int
//   - TokenTypeBigInt: Big
//   - TokenTypeByteString: Bytes (a copy, safe to retain)
//   - TokenTypeTextString: Text (a copy, safe to retain)
//   - TokenTypeArrayStart, TokenTypeMapStart: Length (-1 for indefinite length)
//   - TokenTypeTag: Tag
//   - TokenTypeBool: Bool
//   - TokenTypeSimple: Simple
//   - TokenTypeFloat: Float
//
// Key reports whether the token begins a map key. For a key that is itself a
// container or tagged item, only the first token of that key subtree has Key
// set to true.
type Token struct {
	Type   TokenType
	Key    bool
	Length int // declared number of array elements or map pairs; -1 for indefinite length

	Uint   uint64
	Int    int64
	Big    *big.Int
	Bytes  []byte
	Text   string
	Tag    uint64
	Bool   bool
	Simple SimpleValue
	Float  float64
}

// IsKey reports whether the token begins a map key.
func (tok Token) IsKey() bool { return tok.Key }

// UintValue returns the unsigned integer carried by a TokenTypeUint token.
func (tok Token) UintValue() (uint64, error) {
	if tok.Type != TokenTypeUint {
		return 0, &TokenTypeError{got: tok.Type, want: TokenTypeUint}
	}
	return tok.Uint, nil
}

// IntValue returns the signed integer carried by a TokenTypeInt token.
func (tok Token) IntValue() (int64, error) {
	if tok.Type != TokenTypeInt {
		return 0, &TokenTypeError{got: tok.Type, want: TokenTypeInt}
	}
	return tok.Int, nil
}

// BigIntValue returns the integer carried by a TokenTypeBigInt token.
func (tok Token) BigIntValue() (*big.Int, error) {
	if tok.Type != TokenTypeBigInt {
		return nil, &TokenTypeError{got: tok.Type, want: TokenTypeBigInt}
	}
	return tok.Big, nil
}

// BytesValue returns the byte string carried by a TokenTypeByteString token.
func (tok Token) BytesValue() ([]byte, error) {
	if tok.Type != TokenTypeByteString {
		return nil, &TokenTypeError{got: tok.Type, want: TokenTypeByteString}
	}
	return tok.Bytes, nil
}

// TextValue returns the text string carried by a TokenTypeTextString token.
func (tok Token) TextValue() (string, error) {
	if tok.Type != TokenTypeTextString {
		return "", &TokenTypeError{got: tok.Type, want: TokenTypeTextString}
	}
	return tok.Text, nil
}

// FloatValue returns the floating-point number carried by a TokenTypeFloat token.
func (tok Token) FloatValue() (float64, error) {
	if tok.Type != TokenTypeFloat {
		return 0, &TokenTypeError{got: tok.Type, want: TokenTypeFloat}
	}
	return tok.Float, nil
}

// String returns a compact debug representation of the token.
func (tok Token) String() string {
	switch tok.Type {
	case TokenTypeUint:
		return strconv.FormatUint(tok.Uint, 10)
	case TokenTypeInt:
		return strconv.FormatInt(tok.Int, 10)
	case TokenTypeBigInt:
		return tok.Big.String()
	case TokenTypeByteString:
		return "h'" + bytesToHex(tok.Bytes) + "'"
	case TokenTypeTextString:
		return strconv.Quote(tok.Text)
	case TokenTypeArrayStart:
		if tok.Length < 0 {
			return "[_ ("
		}
		return "[(" + strconv.Itoa(tok.Length) + ")"
	case TokenTypeArrayEnd:
		return "]"
	case TokenTypeMapStart:
		if tok.Length < 0 {
			return "{_ ("
		}
		return "{(" + strconv.Itoa(tok.Length) + ")"
	case TokenTypeMapEnd:
		return "}"
	case TokenTypeTag:
		return strconv.FormatUint(tok.Tag, 10) + "("
	case TokenTypeBool:
		return strconv.FormatBool(tok.Bool)
	case TokenTypeNull:
		return "null"
	case TokenTypeUndefined:
		return "undefined"
	case TokenTypeSimple:
		return "simple(" + strconv.FormatUint(uint64(tok.Simple), 10) + ")"
	case TokenTypeFloat:
		return strconv.FormatFloat(tok.Float, 'g', -1, 64)
	default:
		return "invalid token"
	}
}

func bytesToHex(b []byte) string {
	const hexDigits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, c := range b {
		out[2*i] = hexDigits[c>>4]
		out[2*i+1] = hexDigits[c&0x0f]
	}
	return string(out)
}

// TokenTypeError is returned by a Token value accessor when the token's Type
// does not match the accessor.
type TokenTypeError struct {
	got  TokenType
	want TokenType
}

func (e *TokenTypeError) Error() string {
	return "cbor: token of type " + e.got.String() + " is not a " + e.want.String()
}

// MaxTokenSizeError indicates that a single scalar token (a byte string or text
// string) exceeds DecOptions.MaxTokenSize.
type MaxTokenSizeError struct {
	cborType cborType
	size     int
	limit    int
}

func (e *MaxTokenSizeError) Error() string {
	return "cbor: " + e.cborType.String() + " of size " + strconv.Itoa(e.size) +
		" exceeds MaxTokenSize " + strconv.Itoa(e.limit)
}

// tokenFrame tracks one open array or map while streaming tokens.
type tokenFrame struct {
	typ cborType

	// remaining counts the unconsumed items for a definite-length container
	// (a map counts each key and each value separately). It is -1 for an
	// indefinite-length container.
	remaining int

	// itemCount counts consumed items in an indefinite-length container.
	itemCount int

	// isKey reports whether the next item in a map is its key. Only meaningful
	// for map frames.
	isKey bool
}

// tagEntry records one open tag so that the tag's depth is released once its
// content item (possibly a container subtree) is fully delivered.
type tagEntry struct {
	// frameDepth is the number of frames open when the tag was emitted. The tag
	// content completes when the frame stack returns to this depth on a
	// non-tag item.
	frameDepth int

	// isKey is the map key/value slot the tag occupies in its parent. The flag
	// is carried through the tag and reported again on the content's first
	// token, because a tagged map key is still a key.
	isKey bool
}

// indefStringState tracks an in-progress indefinite-length byte/text string,
// which is coalesced into a single token.
type indefStringState struct {
	typ  cborType
	buf  []byte
	size int // total payload bytes accumulated so far
}

// TokenReader reads CBOR data items from an io.Reader as a sequence of tokens.
//
// Unlike Decoder, which materializes each complete CBOR data item into a Go
// value, TokenReader reports container boundaries, map keys, scalars, and tags
// one event at a time. Definite-length and indefinite-length containers produce
// the same sequence of events apart from the Length reported on the start token.
// Callers can skip an entire subtree, including its nested containers, with Skip.
//
// Before any token of a data item is delivered, TokenReader reads ahead enough
// to confirm the whole item is present and well-formed under the decoding
// mode's resource limits, so a short read never produces a partial scalar and
// truncation yields io.ErrUnexpectedEOF rather than a half token.
//
// TokenReader is not safe for concurrent use.
type TokenReader struct {
	r  io.Reader
	dm *decMode
	d  decoder // reused for head parsing and whole-item validation

	buf       []byte
	off       int // next read offset in buf
	bytesRead int

	frames []tokenFrame
	tags   []tagEntry
	depth  int // open arrays, maps, and tag chains counted toward MaxNestedLevels
	str    *indefStringState

	// skipItem is true while Skip drains a subtree; it only suppresses
	// whole-item read-ahead validation because Skip validates the item itself
	// up front.
	skipItem bool

	fatal bool // a syntax or resource-limit error invalidated the stream
}

// NewTokenReader returns a new token reader that reads from r using the default
// decoding options.
func NewTokenReader(r io.Reader) *TokenReader {
	return defaultDecMode.NewTokenReader(r)
}

// NewTokenReader returns a new token reader that reads from r using dm decoding
// mode. The resource and serialization restrictions of dm (MaxNestedLevels,
// MaxArrayElements, MaxMapPairs, MaxTokenSize, IndefLength, TagsMd, NaN, Inf,
// UTF8, and SimpleValues) apply to tokens as they do to Decoder.Decode.
func (dm *decMode) NewTokenReader(r io.Reader) *TokenReader {
	return &TokenReader{r: r, dm: dm, d: decoder{dm: dm}}
}

// Reset discards all buffered data and internal state, making the
// TokenReader ready to read a new stream from r.
func (tr *TokenReader) Reset(r io.Reader) {
	tr.r = r
	tr.buf = tr.buf[:0]
	tr.off = 0
	tr.bytesRead = 0
	tr.frames = tr.frames[:0]
	tr.tags = tr.tags[:0]
	tr.depth = 0
	tr.str = nil
	tr.skipItem = false
	tr.fatal = false
	tr.d.reset(nil)
	tr.d.dm = tr.dm
}

// NumBytesRead returns the number of bytes consumed from the underlying reader.
func (tr *TokenReader) NumBytesRead() int {
	return tr.bytesRead
}

// Next returns the next CBOR token. It returns io.EOF when there is no more
// data at a token boundary. A truncated data item yields io.ErrUnexpectedEOF,
// while syntax errors and resource-limit violations yield their concrete error
// types (e.g. *SyntaxError, *MaxNestedLevelError, *MaxTokenSizeError); after
// such an error the TokenReader must be Reset before further use.
func (tr *TokenReader) Next() (Token, error) {
	return tr.next(true)
}

// Skip advances past the next complete CBOR data item without materializing its
// scalar values. If the next item is a container or tagged item, Skip consumes
// the whole subtree (including its terminating end or break) and leaves the
// reader positioned at the following item. It returns io.EOF at a token
// boundary when no data remains.
func (tr *TokenReader) Skip() error {
	if tr.fatal {
		return errors.New("cbor: TokenReader is in an error state; call Reset before reuse")
	}
	// Validate and buffer the whole item first, so a truncated or malformed
	// item fails deterministically without partially advancing state.
	if tr.pendingValidation() {
		if err := tr.ensureCompleteItem(); err != nil {
			return err
		}
	}

	// Snapshot the structural depth before the item; drain tokens until both
	// stacks return to (or below) that depth, meaning the whole item — including
	// any tag chain whose content this Skip is draining — is consumed.
	targetFrames := len(tr.frames)
	targetTags := len(tr.tags)
	tr.skipItem = true
	defer func() { tr.skipItem = false }()

	for {
		if _, err := tr.next(false); err != nil {
			return err
		}
		if len(tr.frames) <= targetFrames && len(tr.tags) <= targetTags {
			return nil
		}
	}
}

// next drives the streaming state machine. When materialize is false, scalar
// payloads are discarded (used while Skip drains a subtree).
func (tr *TokenReader) next(materialize bool) (Token, error) {
	if tr.fatal {
		return Token{}, errors.New("cbor: TokenReader is in an error state; call Reset before reuse")
	}

	// Continue coalescing an open indefinite-length string.
	if tr.str != nil {
		return tr.nextIndefStringChunk(materialize)
	}

	// Close a definite-length container whose items are exhausted.
	if len(tr.frames) > 0 {
		top := &tr.frames[len(tr.frames)-1]
		if top.remaining == 0 {
			return tr.closeFrame()
		}
	}

	// Handle a break code terminating an indefinite-length container.
	if peeked, err := tr.peekByte(); err != nil {
		return Token{}, err
	} else if peeked == cborBreakFlag {
		if len(tr.frames) == 0 || tr.frames[len(tr.frames)-1].remaining >= 0 {
			return tr.fail(&SyntaxError{"cbor: unexpected \"break\" code"})
		}
		top := &tr.frames[len(tr.frames)-1]
		if top.typ == cborTypeMap && top.itemCount%2 == 1 {
			return tr.fail(&SyntaxError{"cbor: unexpected \"break\" code"})
		}
		tr.off++
		tr.bytesRead++
		return tr.closeFrame()
	}

	// At a top-level boundary, read ahead until the whole next data item is
	// buffered and well-formed under the resource limits, so no token is
	// delivered for an incomplete item. Skip drives its own drain loop and
	// must not re-validate each inner item as a top-level item.
	if !tr.skipItem && tr.pendingValidation() {
		if err := tr.ensureCompleteItem(); err != nil {
			return Token{}, err
		}
	}

	t, ai, val, err := tr.readHead()
	if err != nil {
		return Token{}, err
	}

	switch t {
	case cborTypePositiveInt:
		tok := Token{Type: TokenTypeUint, Uint: val}
		tr.finishItem(&tok)
		return tok, nil

	case cborTypeNegativeInt:
		tok := Token{Type: TokenTypeInt, Int: int64(-1) ^ int64(val)} //nolint:gosec
		if val > math.MaxInt64 {
			bi := new(big.Int).SetUint64(val)
			bi.Add(bi, big.NewInt(1))
			bi.Neg(bi)
			tok = Token{Type: TokenTypeBigInt, Big: bi}
		}
		tr.finishItem(&tok)
		return tok, nil

	case cborTypeByteString, cborTypeTextString:
		if additionalInformation(ai).isIndefiniteLength() {
			if tr.dm.indefLength == IndefLengthForbidden {
				return tr.fail(&IndefiniteLengthError{t})
			}
			tr.str = &indefStringState{typ: t}
			return tr.nextIndefStringChunk(materialize)
		}
		return tr.readDefiniteString(t, val, materialize)

	case cborTypeArray, cborTypeMap:
		return tr.readContainerHead(t, ai, val)

	case cborTypeTag:
		if tr.dm.tagsMd == TagsForbidden {
			return tr.fail(&TagsMdError{})
		}
		tr.depth++
		if tr.depth > tr.dm.maxNestedLevels {
			return tr.fail(&MaxNestedLevelError{tr.dm.maxNestedLevels})
		}
		tok := Token{Type: TokenTypeTag, Tag: val}
		// A tag is an item in its parent, but the item only completes once its
		// content is delivered, so it is booked by finishItem when that happens.
		isKey := tr.peekKeyFlag()
		tok.Key = isKey
		tr.tags = append(tr.tags, tagEntry{frameDepth: len(tr.frames), isKey: isKey})
		return tok, nil

	case cborTypePrimitives:
		return tr.readPrimitive(ai, val)

	default:
		return tr.fail(&SyntaxError{"cbor: invalid major type " + strconv.Itoa(int(t))})
	}
}

// pendingValidation reports whether the next data item has not yet been read
// ahead and validated as a complete item. A frame already on the stack means
// its enclosing item was validated when it was opened.
func (tr *TokenReader) pendingValidation() bool {
	return len(tr.frames) == 0 && len(tr.tags) == 0
}

// ensureCompleteItem reads until the next complete CBOR data item is buffered
// and passes the wellformed-syntax and resource-limit checks of the decoding
// mode. On entry tr.off points at the first byte of the item; on success the
// entire item is available in tr.buf starting at tr.off.
func (tr *TokenReader) ensureCompleteItem() error {
	// No data buffered yet: a clean reader EOF is a token-boundary EOF, not
	// truncation.
	if tr.off >= len(tr.buf) {
		if err := tr.fill(); err != nil {
			return err // io.EOF, or the reader's own error
		}
	}
	for {
		if tr.off < len(tr.buf) {
			tr.d.reset(tr.buf[tr.off:])
			savedDm := tr.d.dm
			tr.d.dm = tr.dm.wellformedSyntaxMode
			err := tr.d.wellformed(true, false)
			tr.d.dm = savedDm
			if err == nil {
				// The item is well-formed; enforce the scalar token size limit
				// before any of its tokens are delivered.
				if sizeErr := tr.checkTokenSize(); sizeErr != nil {
					tr.fatal = true
					return sizeErr
				}
				return nil
			}
			if err != io.ErrUnexpectedEOF {
				// A definite syntax/resource error: reuse it directly.
				tr.fatal = true
				return err
			}
			// io.ErrUnexpectedEOF means the item needs more bytes. Reject a
			// declared oversized scalar immediately rather than buffering a
			// potentially huge payload; wellformedness cannot confirm it yet.
			if sizeErr := tr.checkOversizedStringHead(); sizeErr != nil {
				tr.fatal = true
				return sizeErr
			}
		}
		if err := tr.fill(); err != nil {
			if err == io.EOF {
				// Some bytes were already buffered, so an exhausted reader means
				// the data item is truncated.
				return io.ErrUnexpectedEOF
			}
			return err
		}
	}
}

// checkOversizedStringHead inspects the head of the buffered, still-incomplete
// data item and returns a MaxTokenSizeError if it declares a definite-length
// string larger than the limit. It only reads the head and never the payload,
// so it is safe to call before the whole item has arrived.
func (tr *TokenReader) checkOversizedStringHead() error {
	d := decoder{data: tr.buf[tr.off:], dm: tr.dm.wellformedSyntaxMode}
	t, ai, val, err := d.wellformedHead()
	if err != nil {
		return nil // head itself incomplete; retry after more data arrives
	}
	if (t == cborTypeByteString || t == cborTypeTextString) &&
		!additionalInformation(ai).isIndefiniteLength() &&
		val > uint64(tr.dm.maxTokenSize) {
		return &MaxTokenSizeError{
			cborType: t,
			size:     int(val), //nolint:gosec
			limit:    tr.dm.maxTokenSize,
		}
	}
	return nil
}

// checkTokenSize verifies that every byte/text string within the buffered
// complete data item, including the coalesced payload of indefinite-length
// strings, stays within MaxTokenSize. It assumes the item is well-formed.
func (tr *TokenReader) checkTokenSize() error {
	d := decoder{data: tr.buf[tr.off:], dm: tr.dm.wellformedSyntaxMode}
	return checkTokenSizeRecursive(&d, tr.dm.maxTokenSize)
}

func checkTokenSizeRecursive(d *decoder, maxSize int) error {
	t, _, val, indef := d.readHeadWithIndefiniteLengthFlag()

	switch t {
	case cborTypeByteString, cborTypeTextString:
		if !indef {
			if val > uint64(maxSize) {
				return &MaxTokenSizeError{cborType: t, size: int(val), limit: maxSize} //nolint:gosec
			}
			d.off += int(val) //nolint:gosec
			return nil
		}
		total := 0
		for !d.foundBreak() {
			ct, _, chunkLen := d.readHead()
			if ct != t {
				return &SyntaxError{"cbor: wrong element type " + ct.String() +
					" for indefinite-length " + t.String()}
			}
			total += int(chunkLen) //nolint:gosec
			if total > maxSize {
				return &MaxTokenSizeError{cborType: t, size: total, limit: maxSize}
			}
			d.off += int(chunkLen) //nolint:gosec
		}
		return nil

	case cborTypeArray:
		if indef {
			for !d.foundBreak() {
				if err := checkTokenSizeRecursive(d, maxSize); err != nil {
					return err
				}
			}
			return nil
		}
		for range int(val) { //nolint:gosec
			if err := checkTokenSizeRecursive(d, maxSize); err != nil {
				return err
			}
		}
		return nil

	case cborTypeMap:
		if indef {
			for !d.foundBreak() {
				if err := checkTokenSizeRecursive(d, maxSize); err != nil {
					return err
				}
			}
			return nil
		}
		for range int(val) * 2 { //nolint:gosec
			if err := checkTokenSizeRecursive(d, maxSize); err != nil {
				return err
			}
		}
		return nil

	case cborTypeTag:
		return checkTokenSizeRecursive(d, maxSize)

	default:
		return nil
	}
}

// peekKeyFlag reports whether the next item is a map key, without advancing any
// frame counter. When the item is the content of an open tag, the tag's slot in
// its parent decides, because a tagged map key is still a key.
func (tr *TokenReader) peekKeyFlag() bool {
	if n := len(tr.tags); n > 0 && tr.tags[n-1].frameDepth == len(tr.frames) {
		return tr.tags[n-1].isKey
	}
	if len(tr.frames) == 0 {
		return false
	}
	return tr.frames[len(tr.frames)-1].isKey
}

// finishItem books a now-complete scalar data item against its parent frame:
// it records the key flag on tok, advances the parent counters and toggles the
// key/value slot, and releases tags whose content was this item.
func (tr *TokenReader) finishItem(tok *Token) {
	tok.Key = tr.peekKeyFlag()
	tr.advanceParentFrame()
	tr.releaseCompletedTags()
}

// releaseCompletedTags pops tags whose content item has just completed, i.e.
// tags whose frame depth is no longer below the current frame depth.
func (tr *TokenReader) releaseCompletedTags() {
	for len(tr.tags) > 0 {
		last := tr.tags[len(tr.tags)-1]
		if len(tr.frames) > last.frameDepth {
			break // the content is a still-open container subtree
		}
		tr.tags = tr.tags[:len(tr.tags)-1]
		tr.depth--
	}
}

// advanceParentFrame consumes one item slot in the frame that directly contains
// the current item. Open frames always book their own items; tags are
// transparent and only matter when no frame is open, in which case the tagged
// item is booked against the frame (if any) that held the outermost tag. It
// enforces the indefinite-container element limits and toggles the key/value
// slot.
func (tr *TokenReader) advanceParentFrame() {
	frameIdx := len(tr.frames) - 1
	if frameIdx < 0 && len(tr.tags) > 0 {
		// No open frame: the item is tagged content at the top level or inside
		// another tag. Book it against the frame that held the outermost tag.
		frameIdx = tr.tags[0].frameDepth - 1
	}
	if frameIdx < 0 {
		return
	}
	top := &tr.frames[frameIdx]
	if top.remaining > 0 {
		top.remaining--
	}
	if top.remaining < 0 {
		// Indefinite-length container: enforce element limits as items complete.
		top.itemCount++
		if top.typ == cborTypeArray && top.itemCount > tr.dm.maxArrayElements {
			tr.fatal = true
			return
		}
		if top.typ == cborTypeMap && top.itemCount%2 == 0 &&
			top.itemCount/2 > tr.dm.maxMapPairs {
			tr.fatal = true
			return
		}
	}
	// Only maps alternate key/value slots; an array's items are never keys.
	if top.typ == cborTypeMap {
		top.isKey = !top.isKey
	}
}

// readContainerHead handles a definite- or indefinite-length array/map head.
func (tr *TokenReader) readContainerHead(t cborType, ai byte, val uint64) (Token, error) {
	indef := additionalInformation(ai).isIndefiniteLength()
	if indef && tr.dm.indefLength == IndefLengthForbidden {
		return tr.fail(&IndefiniteLengthError{t})
	}

	if !indef {
		// A length that doesn't fit in int cannot be satisfied on this platform.
		if uint64(int(val)) != val { //nolint:gosec
			return tr.fail(errors.New("cbor: " + t.String() + " length " +
				strconv.FormatUint(val, 10) + " is too large, it would cause integer overflow"))
		}
		if t == cborTypeArray && val > uint64(tr.dm.maxArrayElements) {
			return tr.fail(&MaxArrayElementsError{tr.dm.maxArrayElements})
		}
		if t == cborTypeMap && val > uint64(tr.dm.maxMapPairs) {
			return tr.fail(&MaxMapPairsError{tr.dm.maxMapPairs})
		}
	}

	tr.depth++
	if tr.depth > tr.dm.maxNestedLevels {
		return tr.fail(&MaxNestedLevelError{tr.dm.maxNestedLevels})
	}

	tok := Token{Length: int(val)} //nolint:gosec
	if t == cborTypeArray {
		tok.Type = TokenTypeArrayStart
	} else {
		tok.Type = TokenTypeMapStart
	}
	if indef {
		tok.Length = -1
	}

	// The start token reports the parent key/value slot, but the parent frame
	// is only advanced when this container closes (a container is one item).
	tok.Key = tr.peekKeyFlag()

	// This frame owns an independent slot: only maps alternate key/value, so a
	// non-map frame starts in the non-key slot.
	frame := tokenFrame{typ: t}
	if t == cborTypeMap {
		frame.isKey = true
	}
	if indef {
		frame.remaining = -1
	} else if t == cborTypeMap {
		frame.remaining = int(val) * 2 //nolint:gosec
	} else {
		frame.remaining = int(val) //nolint:gosec
	}
	tr.frames = append(tr.frames, frame)
	return tok, nil
}

// closeFrame emits the end token for the frame on top of the stack.
func (tr *TokenReader) closeFrame() (Token, error) {
	top := tr.frames[len(tr.frames)-1]
	tr.frames = tr.frames[:len(tr.frames)-1]
	tr.depth--

	var tok Token
	if top.typ == cborTypeArray {
		tok.Type = TokenTypeArrayEnd
	} else {
		tok.Type = TokenTypeMapEnd
	}
	// The completed container counts as one item of its parent: book it now.
	// End tokens themselves are never map keys.
	tok.Key = false
	tr.advanceParentFrame()
	tr.releaseCompletedTags()
	return tok, nil
}

// readDefiniteString reads a definite-length byte/text string payload.
func (tr *TokenReader) readDefiniteString(t cborType, length uint64, materialize bool) (Token, error) {
	if length > uint64(tr.dm.maxTokenSize) {
		return tr.fail(&MaxTokenSizeError{
			cborType: t,
			size:     int(length), //nolint:gosec
			limit:    tr.dm.maxTokenSize,
		})
	}
	n := int(length) //nolint:gosec
	if err := tr.ensurePayload(n); err != nil {
		return Token{}, err
	}

	tok := Token{}
	payload := tr.buf[tr.off : tr.off+n]
	switch t {
	case cborTypeByteString:
		if materialize {
			tok.Type = TokenTypeByteString
			tok.Bytes = append(make([]byte, 0, n), payload...)
		}
	case cborTypeTextString:
		if tr.dm.utf8 == UTF8RejectInvalid && !utf8.Valid(payload) {
			tr.off += n
			tr.bytesRead += n
			tr.advanceParentFrame()
			tr.releaseCompletedTags()
			return tr.fail(&SemanticError{"cbor: invalid UTF-8 string"})
		}
		if materialize {
			tok.Type = TokenTypeTextString
			tok.Text = string(payload)
		}
	}
	tr.off += n
	tr.bytesRead += n
	tr.finishItem(&tok)
	return tok, nil
}

// nextIndefStringChunk continues an open indefinite-length string until either
// the coalesced token can be delivered or an error occurs.
func (tr *TokenReader) nextIndefStringChunk(materialize bool) (Token, error) {
	st := tr.str
	for {
		b, err := tr.peekByte()
		if err != nil {
			return Token{}, err
		}
		if b == cborBreakFlag {
			tr.off++
			tr.bytesRead++
			tr.str = nil

			tok := Token{}
			if materialize {
				switch st.typ {
				case cborTypeByteString:
					tok.Type = TokenTypeByteString
					tok.Bytes = st.buf
				case cborTypeTextString:
					if tr.dm.utf8 == UTF8RejectInvalid && !utf8.Valid(st.buf) {
						tr.advanceParentFrame()
						tr.releaseCompletedTags()
						return tr.fail(&SemanticError{"cbor: invalid UTF-8 string"})
					}
					tok.Type = TokenTypeTextString
					tok.Text = string(st.buf)
				}
			}
			tr.finishItem(&tok)
			return tok, nil
		}

		// Every chunk must be a definite-length string of the same major type.
		ct, ai, val, err := tr.readHead()
		if err != nil {
			return Token{}, err
		}
		if ct != st.typ {
			return tr.fail(&SyntaxError{"cbor: wrong element type " + ct.String() +
				" for indefinite-length " + st.typ.String()})
		}
		if additionalInformation(ai).isIndefiniteLength() {
			return tr.fail(&SyntaxError{"cbor: indefinite-length " + st.typ.String() +
				" chunk is not definite-length"})
		}
		if val > uint64(tr.dm.maxTokenSize) ||
			uint64(st.size)+val > uint64(tr.dm.maxTokenSize) {
			return tr.fail(&MaxTokenSizeError{
				cborType: st.typ,
				size:     st.size + int(val), //nolint:gosec
				limit:    tr.dm.maxTokenSize,
			})
		}
		length := int(val) //nolint:gosec
		if err := tr.ensurePayload(length); err != nil {
			return Token{}, err
		}
		if materialize {
			st.buf = append(st.buf, tr.buf[tr.off:tr.off+length]...)
		}
		tr.off += length
		tr.bytesRead += length
		st.size += length
	}
}

// readPrimitive converts a major-type-7 head into a primitive token.
func (tr *TokenReader) readPrimitive(ai byte, val uint64) (Token, error) {
	var tok Token
	switch {
	case ai == additionalInformationAsFalse || ai == additionalInformationAsTrue:
		tok = Token{Type: TokenTypeBool, Bool: ai == additionalInformationAsTrue}

	case ai == additionalInformationAsNull:
		tok = Token{Type: TokenTypeNull}

	case ai == additionalInformationAsUndefined:
		tok = Token{Type: TokenTypeUndefined}

	case ai == additionalInformationAsFloat16:
		f := float64(float16.Frombits(uint16(val)).Float32()) //nolint:gosec
		if err := tr.acceptableFloat(f); err != nil {
			return tr.fail(err)
		}
		tok = Token{Type: TokenTypeFloat, Float: f}

	case ai == additionalInformationAsFloat32:
		f := float64(math.Float32frombits(uint32(val))) //nolint:gosec
		if err := tr.acceptableFloat(f); err != nil {
			return tr.fail(err)
		}
		tok = Token{Type: TokenTypeFloat, Float: f}

	case ai == additionalInformationAsFloat64:
		f := math.Float64frombits(val)
		if err := tr.acceptableFloat(f); err != nil {
			return tr.fail(err)
		}
		tok = Token{Type: TokenTypeFloat, Float: f}

	default:
		// ai <= 23 (other than 20..23) or ai == 24: a simple value.
		if tr.dm.simpleValues != nil && tr.dm.simpleValues.rejected[SimpleValue(val)] {
			return tr.fail(&UnacceptableDataItemError{
				CBORType: cborTypePrimitives.String(),
				Message:  "simple value " + strconv.FormatInt(int64(val), 10) + " is not recognized",
			})
		}
		tok = Token{Type: TokenTypeSimple, Simple: SimpleValue(val)} //nolint:gosec
	}

	tr.finishItem(&tok)
	return tok, nil
}

// acceptableFloat enforces the decoding mode's NaN and Inf restrictions.
func (tr *TokenReader) acceptableFloat(f float64) error {
	switch {
	case tr.dm.nan == NaNDecodeForbidden && math.IsNaN(f):
		return &UnacceptableDataItemError{
			CBORType: cborTypePrimitives.String(),
			Message:  "floating-point NaN",
		}
	case tr.dm.inf == InfDecodeForbidden && math.IsInf(f, 0):
		return &UnacceptableDataItemError{
			CBORType: cborTypePrimitives.String(),
			Message:  "floating-point infinity",
		}
	}
	return nil
}

// readHead parses one CBOR head, refilling the buffer as needed. It returns
// io.ErrUnexpectedEOF when the stream ends inside a head, and marks the reader
// fatal on syntax errors.
func (tr *TokenReader) readHead() (t cborType, ai byte, val uint64, err error) {
	for {
		t, ai, val, err = tr.parseHeadBuffered()
		if err == nil {
			return t, ai, val, nil
		}
		if err != io.ErrUnexpectedEOF {
			tr.fatal = true
			return 0, 0, 0, err
		}
		if refillErr := tr.fill(); refillErr != nil {
			if refillErr == io.EOF {
				return 0, 0, 0, io.ErrUnexpectedEOF
			}
			return 0, 0, 0, refillErr
		}
	}
}

// parseHeadBuffered parses one head from the currently buffered bytes. It does
// not apply the decoding mode's NaN/Inf or simple-value restrictions, which are
// handled by the caller's token conversion.
func (tr *TokenReader) parseHeadBuffered() (t cborType, ai byte, val uint64, err error) {
	dataLen := len(tr.buf) - tr.off
	if dataLen == 0 {
		return 0, 0, 0, io.ErrUnexpectedEOF
	}

	raw := tr.buf[tr.off]
	t, ai = parseInitialByte(raw)
	val = uint64(ai)
	tr.off++
	tr.bytesRead++
	dataLen--

	if ai <= maxAdditionalInformationWithoutArgument {
		return t, ai, val, nil
	}

	if ai == additionalInformationWith1ByteArgument {
		const argumentSize = 1
		if dataLen < argumentSize {
			return 0, 0, 0, io.ErrUnexpectedEOF
		}
		val = uint64(tr.buf[tr.off])
		tr.off += argumentSize
		tr.bytesRead += argumentSize
		if t == cborTypePrimitives && val < 32 {
			return 0, 0, 0, &SyntaxError{"cbor: invalid simple value " +
				strconv.Itoa(int(val)) + " for type " + t.String()}
		}
		return t, ai, val, nil
	}

	if ai == additionalInformationWith2ByteArgument {
		const argumentSize = 2
		if dataLen < argumentSize {
			return 0, 0, 0, io.ErrUnexpectedEOF
		}
		val = uint64(binary.BigEndian.Uint16(tr.buf[tr.off : tr.off+argumentSize]))
		tr.off += argumentSize
		tr.bytesRead += argumentSize
		return t, ai, val, nil
	}

	if ai == additionalInformationWith4ByteArgument {
		const argumentSize = 4
		if dataLen < argumentSize {
			return 0, 0, 0, io.ErrUnexpectedEOF
		}
		val = uint64(binary.BigEndian.Uint32(tr.buf[tr.off : tr.off+argumentSize]))
		tr.off += argumentSize
		tr.bytesRead += argumentSize
		return t, ai, val, nil
	}

	if ai == additionalInformationWith8ByteArgument {
		const argumentSize = 8
		if dataLen < argumentSize {
			return 0, 0, 0, io.ErrUnexpectedEOF
		}
		val = binary.BigEndian.Uint64(tr.buf[tr.off : tr.off+argumentSize])
		tr.off += argumentSize
		tr.bytesRead += argumentSize
		return t, ai, val, nil
	}

	if additionalInformation(ai).isIndefiniteLength() {
		switch t {
		case cborTypePositiveInt, cborTypeNegativeInt, cborTypeTag:
			return 0, 0, 0, &SyntaxError{"cbor: invalid additional information " +
				strconv.Itoa(int(ai)) + " for type " + t.String()}
		case cborTypePrimitives: // 0xff (break code) is handled by next() before readHead().
			return 0, 0, 0, &SyntaxError{"cbor: unexpected \"break\" code"}
		}
		return t, ai, val, nil
	}

	// ai == 28, 29, 30
	return 0, 0, 0, &SyntaxError{"cbor: invalid additional information " +
		strconv.Itoa(int(ai)) + " for type " + t.String()}
}

// peekByte returns the next buffered byte without consuming it, refilling the
// buffer as needed.
func (tr *TokenReader) peekByte() (byte, error) {
	if tr.off >= len(tr.buf) {
		if err := tr.fill(); err != nil {
			return 0, err
		}
	}
	return tr.buf[tr.off], nil
}

// ensurePayload guarantees that at least n unread payload bytes are buffered.
func (tr *TokenReader) ensurePayload(n int) error {
	for len(tr.buf)-tr.off < n {
		if err := tr.fill(); err != nil {
			if err == io.EOF {
				return io.ErrUnexpectedEOF
			}
			return err
		}
	}
	return nil
}

// fill reads more data from the underlying reader into buf, compacting
// already-consumed bytes first. A read returning (0, nil) is retried.
func (tr *TokenReader) fill() error {
	const minRead = 512
	if cap(tr.buf)-len(tr.buf)+tr.off < minRead {
		oldUnread := tr.buf[tr.off:]
		newBuf := make([]byte, len(oldUnread), 2*cap(tr.buf)+minRead)
		copy(newBuf, oldUnread)
		tr.buf = newBuf
		tr.off = 0
	} else if tr.off > 0 {
		n := copy(tr.buf, tr.buf[tr.off:])
		tr.buf = tr.buf[:n]
		tr.off = 0
	}

	for {
		n, err := tr.r.Read(tr.buf[len(tr.buf):cap(tr.buf)])
		tr.buf = tr.buf[:len(tr.buf)+n]
		if n > 0 {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// fail marks the reader fatal and returns err.
func (tr *TokenReader) fail(err error) (Token, error) {
	tr.fatal = true
	return Token{}, err
}
