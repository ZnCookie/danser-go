package realm

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"time"
)

// Kind identifies the type of a decoded cell value.
type Kind uint8

const (
	KindNull Kind = iota
	KindInt
	KindBool
	KindFloat
	KindString
	KindLink      // I holds the 0-based row index in the linked table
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
	if slotRef == 0 || rows == 0 {
		return nil, nil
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
		err = decodeListColumn(data, slotRef, col, out)
	case col.Type == typeMixed:
		err = errors.New("unsupported column type Mixed")
	case col.Type == typeDecimal:
		err = errors.New("unsupported column type Decimal")
	case col.Type == typeObjectID:
		err = errors.New("unsupported column type ObjectId")
	case col.Type == TypeTimestamp:
		err = decodeTimestampColumn(data, slotRef, out)
	case col.Type == TypeUUID:
		err = decodeUUIDColumn(data, slotRef, out)
	case col.Type == TypeString || col.Type == TypeBinary:
		err = decodeStringColumn(data, slotRef, nullable, col.Type == TypeBinary, out)
	default:
		err = decodeScalarColumn(data, slotRef, col.Type, nullable, out)
	}
	if err != nil {
		return nil, fmt.Errorf("column %q (slot %#x): %w", col.Name, slotRef, err)
	}
	return out, nil
}

// collectLeafRefs returns leaf node refs in order from a leaf or B+ tree inner node.
func collectLeafRefs(data []byte, ref uint64, depth int) ([]uint64, error) {
	maxLeaves := len(data) / nodeHeaderSize
	if maxLeaves < 1 {
		maxLeaves = 1
	}
	visited := make(map[uint64]struct{})
	var leaves []uint64
	if err := collectLeafRefsWalk(data, ref, depth, visited, &leaves, maxLeaves); err != nil {
		return nil, err
	}
	return leaves, nil
}

func collectLeafRefsWalk(data []byte, ref uint64, depth int, visited map[uint64]struct{}, leaves *[]uint64, maxLeaves int) error {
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
	elems, err := readNodeElems(data, ref, true)
	if err != nil {
		return err
	}
	if len(elems) < 2 {
		return fmt.Errorf("empty inner node at %#x", ref)
	}
	// BPlusTree inner nodes store children at indices 0..len-2 and the trailing
	// element is the tagged total element count (or offsets ref).
	for i := 0; i < len(elems)-1; i++ {
		child := elems[i]
		if child == 0 {
			continue
		}
		if err := collectLeafRefsWalk(data, child, depth+1, visited, leaves, maxLeaves); err != nil {
			return err
		}
	}
	return nil
}

func decodeScalarColumn(data []byte, ref uint64, typ ColumnType, nullable bool, out []Value) error {
	leaves, err := collectLeafRefs(data, ref, 0)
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
		// ArrayKey (nullable link) stores objKey = rowIndex + 1 with 0 for null;
		// ArrayFloatNull/ArrayDoubleNull store null inline as a quiet NaN bit
		// pattern. Neither has a leading null sentinel unlike ArrayIntNull.
		linkKey := nullable && (typ == TypeLink || typ == TypeLinkList)
		floatNull := nullable && (typ == TypeFloat || typ == TypeDouble)
		if nullable && !linkKey && !floatNull && n > 0 {
			// ArrayIntNull/ArrayBoolNull keep the null sentinel at element 0.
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
			} else if nullable && (i == 0 || v == sentinel) {
				out[idx] = nullValue()
			} else {
				out[idx] = scalarFromUint(v, typ, bits)
			}
			idx++
		}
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
	case TypeLink, TypeLinkList:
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
	leaves, err := collectLeafRefs(data, ref, 0)
	if err != nil {
		return err
	}
	idx := 0
	for _, leaf := range leaves {
		if idx >= len(out) {
			break
		}
		written, err := decodeTimestampLeaf(data, leaf, out[idx:])
		if err != nil {
			return err
		}
		idx += written
	}
	return nil
}

func decodeTimestampLeaf(data []byte, leaf uint64, out []Value) (int, error) {
	refs, err := readArray(data, leaf)
	if err != nil {
		return 0, err
	}
	if len(refs) < 2 {
		return 0, fmt.Errorf("timestamp column needs 2 refs, got %d", len(refs))
	}
	secs, err := readArray(data, refs[0])
	if err != nil {
		return 0, fmt.Errorf("timestamp seconds: %w", err)
	}
	nanos, err := readArray(data, refs[1])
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

// decodeUUIDColumn reads ArrayUUIDNull (leaf or B+ tree): dense 16-byte UUIDs
// starting at payload offset 1 when payload[0] == 0.
func decodeUUIDColumn(data []byte, ref uint64, out []Value) error {
	leaves, err := collectLeafRefs(data, ref, 0)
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
		if h.inner || h.wtype != wtypeIgnore {
			return fmt.Errorf("UUID leaf at %#x has unexpected header (inner=%v wtype=%d)", leaf, h.inner, h.wtype)
		}
		if len(payload) < 1 {
			return fmt.Errorf("UUID leaf at %#x too short", leaf)
		}
		if payload[0] != 0 {
			return fmt.Errorf("UUID leaf at %#x: unsupported nullable UUID layout (flag=%d)", leaf, payload[0])
		}
		rem := len(payload) - 1
		if rem%16 != 0 {
			return fmt.Errorf("UUID leaf at %#x: truncated payload (%d bytes after header)", leaf, rem)
		}
		count := rem / 16
		for i := 0; i < count && idx < len(out); i++ {
			off := 1 + i*16
			out[idx] = Value{Kind: KindUUID, S: hex.EncodeToString(payload[off : off+16])}
			idx++
		}
	}
	if idx < len(out) {
		return fmt.Errorf("UUID column truncated: got %d values, need %d", idx, len(out))
	}
	return nil
}

func decodeStringColumn(data []byte, ref uint64, nullable, isBinary bool, out []Value) error {
	leaves, err := collectLeafRefs(data, ref, 0)
	if err != nil {
		return err
	}
	idx := 0
	for _, leaf := range leaves {
		if idx >= len(out) {
			break
		}
		vals, err := readStringLeafMode(data, leaf, nullable, isBinary)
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
	return nil
}

func readStringLeaf(data []byte, ref uint64, nullable bool) ([]Value, error) {
	return readStringLeafMode(data, ref, nullable, false)
}

func readStringLeafMode(data []byte, ref uint64, nullable, isBinary bool) ([]Value, error) {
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
		if h.width == 0 && h.size == 0 {
			return nil, nil
		}
		if h.width == 0 {
			return nil, fmt.Errorf("short string slot width is zero at %#x", ref)
		}
		vals := make([]Value, 0, h.size)
		for i := uint32(0); i < h.size; i++ {
			slot, err := readMultiplyElem(payload, uint64(i), h.width)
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
		raw := payload
		if !isBinary {
			raw = trimNUL(raw)
		}
		return []Value{{Kind: KindString, S: string(raw)}}, nil
	case wtypeBits:
		refs, err := readArray(data, ref)
		if err != nil {
			return nil, err
		}
		// Compact string leaf: [offsets_ref, blob_ref, nulls_ref?]
		if (len(refs) == 2 || len(refs) == 3) && isCompactStringRefs(data, refs) {
			return readCompactStringsMode(data, refs, nullable, isBinary)
		}
		// Per-row refs to raw string nodes (wtypeIgnore or wtypeMultiply).
		// Cache repeated refs and cap newly allocated bytes so shared refs
		// cannot amplify into excessive memory allocations.
		maxBytes := uint64(len(data)) * 4
		var allocBytes uint64
		refCache := make(map[uint64]Value)
		vals := make([]Value, 0, len(refs))
		for _, sr := range refs {
			if sr == 0 {
				vals = append(vals, nullValue())
				continue
			}
			if cached, ok := refCache[sr]; ok {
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
				if uint64(len(raw)) > maxBytes || allocBytes > maxBytes-uint64(len(raw)) {
					return nil, fmt.Errorf("string leaf at %#x exceeds byte budget (%d)", ref, maxBytes)
				}
				allocBytes += uint64(len(raw))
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
					if uint64(len(s)) > maxBytes || allocBytes > maxBytes-uint64(len(s)) {
						return nil, fmt.Errorf("string leaf at %#x exceeds byte budget (%d)", ref, maxBytes)
					}
					allocBytes += uint64(len(s))
					v = Value{Kind: KindString, S: s}
				}
			default:
				return nil, fmt.Errorf("unexpected string ref node wtype %d at %#x", sh.wtype, sr)
			}
			refCache[sr] = v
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
	offsets, err := readArray(data, refs[0])
	if err != nil {
		return nil, err
	}
	_, blob, err := nodeAt(data, refs[1])
	if err != nil {
		return nil, err
	}
	var nulls []uint64
	if len(refs) == 3 {
		nulls, err = readArray(data, refs[2])
		if err != nil {
			return nil, err
		}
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
			vals = append(vals, Value{Kind: KindString, S: string(raw)})
		}
		start = endRaw
	}
	return vals, nil
}

func trimNUL(b []byte) []byte {
	if len(b) > 0 && b[len(b)-1] == 0 {
		return b[:len(b)-1]
	}
	return b
}

// decodeListColumn decodes a collection column: one ref per row pointing to a
// leaf array of elements (or a partitioned compact string layout).
func decodeListColumn(data []byte, ref uint64, col Column, out []Value) error {
	leaves, err := collectLeafRefs(data, ref, 0)
	if err != nil {
		return err
	}
	maxElems := len(data) * 2
	if maxElems < 1024 {
		maxElems = 1024
	}
	remaining := maxElems
	cache := make(map[uint64][]Value)
	row := 0
	for _, leaf := range leaves {
		if row >= len(out) {
			return nil
		}
		refs, err := readArray(data, leaf)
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
			items, err := readListItemsBudget(data, itemRef, col, &remaining)
			if err != nil {
				return fmt.Errorf("row %d: %w", row, err)
			}
			cache[itemRef] = items
			out[row] = Value{Kind: KindList, List: items}
			row++
		}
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
	nullable := col.Attr&AttrNullable != 0
	switch {
	case col.Type == TypeString || col.Type == TypeBinary:
		return readStringLeafValuesBudget(data, ref, nullable, col.Type == TypeBinary, remaining)
	case col.Type == TypeTimestamp:
		return readTimestampListLeaf(data, ref, remaining)
	case col.Type == TypeUUID:
		return readUUIDListLeaf(data, ref, remaining)
	case col.Type == typeMixed:
		return nil, errors.New("unsupported list element type Mixed")
	case col.Type == typeDecimal:
		return nil, errors.New("unsupported list element type Decimal")
	case col.Type == typeObjectID:
		return nil, errors.New("unsupported list element type ObjectId")
	default:
		return scalarListLeafBudget(data, ref, col.Type, nullable, remaining)
	}
}

func readTimestampListLeaf(data []byte, ref uint64, remaining *int) ([]Value, error) {
	leaves, err := collectLeafRefs(data, ref, 0)
	if err != nil {
		return nil, err
	}
	var vals []Value
	for _, leaf := range leaves {
		refs, err := readArray(data, leaf)
		if err != nil {
			return nil, err
		}
		if len(refs) < 2 {
			return nil, fmt.Errorf("timestamp list needs 2 refs, got %d", len(refs))
		}
		secs, err := readArray(data, refs[0])
		if err != nil {
			return nil, fmt.Errorf("timestamp list seconds: %w", err)
		}
		count := 0
		if len(secs) > 0 {
			count = len(secs) - 1
		}
		if count > *remaining {
			return nil, errors.New("list element budget exceeded")
		}
		sub := make([]Value, count)
		if _, err := decodeTimestampLeaf(data, leaf, sub); err != nil {
			return nil, err
		}
		*remaining -= count
		vals = append(vals, sub...)
	}
	return vals, nil
}

func readUUIDListLeaf(data []byte, ref uint64, remaining *int) ([]Value, error) {
	leaves, err := collectLeafRefs(data, ref, 0)
	if err != nil {
		return nil, err
	}
	var vals []Value
	for _, leaf := range leaves {
		h, payload, err := nodeAt(data, leaf)
		if err != nil {
			return nil, err
		}
		if h.inner || h.wtype != wtypeIgnore {
			return nil, fmt.Errorf("UUID list leaf at %#x has unexpected header (inner=%v wtype=%d)", leaf, h.inner, h.wtype)
		}
		if len(payload) < 1 {
			return nil, fmt.Errorf("UUID list leaf at %#x too short", leaf)
		}
		if payload[0] != 0 {
			return nil, fmt.Errorf("UUID list leaf at %#x: unsupported nullable UUID layout (flag=%d)", leaf, payload[0])
		}
		rem := len(payload) - 1
		if rem%16 != 0 {
			return nil, fmt.Errorf("UUID list leaf at %#x: truncated payload (%d bytes after header)", leaf, rem)
		}
		count := rem / 16
		if count > *remaining {
			return nil, errors.New("list element budget exceeded")
		}
		for i := 0; i < count; i++ {
			off := 1 + i*16
			vals = append(vals, Value{Kind: KindUUID, S: hex.EncodeToString(payload[off : off+16])})
		}
		*remaining -= count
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
	leaves, err := collectLeafRefs(data, ref, 0)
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
		linkKey := nullable && (typ == TypeLink || typ == TypeLinkList)
		floatNull := nullable && (typ == TypeFloat || typ == TypeDouble)
		if nullable && !linkKey && !floatNull && n > 0 {
			sentinel, err = readElemInt(payload, h, 0)
			if err != nil {
				return nil, err
			}
			start = 1
		}
		if n > start && n-start > uint64(*remaining) {
			return nil, errors.New("list element budget exceeded")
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
			} else if nullable && v == sentinel {
				vals = append(vals, nullValue())
			} else {
				vals = append(vals, scalarFromUint(v, typ, elementBits(h)))
			}
			*remaining--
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
	h, _, err := nodeAt(data, ref)
	if err != nil {
		return nil, err
	}
	if !h.inner && h.wtype == wtypeBits && (h.size == 2 || h.size == 3) {
		refs, err := readArray(data, ref)
		if err != nil {
			return nil, err
		}
		if isCompactStringRefs(data, refs) {
			sub, err := readCompactStringsMode(data, refs, nullable, isBinary)
			if err != nil {
				return nil, err
			}
			if len(sub) > *remaining {
				return nil, errors.New("list element budget exceeded")
			}
			*remaining -= len(sub)
			return sub, nil
		}
	}
	leaves, err := collectLeafRefs(data, ref, 0)
	if err != nil {
		return nil, err
	}
	var vals []Value
	for _, leaf := range leaves {
		sub, err := readStringLeafMode(data, leaf, nullable, isBinary)
		if err != nil {
			return nil, err
		}
		if len(sub) > *remaining {
			return nil, errors.New("list element budget exceeded")
		}
		*remaining -= len(sub)
		vals = append(vals, sub...)
	}
	return vals, nil
}
