package realm

import (
	"encoding/hex"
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
func decodeColumn(data []byte, slotRef uint64, col Column, rows int) ([]Value, error) {
	out := make([]Value, rows)
	for i := range out {
		out[i] = nullValue()
	}
	if slotRef == 0 || rows == 0 {
		return out, nil
	}
	nullable := col.Attr&AttrNullable != 0
	var err error
	switch {
	case col.Attr&AttrList != 0:
		err = decodeListColumn(data, slotRef, col, out)
	case col.Type == TypeTimestamp:
		err = decodeTimestampColumn(data, slotRef, out)
	case col.Type == TypeUUID:
		err = decodeUUIDColumn(data, slotRef, out)
	case col.Type == TypeString || col.Type == TypeBinary:
		err = decodeStringColumn(data, slotRef, nullable, out)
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
	if depth > 24 {
		return nil, fmt.Errorf("node nesting too deep at %#x", ref)
	}
	h, _, err := nodeAt(data, ref)
	if err != nil {
		return nil, err
	}
	if !h.inner {
		return []uint64{ref}, nil
	}
	elems, err := readNodeElems(data, ref, true)
	if err != nil {
		return nil, err
	}
	if len(elems) < 2 {
		return nil, fmt.Errorf("empty inner node at %#x", ref)
	}
	var leaves []uint64
	// BPlusTree inner nodes store children at indices 0..len-2 and the trailing
	// element is the tagged total element count (or offsets ref).
	for i := 0; i < len(elems)-1; i++ {
		child := elems[i]
		if child == 0 {
			continue
		}
		sub, err := collectLeafRefs(data, child, depth+1)
		if err != nil {
			return nil, err
		}
		leaves = append(leaves, sub...)
	}
	return leaves, nil
}

func decodeScalarColumn(data []byte, ref uint64, typ ColumnType, nullable bool, out []Value) error {
	leaves, err := collectLeafRefs(data, ref, 0)
	if err != nil {
		return err
	}
	idx := 0
	for _, leaf := range leaves {
		h, payload, err := nodeAt(data, leaf)
		if err != nil {
			return err
		}
		var n uint64
		switch h.wtype {
		case wtypeBits:
			n = uint64(h.size)
		case wtypeMultiply:
			if h.width == 0 {
				return fmt.Errorf("zero multiply width at %#x", leaf)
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
		return Value{Kind: KindLink, I: int64(v)}
	case TypeInt:
		return Value{Kind: KindInt, I: signedFromUint(v, bits)}
	default:
		return Value{Kind: KindInt, I: signedFromUint(v, bits)}
	}
}

func elementBits(h nodeHeader) uint8 {
	if h.wtype == wtypeMultiply {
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

// decodeTimestampColumn reads ArrayTimestamp: a 2-ref array [seconds, nanoseconds].
// Seconds is an ArrayIntNull (null sentinel at element 0), nanoseconds an ArrayInteger.
func decodeTimestampColumn(data []byte, ref uint64, out []Value) error {
	refs, err := readArray(data, ref)
	if err != nil {
		return err
	}
	if len(refs) < 2 {
		return fmt.Errorf("timestamp column needs 2 refs, got %d", len(refs))
	}
	secs, err := readArray(data, refs[0])
	if err != nil {
		return fmt.Errorf("timestamp seconds: %w", err)
	}
	nanos, err := readArray(data, refs[1])
	if err != nil {
		return fmt.Errorf("timestamp nanoseconds: %w", err)
	}
	sentinel := uint64(0)
	start := 0
	if len(secs) > 0 {
		sentinel = secs[0]
		start = 1
	}
	secBits := uint8(64)
	if sh, err := nodeHeaderAt(data, refs[0]); err == nil {
		secBits = elementBits(sh)
	}
	for i := 0; i < len(out); i++ {
		si := start + i
		if si >= len(secs) || secs[si] == sentinel {
			out[i] = nullValue()
			continue
		}
		var ns int32
		if i < len(nanos) {
			ns = int32(uint32(nanos[i]))
		}
		out[i] = Value{Kind: KindTimestamp, I: signedFromUint(secs[si], secBits), Nanos: ns}
	}
	return nil
}

// decodeUUIDColumn reads ArrayUUIDNull: 16-byte UUIDs starting at payload offset 1.
func decodeUUIDColumn(data []byte, ref uint64, out []Value) error {
	_, payload, err := nodeAt(data, ref)
	if err != nil {
		return err
	}
	if len(payload) < 1 {
		return fmt.Errorf("UUID array too short")
	}
	for i := 0; i < len(out); i++ {
		off := 1 + i*16
		if off+16 > len(payload) {
			break
		}
		out[i] = Value{Kind: KindUUID, S: hex.EncodeToString(payload[off : off+16])}
	}
	return nil
}

func decodeStringColumn(data []byte, ref uint64, nullable bool, out []Value) error {
	leaves, err := collectLeafRefs(data, ref, 0)
	if err != nil {
		return err
	}
	idx := 0
	for _, leaf := range leaves {
		vals, err := readStringLeaf(data, leaf, nullable)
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
		s := string(trimNUL(payload))
		return []Value{{Kind: KindString, S: s}}, nil
	case wtypeBits:
		refs, err := readArray(data, ref)
		if err != nil {
			return nil, err
		}
		// Compact string leaf: [offsets_ref, blob_ref, nulls_ref?]
		if (len(refs) == 2 || len(refs) == 3) && isCompactStringRefs(data, refs) {
			return readCompactStrings(data, refs, nullable)
		}
		// Per-row refs to raw string nodes (wtypeIgnore or wtypeMultiply).
		vals := make([]Value, 0, len(refs))
		for _, sr := range refs {
			if sr == 0 {
				vals = append(vals, nullValue())
				continue
			}
			sh, sp, err := nodeAt(data, sr)
			if err != nil {
				return nil, err
			}
			switch sh.wtype {
			case wtypeIgnore:
				vals = append(vals, Value{Kind: KindString, S: string(trimNUL(sp))})
			case wtypeMultiply:
				s, isNull, err := decodeShortString(sp, nullable)
				if err != nil {
					return nil, err
				}
				if isNull {
					vals = append(vals, nullValue())
				} else {
					vals = append(vals, Value{Kind: KindString, S: s})
				}
			default:
				return nil, fmt.Errorf("unexpected string ref node wtype %d at %#x", sh.wtype, sr)
			}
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
	b, err := slice(data, off, nodeHeaderSize)
	if err != nil {
		return nodeHeader{}, err
	}
	return parseNodeHeader(b)
}

func readCompactStrings(data []byte, refs []uint64, nullable bool) ([]Value, error) {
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
		if nullable && isNull {
			vals = append(vals, nullValue())
		} else {
			vals = append(vals, Value{Kind: KindString, S: string(trimNUL(blob[start:endRaw]))})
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
	row := 0
	for _, leaf := range leaves {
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
			items, err := readListItems(data, itemRef, col)
			if err != nil {
				return fmt.Errorf("row %d: %w", row, err)
			}
			out[row] = Value{Kind: KindList, List: items}
			row++
		}
	}
	return nil
}

func readListItems(data []byte, ref uint64, col Column) ([]Value, error) {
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
			vals, err := readCompactStrings(data, refs, false)
			if err != nil {
				return nil, err
			}
			return vals, nil
		}
	}
	// A list leaf is typically an array of integer refs / row indices.
	nullable := col.Attr&AttrNullable != 0
	var raw []Value
	if col.Type == TypeString || col.Type == TypeBinary {
		raw, err = readStringLeafValues(data, ref)
	} else {
		raw, err = scalarListLeaf(data, ref, col.Type, nullable)
	}
	return raw, err
}

func scalarListLeaf(data []byte, ref uint64, typ ColumnType, nullable bool) ([]Value, error) {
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
		if h.wtype == wtypeBits || h.wtype == wtypeMultiply {
			n = uint64(h.size)
		} else {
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
		}
	}
	return vals, nil
}

func readStringLeafValues(data []byte, ref uint64) ([]Value, error) {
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
			return readCompactStrings(data, refs, false)
		}
	}
	leaves, err := collectLeafRefs(data, ref, 0)
	if err != nil {
		return nil, err
	}
	var vals []Value
	for _, leaf := range leaves {
		sub, err := readStringLeaf(data, leaf, false)
		if err != nil {
			return nil, err
		}
		vals = append(vals, sub...)
	}
	return vals, nil
}
