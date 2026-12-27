package realm

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sync/atomic"
	"time"
	"unsafe"
)

// Kind identifies the type of a decoded cell value.
type Kind uint8

const (
	KindNull Kind = iota
	KindInt
	KindBool
	KindFloat
	KindString
	KindLink      // I holds the Realm ObjKey in the linked table
	KindTimestamp // I holds Unix seconds, Nanos holds nanoseconds
	KindUUID      // S holds 32 lowercase hex digits
	KindList      // List holds the elements
)

// Value is a decoded Realm cell.
type Value struct {
	Kind  Kind
	I     int64
	Nanos int32
	F     float64
	S     string
	B     bool
	List  []Value
}

func nullValue() Value { return Value{Kind: KindNull} }

func (v Value) IsNull() bool { return v.Kind == KindNull }

func (v Value) String() (string, bool) {
	if v.Kind == KindString || v.Kind == KindUUID {
		return v.S, true
	}
	return "", false
}

func (v Value) Int() (int64, bool) {
	if v.Kind == KindInt {
		return v.I, true
	}
	return 0, false
}

func (v Value) Bool() (bool, bool) {
	if v.Kind == KindBool {
		return v.B, true
	}
	return false, false
}

func (v Value) Float() (float64, bool) {
	if v.Kind == KindFloat {
		return v.F, true
	}
	return 0, false
}

func (v Value) Link() (uint64, bool) {
	if v.Kind == KindLink {
		return uint64(v.I), true
	}
	return 0, false
}

func (v Value) Timestamp() (time.Time, bool) {
	if v.Kind == KindTimestamp {
		return time.Unix(v.I, int64(v.Nanos)).UTC(), true
	}
	return time.Time{}, false
}

// decodeColumn decodes one column's cluster slot for the given number of rows.
// It returns (nil, nil) when slotRef == 0 or rows == 0 so callers treat missing
// or empty slots as all-null without eager allocations.
func decodeColumn(data []byte, slotRef uint64, col Column, rows int) ([]Value, error) {
	var budget atomic.Int64
	budget.Store(int64(defaultListBudget(len(data))))
	return decodeColumnBudgetB(data, slotRef, col, rows, &budget, newParseBudget(len(data)))
}

func decodeColumnBudget(data []byte, slotRef uint64, col Column, rows int, sharedBudget *atomic.Int64) ([]Value, error) {
	return decodeColumnBudgetB(data, slotRef, col, rows, sharedBudget, nil)
}

func decodeColumnBudgetB(data []byte, slotRef uint64, col Column, rows int, sharedBudget *atomic.Int64, b *parseBudget) ([]Value, error) {
	if slotRef == 0 || rows == 0 {
		return nil, nil
	}
	if b == nil {
		b = newParseBudget(len(data))
	}
	if err := b.takeSliceBytes(uint64(rows) * uint64(unsafe.Sizeof(Value{}))); err != nil {
		return nil, fmt.Errorf("column %q: %w", col.Name, err)
	}
	out := make([]Value, rows)
	for i := range out {
		out[i] = nullValue()
	}
	nullable := col.Attr&AttrNullable != 0
	var err error
	switch {
	case col.Attr&AttrDictionary != 0:
		err = errors.New("unsupported dictionary column")
	case col.Attr&AttrSet != 0:
		err = errors.New("unsupported set column")
	case col.Attr&AttrList != 0:
		// v24 collection links are TypeLink columns carrying AttrList; there is
		// no separate LinkList column type (wire value 13 is unassigned).
		err = decodeListColumnB(data, slotRef, col, out, sharedBudget, b)
	case col.Type == TypeInt || col.Type == TypeBool || col.Type == TypeFloat ||
		col.Type == TypeDouble || col.Type == TypeLink:
		err = decodeScalarColumnB(data, slotRef, col.Type, nullable, out, b)
	case col.Type == TypeString || col.Type == TypeBinary:
		err = decodeStringColumnB(data, slotRef, nullable, col.Type == TypeBinary, out, b)
	case col.Type == TypeTimestamp:
		err = decodeTimestampColumnB(data, slotRef, out, b)
	case col.Type == TypeUUID:
		err = decodeUUIDColumnB(data, slotRef, out, b)
	case col.Type == typeMixed:
		err = errors.New("unsupported column type Mixed")
	case col.Type == typeDecimal:
		err = errors.New("unsupported column type Decimal")
	case col.Type == TypeBackLink:
		err = errors.New("unsupported column type BackLink")
	case col.Type == typeObjectID:
		err = errors.New("unsupported column type ObjectId")
	case col.Type == typeTypedLink:
		err = errors.New("unsupported column type TypedLink")
	default:
		err = fmt.Errorf("unsupported column type %s", col.Type)
	}
	if err != nil {
		return nil, fmt.Errorf("column %q (slot %#x): %w", col.Name, slotRef, err)
	}
	return out, nil
}

// collectLeafRefs returns leaf node refs in order from a leaf or B+ tree inner node.
func collectLeafRefs(data []byte, ref uint64, depth int) ([]uint64, error) {
	return collectLeafRefsB(data, ref, depth, nil)
}

func collectLeafRefsB(data []byte, ref uint64, depth int, b *parseBudget) ([]uint64, error) {
	maxLeaves := len(data) / nodeHeaderSize
	if maxLeaves < 1 {
		maxLeaves = 1
	}
	visited := make(map[uint64]struct{})
	var leaves []uint64
	if b == nil {
		b = newParseBudget(len(data))
	}
	if err := collectLeafRefsWalkB(data, ref, depth, visited, &leaves, maxLeaves, b); err != nil {
		return nil, err
	}
	return leaves, nil
}

func collectLeafRefsWalkB(data []byte, ref uint64, depth int, visited map[uint64]struct{}, leaves *[]uint64, maxLeaves int, b *parseBudget) error {
	if ref == 0 {
		return errors.New("null node reference")
	}
	if depth > 24 {
		return fmt.Errorf("node nesting too deep at %#x", ref)
	}
	if _, seen := visited[ref]; seen {
		return fmt.Errorf("duplicate node reference at %#x", ref)
	}
	visited[ref] = struct{}{}
	if err := b.takeSliceBytes(nodeHeaderSize + 64); err != nil {
		return err
	}
	h, _, err := nodeAt(data, ref)
	if err != nil {
		return err
	}
	if !h.inner {
		if len(*leaves) >= maxLeaves {
			return fmt.Errorf("leaf count exceeds limit %d", maxLeaves)
		}
		*leaves = append(*leaves, ref)
		return nil
	}
	elems, err := readNodeElemsB(data, ref, true, b)
	if err != nil {
		return err
	}
	// BPlusTreeInner on-disk layout (realm-core v14 bplustree.cpp):
	//   elems[0]    = m_offsets ref (even, non-compact) or tagged
	//                 elems_per_child (odd, compact) -- metadata, NOT a child;
	//   elems[1..N] = N child refs (N = Array::size() - 2 = get_node_size());
	//   elems[N+1]  = tagged total tree size (odd) -- metadata, NOT a child.
	// An inner node always has at least one child: meta + child + tree size.
	if len(elems) < 3 {
		return fmt.Errorf("malformed BPlusTree inner node at %#x: %d elements (need meta, child, tree size)", ref, len(elems))
	}
	for i := 1; i < len(elems)-1; i++ {
		child := elems[i]
		if child == 0 {
			continue
		}
		if err := collectLeafRefsWalkB(data, child, depth+1, visited, leaves, maxLeaves, b); err != nil {
			return err
		}
	}
	return nil
}

func decodeScalarColumn(data []byte, ref uint64, typ ColumnType, nullable bool, out []Value) error {
	return decodeScalarColumnB(data, ref, typ, nullable, out, nil)
}

func decodeScalarColumnB(data []byte, ref uint64, typ ColumnType, nullable bool, out []Value, b *parseBudget) error {
	if b == nil {
		b = newParseBudget(len(data))
	}
	leaves, err := collectLeafRefsB(data, ref, 0, b)
	if err != nil {
		return err
	}
	idx := 0
	for _, leaf := range leaves {
		if idx >= len(out) {
			break
		}
		h, payload, err := nodeAt(data, leaf)
		if err != nil {
			return err
		}
		var n uint64
		switch h.wtype {
		case wtypeBits:
			if h.width == 0 && uint64(h.size) > uint64(len(data)) {
				return fmt.Errorf("zero-width bit array size %d exceeds file size %d at %#x", h.size, len(data), leaf)
			}
			n = uint64(h.size)
		case wtypeMultiply:
			if h.width == 0 {
				if h.size > 0 {
					return fmt.Errorf("zero multiply width at %#x", leaf)
				}
				continue
			}
			n = uint64(h.size)
		default:
			return fmt.Errorf("unsupported scalar leaf wtype %d at %#x", h.wtype, leaf)
		}
		start := uint64(0)
		sentinel := uint64(0)
		isBool := typ == TypeBool
		// ArrayKey (nullable link) stores objKey = rowIndex + 1 with 0 for null;
		// ArrayFloatNull/ArrayDoubleNull store null inline as a quiet NaN bit
		// pattern; ArrayBoolNull stores null inline as value 3. None of these
		// have a leading null sentinel unlike ArrayIntNull.
		linkKey := nullable && typ == TypeLink
		floatNull := nullable && (typ == TypeFloat || typ == TypeDouble)
		if nullable && !linkKey && !floatNull && !isBool && n > 0 {
			// ArrayIntNull keeps the null sentinel at element 0. ArrayBoolNull
			// has no sentinel: its packed 2-bit values are 0/1/3 with 3 = null.
			sentinel, err = readElemInt(payload, h, 0)
			if err != nil {
				return err
			}
			start = 1
		}
		bits := elementBits(h)
		for i := start; i < n && idx < len(out); i++ {
			v, err := readElemInt(payload, h, i)
			if err != nil {
				return err
			}
			if linkKey {
				if v == 0 {
					out[idx] = nullValue()
				} else {
					out[idx] = Value{Kind: KindLink, I: int64(v - 1)}
				}
			} else if floatNull {
				sv := scalarFromUint(v, typ, bits)
				if math.IsNaN(sv.F) {
					out[idx] = nullValue()
				} else {
					out[idx] = sv
				}
			} else if isBool {
				// ArrayBoolNull: inline 2-bit null marker 3, no leading sentinel.
				if nullable && v == boolNullValue {
					out[idx] = nullValue()
				} else {
					out[idx] = Value{Kind: KindBool, B: v != 0}
				}
			} else if nullable && v == sentinel {
				out[idx] = nullValue()
			} else {
				out[idx] = scalarFromUint(v, typ, bits)
			}
			idx++
		}
	}
	if idx < len(out) {
		return fmt.Errorf("scalar column truncated: got %d values, need %d", idx, len(out))
	}
	return nil
}

func readElemInt(payload []byte, h nodeHeader, i uint64) (uint64, error) {
	switch h.wtype {
	case wtypeBits:
		return readBitsElem(payload, i, h.width)
	case wtypeMultiply:
		return multiplyElemUint(payload, i, h.width)
	default:
		return 0, fmt.Errorf("unsupported wtype %d for integer element", h.wtype)
	}
}

func scalarFromUint(v uint64, typ ColumnType, bits uint8) Value {
	switch typ {
	case TypeBool:
		return Value{Kind: KindBool, B: v != 0}
	case TypeFloat:
		return Value{Kind: KindFloat, F: float64(math.Float32frombits(uint32(v)))}
	case TypeDouble:
		return Value{Kind: KindFloat, F: math.Float64frombits(v)}
	case TypeLink:
		return Value{Kind: KindLink, I: signedFromUint(v, bits)}
	case TypeInt:
		return Value{Kind: KindInt, I: signedFromUint(v, bits)}
	default:
		return Value{Kind: KindInt, I: signedFromUint(v, bits)}
	}
}

func elementBits(h nodeHeader) uint8 {
	if h.wtype == wtypeMultiply {
		if h.width >= 8 {
			return 64
		}
		return h.width * 8
	}
	return h.width
}

// realm-core Array::get sign-extends values narrower than 64 bits.
func signedFromUint(v uint64, bits uint8) int64 {
	switch bits {
	case 8:
		return int64(int8(v))
	case 16:
		return int64(int16(v))
	case 32:
		return int64(int32(v))
	default:
		return int64(v)
	}
}

// decodeTimestampColumn reads ArrayTimestamp (leaf or B+ tree): each leaf is
// a 2-ref array [seconds, nanoseconds]. Seconds is an ArrayIntNull (null
// sentinel at element 0), nanoseconds an ArrayInteger.
func decodeTimestampColumn(data []byte, ref uint64, out []Value) error {
	return decodeTimestampColumnB(data, ref, out, nil)
}

func decodeTimestampColumnB(data []byte, ref uint64, out []Value, b *parseBudget) error {
	if b == nil {
		b = newParseBudget(len(data))
	}
	leaves, err := collectLeafRefsB(data, ref, 0, b)
	if err != nil {
		return err
	}
	idx := 0
	for _, leaf := range leaves {
		if idx >= len(out) {
			break
		}
		written, err := decodeTimestampLeafB(data, leaf, out[idx:], b)
		if err != nil {
			return err
		}
		idx += written
	}
	if idx < len(out) {
		return fmt.Errorf("timestamp column truncated: got %d values, need %d", idx, len(out))
	}
	return nil
}

func decodeTimestampLeaf(data []byte, leaf uint64, out []Value) (int, error) {
	return decodeTimestampLeafB(data, leaf, out, nil)
}

func decodeTimestampLeafB(data []byte, leaf uint64, out []Value, b *parseBudget) (int, error) {
	if b == nil {
		b = newParseBudget(len(data))
	}
	refs, err := readArrayB(data, leaf, b)
	if err != nil {
		return 0, err
	}
	if len(refs) < 2 {
		return 0, fmt.Errorf("timestamp column needs 2 refs, got %d", len(refs))
	}
	var secLimit, nanoLimit uint64
	if len(out) > 0 {
		secLimit = uint64(len(out)) + 1
		nanoLimit = uint64(len(out))
	} else {
		return 0, nil
	}
	secs, err := readArrayPrefixB(data, refs[0], secLimit, false, b)
	if err != nil {
		return 0, fmt.Errorf("timestamp seconds: %w", err)
	}
	nanos, err := readArrayPrefixB(data, refs[1], nanoLimit, false, b)
	if err != nil {
		return 0, fmt.Errorf("timestamp nanoseconds: %w", err)
	}
	sentinel := uint64(0)
	start := 0
	if len(secs) > 0 {
		sentinel = secs[0]
		start = 1
	}
	secBits := uint8(64)
	if sh, err := nodeHeaderAt(data, refs[0]); err != nil {
		return 0, fmt.Errorf("timestamp seconds header: %w", err)
	} else {
		secBits = elementBits(sh)
	}
	nanoBits := uint8(64)
	if nh, err := nodeHeaderAt(data, refs[1]); err != nil {
		return 0, fmt.Errorf("timestamp nanoseconds header: %w", err)
	} else {
		nanoBits = elementBits(nh)
	}
	avail := 0
	if len(secs) > start {
		avail = len(secs) - start
	}
	n := avail
	if n > len(out) {
		n = len(out)
	}
	for i := 0; i < n; i++ {
		si := start + i
		if secs[si] == sentinel {
			out[i] = nullValue()
			continue
		}
		var ns int32
		if i < len(nanos) {
			ns = int32(signedFromUint(nanos[i], nanoBits))
		}
		out[i] = Value{Kind: KindTimestamp, I: signedFromUint(secs[si], secBits), Nanos: ns}
	}
	return n, nil
}

const (
	uuidElementSize = 16
	uuidBlockSlots  = 8
	// uuidBlockSize is one full ArrayFixedBytes block: 1 null-bitmap byte
	// followed by 8 x 16 byte UUID slots (realm-core array_fixed_bytes.hpp,
	// s_block_size = s_width*8 + 1 = 129). The final block may be shorter.
	uuidBlockSize = uuidElementSize*uuidBlockSlots + 1
	// boolNullValue is ArrayBoolNull's inline null marker (array_bool.hpp).
	boolNullValue uint64 = 3
)

// listElemBudget tracks the remaining collection-element budget for a list decode.
// When shared is non-nil, each element is deducted atomically from the
// file-wide counter as it is reserved so concurrent column decodes cannot
// temporarily overspend the budget. Otherwise remaining is a local cap used by
// standalone helper calls.
type listElemBudget struct {
	remaining int
	shared    *atomic.Int64
}

func (b *listElemBudget) available() int {
	if b.shared != nil {
		n := b.shared.Load()
		if n < 0 {
			return 0
		}
		return int(n)
	}
	if b.remaining < 0 {
		return 0
	}
	return b.remaining
}

func (b *listElemBudget) take(n int) error {
	if n <= 0 {
		return nil
	}
	if b.shared != nil {
		for {
			cur := b.shared.Load()
			if cur < int64(n) {
				return errors.New("list element budget exceeded")
			}
			if b.shared.CompareAndSwap(cur, cur-int64(n)) {
				return nil
			}
		}
	}
	if n > b.remaining {
		return errors.New("list element budget exceeded")
	}
	b.remaining -= n
	return nil
}

// parseUUIDLeafPayload decodes one ArrayFixedBytes<UUID,16> / ArrayUUIDNull
// leaf payload. Elements are grouped into blocks of up to 8: each block starts
// with a null bitmap byte (bit j marks slot j null) followed by the fixed 16-byte
// slots. A full block is 129 bytes; the final block holds only the present
// slots. Null slots still occupy their 16 data bytes but decode to KindNull.
func parseUUIDLeafPayload(payload []byte, leaf uint64) ([]Value, error) {
	return parseUUIDLeafPayloadB(payload, leaf, nil, nil)
}

func parseUUIDLeafPayloadB(payload []byte, leaf uint64, lb *listElemBudget, strBudget *parseBudget) ([]Value, error) {
	// Reject before allocating when even the most compact packing (8 UUIDs per
	// 129-byte block) would exceed the remaining element budget.
	if lb != nil && uint64(len(payload)) > uint64(lb.available())*uint64(uuidBlockSize) {
		return nil, errors.New("list element budget exceeded")
	}
	var vals []Value
	pos := 0
	for pos < len(payload) {
		blockStart := pos
		bitmap := payload[pos]
		remaining := len(payload) - pos
		var k int
		if remaining >= uuidBlockSize {
			k = uuidBlockSlots
		} else {
			// Final partial block: 1 bitmap byte + k*16 data bytes.
			if remaining < 1+uuidElementSize {
				return nil, fmt.Errorf("UUID leaf at %#x: truncated block at offset %d (%d bytes left)", leaf, pos, remaining)
			}
			dataBytes := remaining - 1
			if dataBytes%uuidElementSize != 0 {
				return nil, fmt.Errorf("UUID leaf at %#x: misaligned block data at offset %d (%d data bytes)", leaf, pos, dataBytes)
			}
			k = dataBytes / uuidElementSize
			if k < 1 || k > uuidBlockSlots {
				return nil, fmt.Errorf("UUID leaf at %#x: invalid block element count %d", leaf, k)
			}
		}
		if lb != nil {
			if err := lb.take(k); err != nil {
				return nil, err
			}
		}
		for j := 0; j < k; j++ {
			isNull := bitmap&(1<<uint(j)) != 0
			dataOff := blockStart + 1 + j*uuidElementSize
			if dataOff+uuidElementSize > len(payload) {
				return nil, fmt.Errorf("UUID leaf at %#x: element %d data out of bounds", leaf, len(vals)+j)
			}
			raw := payload[dataOff : dataOff+uuidElementSize]
			if isNull {
				vals = append(vals, nullValue())
			} else {
				if strBudget != nil {
					if err := strBudget.takeStrBytes(32, maxStrBudgetBytes); err != nil {
						return nil, err
					}
				}
				vals = append(vals, Value{Kind: KindUUID, S: hex.EncodeToString(raw)})
			}
		}
		pos += 1 + k*uuidElementSize
	}
	return vals, nil
}

// uuidLeafNode validates the common ArrayFixedBytes leaf header and returns its
// payload. Empty leaves (width 0, size 0) are accepted as zero elements.
func uuidLeafPayload(data []byte, leaf uint64) (nodeHeader, []byte, error) {
	h, payload, err := nodeAt(data, leaf)
	if err != nil {
		return h, nil, err
	}
	if h.inner {
		return h, nil, fmt.Errorf("UUID leaf at %#x is an inner node", leaf)
	}
	if h.wtype != wtypeMultiply {
		return h, nil, fmt.Errorf("UUID leaf at %#x has unexpected wtype=%d (want %d)", leaf, h.wtype, wtypeMultiply)
	}
	if len(payload) == 0 {
		return h, payload, nil
	}
	if h.width != 1 {
		return h, nil, fmt.Errorf("UUID leaf at %#x has unexpected multiply width=%d (want 1)", leaf, h.width)
	}
	return h, payload, nil
}

// decodeUUIDColumn reads an ArrayUUID/ArrayUUIDNull column (leaf or B+ tree) in
// the real ArrayFixedBytes block layout.
func decodeUUIDColumn(data []byte, ref uint64, out []Value) error {
	return decodeUUIDColumnB(data, ref, out, nil)
}

func decodeUUIDColumnB(data []byte, ref uint64, out []Value, b *parseBudget) error {
	if b == nil {
		b = newParseBudget(len(data))
	}
	leaves, err := collectLeafRefsB(data, ref, 0, b)
	if err != nil {
		return err
	}
	idx := 0
	for _, leaf := range leaves {
		if idx >= len(out) {
			break
		}
		_, payload, err := uuidLeafPayload(data, leaf)
		if err != nil {
			return err
		}
		if len(payload) == 0 {
			continue
		}
		vals, err := parseUUIDLeafPayloadB(payload, leaf, nil, b)
		if err != nil {
			return err
		}
		for _, v := range vals {
			if idx >= len(out) {
				break
			}
			out[idx] = v
			idx++
		}
	}
	if idx < len(out) {
		return fmt.Errorf("UUID column truncated: got %d values, need %d", idx, len(out))
	}
	return nil
}

func decodeStringColumn(data []byte, ref uint64, nullable, isBinary bool, out []Value) error {
	return decodeStringColumnB(data, ref, nullable, isBinary, out, nil)
}

func decodeStringColumnB(data []byte, ref uint64, nullable, isBinary bool, out []Value, b *parseBudget) error {
	if b == nil {
		b = newParseBudget(len(data))
	}
	leaves, err := collectLeafRefsB(data, ref, 0, b)
	if err != nil {
		return err
	}
	idx := 0
	for _, leaf := range leaves {
		if idx >= len(out) {
			break
		}
		vals, err := readStringLeafModeLimitB(data, leaf, nullable, isBinary, len(out)-idx, false, b)
		if err != nil {
			return err
		}
		for _, v := range vals {
			if idx >= len(out) {
				break
			}
			out[idx] = v
			idx++
		}
	}
	if idx < len(out) {
		return fmt.Errorf("string column truncated: got %d values, need %d", idx, len(out))
	}
	return nil
}

func readStringLeaf(data []byte, ref uint64, nullable bool) ([]Value, error) {
	return readStringLeafMode(data, ref, nullable, false)
}

func readStringLeafMode(data []byte, ref uint64, nullable, isBinary bool) ([]Value, error) {
	return readStringLeafModeLimit(data, ref, nullable, isBinary, 0, false)
}

func readStringLeafModeLimit(data []byte, ref uint64, nullable, isBinary bool, limit int, strict bool) ([]Value, error) {
	return readStringLeafModeLimitB(data, ref, nullable, isBinary, limit, strict, nil)
}

func readStringLeafModeLimitB(data []byte, ref uint64, nullable, isBinary bool, limit int, strict bool, b *parseBudget) ([]Value, error) {
	if b == nil {
		b = newParseBudget(len(data))
	}
	if ref == 0 {
		return nil, nil
	}
	h, payload, err := nodeAt(data, ref)
	if err != nil {
		return nil, err
	}
	switch h.wtype {
	case wtypeMultiply:
		// Inline short strings: fixed-width slots with tail-byte length encoding.
		count := uint64(h.size)
		if limit > 0 {
			if strict && count > uint64(limit) {
				return nil, errors.New("list element budget exceeded")
			}
			if count > uint64(limit) {
				count = uint64(limit)
			}
		}
		if h.width == 0 {
			// ArrayStringShort encodes all-NULL (nullable) or all-empty
			// (non-nullable) leaves as width=0 with size = element count.
			if err := b.takeSliceBytes(count * uint64(unsafe.Sizeof(Value{}))); err != nil {
				return nil, err
			}
			vals := make([]Value, count)
			if nullable {
				for i := range vals {
					vals[i] = nullValue()
				}
			} else {
				for i := range vals {
					vals[i] = Value{Kind: KindString, S: ""}
				}
			}
			return vals, nil
		}
		if err := b.takeSliceBytes(count * uint64(unsafe.Sizeof(Value{}))); err != nil {
			return nil, err
		}
		vals := make([]Value, 0, int(count))
		for i := uint64(0); i < count; i++ {
			slot, err := readMultiplyElem(payload, i, h.width)
			if err != nil {
				return nil, err
			}
			s, isNull, err := decodeShortString(slot, nullable)
			if err != nil {
				return nil, fmt.Errorf("short string at %#x[%d]: %w", ref, i, err)
			}
			if isNull {
				vals = append(vals, nullValue())
			} else {
				vals = append(vals, Value{Kind: KindString, S: s})
			}
		}
		return vals, nil
	case wtypeIgnore:
		if strict && limit > 0 && limit < 1 {
			return nil, errors.New("list element budget exceeded")
		}
		key := strRefKey{ref: ref, nullable: nullable, isBinary: isBinary}
		if cached, ok := b.cachedString(key); ok {
			if err := b.takeSliceBytes(uint64(unsafe.Sizeof(Value{}))); err != nil {
				return nil, err
			}
			return []Value{cached}, nil
		}
		raw := payload
		if !isBinary {
			raw = trimNUL(raw)
		}
		if err := b.takeStrBytes(uint64(len(raw)), int64(uint64(len(data))*4)); err != nil {
			return nil, fmt.Errorf("string leaf at %#x: %w", ref, err)
		}
		v := Value{Kind: KindString, S: string(raw)}
		b.storeString(key, v)
		if err := b.takeSliceBytes(uint64(unsafe.Sizeof(Value{}))); err != nil {
			return nil, err
		}
		return []Value{v}, nil
	case wtypeBits:
		// Compact string leaf is always a 2- or 3-ref array; read it fully only
		// when small, otherwise bound by limit before allocating.
		var refs []uint64
		if h.size == 2 || h.size == 3 {
			refs, err = readArrayB(data, ref, b)
			if err != nil {
				return nil, err
			}
			if isCompactStringRefs(data, refs) {
				return readCompactStringsModeLimitB(data, refs, nullable, isBinary, limit, strict, b)
			}
		} else {
			refs, err = readArrayPrefixB(data, ref, uint64(limit), strict, b)
			if err != nil {
				if errors.Is(err, errArrayLimitExceeded) {
					return nil, errArrayLimitExceeded
				}
				return nil, err
			}
		}
		if limit > 0 && len(refs) > limit {
			if strict {
				return nil, errors.New("list element budget exceeded")
			}
			refs = refs[:limit]
		}
		// Per-row refs to raw string nodes (wtypeIgnore or wtypeMultiply).
		// Cache repeated refs across leaves and charge newly copied string
		// bytes against the shared budget so shared refs across many leaves
		// cannot amplify into excessive memory allocations.
		if err := b.takeSliceBytes(uint64(len(refs)) * uint64(unsafe.Sizeof(Value{}))); err != nil {
			return nil, err
		}
		vals := make([]Value, 0, len(refs))
		for _, sr := range refs {
			if sr == 0 {
				vals = append(vals, nullValue())
				continue
			}
			key := strRefKey{ref: sr, nullable: nullable, isBinary: isBinary}
			if cached, ok := b.cachedString(key); ok {
				vals = append(vals, cached)
				continue
			}
			sh, sp, err := nodeAt(data, sr)
			if err != nil {
				return nil, err
			}
			var v Value
			switch sh.wtype {
			case wtypeIgnore:
				raw := sp
				if !isBinary {
					raw = trimNUL(raw)
				}
				if err := b.takeStrBytes(uint64(len(raw)), int64(uint64(len(data))*4)); err != nil {
					return nil, fmt.Errorf("string leaf at %#x: %w", ref, err)
				}
				v = Value{Kind: KindString, S: string(raw)}
			case wtypeMultiply:
				if sh.size != 1 {
					return nil, fmt.Errorf("per-row string ref at %#x has size %d, want 1", sr, sh.size)
				}
				s, isNull, err := decodeShortString(sp, nullable)
				if err != nil {
					return nil, err
				}
				if isNull {
					v = nullValue()
				} else {
					if err := b.takeStrBytes(uint64(len(s)), int64(uint64(len(data))*4)); err != nil {
						return nil, fmt.Errorf("string leaf at %#x: %w", ref, err)
					}
					v = Value{Kind: KindString, S: s}
				}
			default:
				return nil, fmt.Errorf("unexpected string ref node wtype %d at %#x", sh.wtype, sr)
			}
			b.storeString(key, v)
			vals = append(vals, v)
		}
		return vals, nil
	default:
		return nil, fmt.Errorf("unsupported string leaf wtype %d at %#x", h.wtype, ref)
	}
}

func isValidBitsWidth(w uint8) bool {
	switch w {
	case 0, 1, 2, 4, 8, 16, 32, 64:
		return true
	default:
		return false
	}
}

func isCompactStringRefs(data []byte, refs []uint64) bool {
	if len(refs) != 2 && len(refs) != 3 {
		return false
	}
	offHdr, err := nodeHeaderAt(data, refs[0])
	if err != nil || offHdr.inner || offHdr.wtype != wtypeBits || !isValidBitsWidth(offHdr.width) {
		return false
	}
	blobHdr, err := nodeHeaderAt(data, refs[1])
	if err != nil || blobHdr.inner || blobHdr.wtype != wtypeIgnore {
		return false
	}
	if len(refs) == 3 {
		nullHdr, err := nodeHeaderAt(data, refs[2])
		if err != nil || nullHdr.inner || nullHdr.wtype != wtypeBits || (nullHdr.width != 0 && nullHdr.width != 1) {
			return false
		}
	}
	return true
}

func nodeHeaderAt(data []byte, off uint64) (nodeHeader, error) {
	if off < fileHeaderSize || off&7 != 0 {
		return nodeHeader{}, fmt.Errorf("node at %#x: invalid offset (must be >= %d and 8-byte aligned)", off, fileHeaderSize)
	}
	b, err := slice(data, off, nodeHeaderSize)
	if err != nil {
		return nodeHeader{}, err
	}
	return parseNodeHeader(b)
}

func readCompactStrings(data []byte, refs []uint64, nullable bool) ([]Value, error) {
	return readCompactStringsMode(data, refs, nullable, false)
}

func readCompactStringsMode(data []byte, refs []uint64, nullable, isBinary bool) ([]Value, error) {
	return readCompactStringsModeLimit(data, refs, nullable, isBinary, 0, false)
}

func readCompactStringsModeLimit(data []byte, refs []uint64, nullable, isBinary bool, limit int, strict bool) ([]Value, error) {
	return readCompactStringsModeLimitB(data, refs, nullable, isBinary, limit, strict, nil)
}

func readCompactStringsModeLimitB(data []byte, refs []uint64, nullable, isBinary bool, limit int, strict bool, b *parseBudget) ([]Value, error) {
	if b == nil {
		b = newParseBudget(len(data))
	}
	var key compactCacheKey
	if len(refs) >= 2 {
		key = compactCacheKey{offsets: refs[0], blob: refs[1], nullable: nullable, isBinary: isBinary}
		if len(refs) == 3 {
			key.nulls = refs[2]
		}
		if cached, ok := b.cachedCompact(key); ok {
			full := cached
			if limit > 0 && len(full) > limit {
				if strict {
					return nil, errors.New("list element budget exceeded")
				}
				full = full[:limit]
			}
			return full, nil
		}
	}
	// Decode and cache the full compact string set once per (offsets, blob,
	// nulls) triple. Callers with limits apply their limit afterwards, while
	// string bytes are charged against strBytes only on the uncached decode so
	// many leaves sharing one blob cannot amplify copies across leaves.
	offsets, err := readArrayPrefixB(data, refs[0], 0, false, b)
	if err != nil {
		if errors.Is(err, errArrayLimitExceeded) {
			return nil, errArrayLimitExceeded
		}
		return nil, err
	}
	_, blob, err := nodeAt(data, refs[1])
	if err != nil {
		return nil, err
	}
	var nulls []uint64
	if len(refs) == 3 {
		nulls, err = readArrayPrefixB(data, refs[2], uint64(len(offsets)), false, b)
		if err != nil {
			return nil, err
		}
	}
	if err := b.takeSliceBytes(uint64(len(offsets)) * uint64(unsafe.Sizeof(Value{}))); err != nil {
		return nil, err
	}
	vals := make([]Value, 0, len(offsets))
	start := uint64(0)
	for i, endRaw := range offsets {
		if endRaw < start || endRaw > uint64(len(blob)) {
			return nil, fmt.Errorf("compact string offset %d out of bounds (start %d, blob %d bytes)", endRaw, start, len(blob))
		}
		isNull := i < len(nulls) && nulls[i] != 0
		if !isBinary && nullable && len(nulls) == 0 && endRaw == start {
			isNull = true
		}
		if nullable && isNull {
			vals = append(vals, nullValue())
		} else {
			raw := blob[start:endRaw]
			if !isBinary {
				raw = trimNUL(raw)
			}
			if err := b.takeStrBytes(uint64(len(raw)), int64(uint64(len(data))*4)); err != nil {
				return nil, fmt.Errorf("compact string exceeds budget: %w", err)
			}
			vals = append(vals, Value{Kind: KindString, S: string(raw)})
		}
		start = endRaw
	}
	if len(refs) >= 2 {
		b.storeCompact(key, vals)
	}
	full := vals
	if limit > 0 && len(full) > limit {
		if strict {
			return nil, errors.New("list element budget exceeded")
		}
		full = full[:limit]
	}
	return full, nil
}

func trimNUL(b []byte) []byte {
	if len(b) > 0 && b[len(b)-1] == 0 {
		return b[:len(b)-1]
	}
	return b
}

// decodeListColumn decodes a collection column: one ref per row pointing to a
// leaf array of elements (or a partitioned compact string layout).
func decodeListColumn(data []byte, ref uint64, col Column, out []Value, sharedBudget *atomic.Int64) error {
	return decodeListColumnB(data, ref, col, out, sharedBudget, nil)
}

func decodeListColumnB(data []byte, ref uint64, col Column, out []Value, sharedBudget *atomic.Int64, b *parseBudget) error {
	if b == nil {
		b = newParseBudget(len(data))
	}
	leaves, err := collectLeafRefsB(data, ref, 0, b)
	if err != nil {
		return err
	}
	if sharedBudget == nil {
		sharedBudget = new(atomic.Int64)
		sharedBudget.Store(int64(defaultListBudget(len(data))))
	}
	lb := &listElemBudget{shared: sharedBudget}
	cache := make(map[uint64][]Value)
	row := 0
	for _, leaf := range leaves {
		if row >= len(out) {
			return nil
		}
		refs, err := readArrayPrefixB(data, leaf, uint64(len(out)-row), false, b)
		if err != nil {
			return err
		}
		for _, itemRef := range refs {
			if row >= len(out) {
				return nil
			}
			if itemRef == 0 {
				row++
				continue
			}
			if cached, ok := cache[itemRef]; ok {
				out[row] = Value{Kind: KindList, List: cached}
				row++
				continue
			}
			items, err := readListItemsBudgetB(data, itemRef, col, lb, b)
			if err != nil {
				return fmt.Errorf("row %d: %w", row, err)
			}
			if len(cache) < 4096 {
				cache[itemRef] = items
			}
			out[row] = Value{Kind: KindList, List: items}
			row++
		}
	}
	if row < len(out) {
		return fmt.Errorf("list column truncated: got %d values, need %d", row, len(out))
	}
	return nil
}

func readListItems(data []byte, ref uint64, col Column) ([]Value, error) {
	budget := len(data) * 2
	if budget < 1024 {
		budget = 1024
	}
	return readListItemsBudget(data, ref, col, &budget)
}

func readListItemsBudget(data []byte, ref uint64, col Column, remaining *int) ([]Value, error) {
	lb := &listElemBudget{remaining: *remaining}
	vals, err := readListItemsBudgetB(data, ref, col, lb, nil)
	*remaining = lb.remaining
	return vals, err
}

func readListItemsBudgetB(data []byte, ref uint64, col Column, lb *listElemBudget, b *parseBudget) ([]Value, error) {
	if b == nil {
		b = newParseBudget(len(data))
	}
	nullable := col.Attr&AttrNullable != 0
	switch col.Type {
	case TypeString, TypeBinary:
		return readStringLeafValuesBudgetB(data, ref, nullable, col.Type == TypeBinary, lb, b)
	case TypeTimestamp:
		return readTimestampListLeafB(data, ref, lb, b)
	case TypeUUID:
		return readUUIDListLeafB(data, ref, lb, b)
	case TypeInt, TypeBool, TypeFloat, TypeDouble, TypeLink:
		return scalarListLeafBudgetB(data, ref, col.Type, nullable, lb, b)
	case typeMixed:
		return nil, errors.New("unsupported list element type Mixed")
	case typeDecimal:
		return nil, errors.New("unsupported list element type Decimal")
	case typeObjectID:
		return nil, errors.New("unsupported list element type ObjectId")
	case typeTypedLink:
		return nil, errors.New("unsupported list element type TypedLink")
	case TypeBackLink:
		return nil, errors.New("unsupported list element type BackLink")
	default:
		return nil, fmt.Errorf("unsupported list element type %s", col.Type)
	}
}

func readTimestampListLeaf(data []byte, ref uint64, remaining *int) ([]Value, error) {
	lb := &listElemBudget{remaining: *remaining}
	vals, err := readTimestampListLeafB(data, ref, lb, nil)
	*remaining = lb.remaining
	return vals, err
}

func readTimestampListLeafB(data []byte, ref uint64, lb *listElemBudget, b *parseBudget) ([]Value, error) {
	if b == nil {
		b = newParseBudget(len(data))
	}
	leaves, err := collectLeafRefsB(data, ref, 0, b)
	if err != nil {
		return nil, err
	}
	var vals []Value
	for _, leaf := range leaves {
		refs, err := readArrayB(data, leaf, b)
		if err != nil {
			return nil, err
		}
		if len(refs) < 2 {
			return nil, fmt.Errorf("timestamp list needs 2 refs, got %d", len(refs))
		}
		secHdr, err := nodeHeaderAt(data, refs[0])
		if err != nil {
			return nil, fmt.Errorf("timestamp list seconds header: %w", err)
		}
		count := 0
		if secHdr.size > 0 {
			count = int(secHdr.size) - 1
		}
		if count == 0 {
			continue
		}
		if err := lb.take(count); err != nil {
			return nil, err
		}
		if err := b.takeSliceBytes(uint64(count) * uint64(unsafe.Sizeof(Value{}))); err != nil {
			return nil, err
		}
		sub := make([]Value, count)
		written, err := decodeTimestampLeafB(data, leaf, sub, b)
		if err != nil {
			return nil, err
		}
		sub = sub[:written]
		vals = append(vals, sub...)
	}
	return vals, nil
}

func readUUIDListLeaf(data []byte, ref uint64, remaining *int) ([]Value, error) {
	lb := &listElemBudget{remaining: *remaining}
	vals, err := readUUIDListLeafB(data, ref, lb, nil)
	*remaining = lb.remaining
	return vals, err
}

func readUUIDListLeafB(data []byte, ref uint64, lb *listElemBudget, b *parseBudget) ([]Value, error) {
	if b == nil {
		b = newParseBudget(len(data))
	}
	leaves, err := collectLeafRefsB(data, ref, 0, b)
	if err != nil {
		return nil, err
	}
	var vals []Value
	for _, leaf := range leaves {
		_, payload, err := uuidLeafPayload(data, leaf)
		if err != nil {
			return nil, err
		}
		if len(payload) == 0 {
			continue
		}
		sub, err := parseUUIDLeafPayloadB(payload, leaf, lb, b)
		if err != nil {
			return nil, err
		}
		if err := b.takeSliceBytes(uint64(len(sub)) * uint64(unsafe.Sizeof(Value{}))); err != nil {
			return nil, err
		}
		vals = append(vals, sub...)
	}
	return vals, nil
}

func scalarListLeaf(data []byte, ref uint64, typ ColumnType, nullable bool) ([]Value, error) {
	budget := len(data) * 2
	if budget < 1024 {
		budget = 1024
	}
	return scalarListLeafBudget(data, ref, typ, nullable, &budget)
}

func scalarListLeafBudget(data []byte, ref uint64, typ ColumnType, nullable bool, remaining *int) ([]Value, error) {
	lb := &listElemBudget{remaining: *remaining}
	vals, err := scalarListLeafBudgetB(data, ref, typ, nullable, lb, nil)
	*remaining = lb.remaining
	return vals, err
}

func scalarListLeafBudgetB(data []byte, ref uint64, typ ColumnType, nullable bool, lb *listElemBudget, b *parseBudget) ([]Value, error) {
	if b == nil {
		b = newParseBudget(len(data))
	}
	leaves, err := collectLeafRefsB(data, ref, 0, b)
	if err != nil {
		return nil, err
	}
	var vals []Value
	for _, leaf := range leaves {
		h, payload, err := nodeAt(data, leaf)
		if err != nil {
			return nil, err
		}
		var n uint64
		switch h.wtype {
		case wtypeBits:
			if h.width == 0 && uint64(h.size) > uint64(len(data)) {
				return nil, fmt.Errorf("zero-width bit list size %d exceeds file size %d at %#x", h.size, len(data), leaf)
			}
			n = uint64(h.size)
		case wtypeMultiply:
			if h.width == 0 {
				if h.size > 0 {
					return nil, fmt.Errorf("zero multiply width at %#x", leaf)
				}
				continue
			}
			n = uint64(h.size)
		default:
			return nil, fmt.Errorf("unsupported list leaf wtype %d at %#x", h.wtype, leaf)
		}
		start := uint64(0)
		var sentinel uint64
		isBool := typ == TypeBool
		linkKey := nullable && typ == TypeLink
		floatNull := nullable && (typ == TypeFloat || typ == TypeDouble)
		if nullable && !linkKey && !floatNull && !isBool && n > 0 {
			sentinel, err = readElemInt(payload, h, 0)
			if err != nil {
				return nil, err
			}
			start = 1
		}
		count := n - start
		if count > 0 {
			if count > uint64(lb.available()) {
				return nil, errors.New("list element budget exceeded")
			}
			if err := lb.take(int(count)); err != nil {
				return nil, err
			}
			if err := b.takeSliceBytes(count * uint64(unsafe.Sizeof(Value{}))); err != nil {
				return nil, err
			}
		}
		for i := start; i < n; i++ {
			v, err := readElemInt(payload, h, i)
			if err != nil {
				return nil, err
			}
			if linkKey {
				if v == 0 {
					vals = append(vals, nullValue())
				} else {
					vals = append(vals, Value{Kind: KindLink, I: int64(v - 1)})
				}
			} else if floatNull {
				sv := scalarFromUint(v, typ, elementBits(h))
				if math.IsNaN(sv.F) {
					vals = append(vals, nullValue())
				} else {
					vals = append(vals, sv)
				}
			} else if isBool {
				// ArrayBoolNull: inline 2-bit null marker 3, no leading sentinel.
				if nullable && v == boolNullValue {
					vals = append(vals, nullValue())
				} else {
					vals = append(vals, Value{Kind: KindBool, B: v != 0})
				}
			} else if nullable && v == sentinel {
				vals = append(vals, nullValue())
			} else {
				vals = append(vals, scalarFromUint(v, typ, elementBits(h)))
			}
		}
	}
	return vals, nil
}

func readStringLeafValues(data []byte, ref uint64) ([]Value, error) {
	budget := len(data) * 2
	if budget < 1024 {
		budget = 1024
	}
	return readStringLeafValuesBudget(data, ref, false, false, &budget)
}

func readStringLeafValuesBudget(data []byte, ref uint64, nullable, isBinary bool, remaining *int) ([]Value, error) {
	lb := &listElemBudget{remaining: *remaining}
	vals, err := readStringLeafValuesBudgetB(data, ref, nullable, isBinary, lb, nil)
	*remaining = lb.remaining
	return vals, err
}

// compactStringOffsetCount returns the number of strings a compact ArrayString
// offset array declares.
func compactStringOffsetCount(data []byte, offRef uint64) (int, error) {
	h, err := nodeHeaderAt(data, offRef)
	if err != nil {
		return 0, err
	}
	return int(h.size), nil
}

func readStringLeafValuesBudgetB(data []byte, ref uint64, nullable, isBinary bool, lb *listElemBudget, b *parseBudget) ([]Value, error) {
	if b == nil {
		b = newParseBudget(len(data))
	}
	h, _, err := nodeAt(data, ref)
	if err != nil {
		return nil, err
	}
	if !h.inner && h.wtype == wtypeBits && (h.size == 2 || h.size == 3) {
		refs, err := readArrayB(data, ref, b)
		if err != nil {
			return nil, err
		}
		if isCompactStringRefs(data, refs) {
			n, err := compactStringOffsetCount(data, refs[0])
			if err != nil {
				return nil, err
			}
			if err := lb.take(n); err != nil {
				return nil, err
			}
			return readCompactStringsModeLimitB(data, refs, nullable, isBinary, n, true, b)
		}
	}
	leaves, err := collectLeafRefsB(data, ref, 0, b)
	if err != nil {
		return nil, err
	}
	var vals []Value
	for _, leaf := range leaves {
		lh, lerr := nodeHeaderAt(data, leaf)
		if lerr != nil {
			return nil, lerr
		}
		if lh.wtype == wtypeBits && (lh.size == 2 || lh.size == 3) {
			refs, rerr := readArrayB(data, leaf, b)
			if rerr != nil {
				return nil, rerr
			}
			if isCompactStringRefs(data, refs) {
				n, nerr := compactStringOffsetCount(data, refs[0])
				if nerr != nil {
					return nil, nerr
				}
				if err := lb.take(n); err != nil {
					return nil, err
				}
				sub, derr := readCompactStringsModeLimitB(data, refs, nullable, isBinary, n, true, b)
				if derr != nil {
					return nil, derr
				}
				vals = append(vals, sub...)
				continue
			}
		}
		count := 0
		switch lh.wtype {
		case wtypeMultiply, wtypeBits:
			count = int(lh.size)
		case wtypeIgnore:
			count = 1
		default:
			return nil, fmt.Errorf("unsupported string leaf wtype %d at %#x", lh.wtype, leaf)
		}
		if count == 0 {
			continue
		}
		if err := lb.take(count); err != nil {
			return nil, err
		}
		sub, derr := readStringLeafModeLimitB(data, leaf, nullable, isBinary, count, true, b)
		if derr != nil {
			return nil, derr
		}
		vals = append(vals, sub...)
	}
	return vals, nil
}
