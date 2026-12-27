// Package realm implements a read-only parser for the Realm file format v24
// used by osu!lazer's client.realm. It has no external dependencies and never
// modifies the underlying file.
//
// Format constants and layout follow realm-core's node_header.hpp, array.hpp,
// cluster.hpp, spec.hpp, and table.hpp (Apache-2.0).
package realm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"unsafe"
)

// parseBudget bounds cumulative slice backing-store and copied string byte
// allocations, and caches decoded per-row string refs. One budget is shared by
// the whole FromBytes parse and lazily across column decodes on the same File
// (and per top-level helper call when used standalone) so many small nodes or
// repeated cross-leaf string refs cannot amplify into unbounded memory.
type parseBudget struct {
	sliceBytes   atomic.Int64
	strBytes     atomic.Int64
	mu           sync.Mutex
	refCache     map[strRefKey]Value
	compactCache map[compactCacheKey][]Value
	maxCache     int
}

type compactCacheKey struct {
	offsets  uint64
	blob     uint64
	nulls    uint64
	nullable bool
	isBinary bool
}

type strRefKey struct {
	ref      uint64
	nullable bool
	isBinary bool
}

const (
	minSliceBudgetBytes = 128 << 20 // 128 MiB floor for small files
	maxSliceBudgetBytes = 1 << 30   // 1 GiB ceiling for huge files
	minStrBudgetBytes   = 64 << 20  // 64 MiB floor for copied string bytes
	maxStrBudgetBytes   = 512 << 20 // 512 MiB ceiling for copied string bytes
)

func clampBudget(v, lo, hi int64) int64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func newParseBudget(dataLen int) *parseBudget {
	maxCache := int(clampBudget(int64(dataLen)/16, 4096, 262144))
	b := &parseBudget{
		refCache:     make(map[strRefKey]Value),
		compactCache: make(map[compactCacheKey][]Value),
		maxCache:     maxCache,
	}
	b.sliceBytes.Store(clampBudget(int64(dataLen)*32, minSliceBudgetBytes, maxSliceBudgetBytes))
	b.strBytes.Store(clampBudget(int64(dataLen)*8, minStrBudgetBytes, maxStrBudgetBytes))
	return b
}

// atomicTake subtracts n from counter, returning false without leaving it
// negative when n exceeds the remaining budget.
func atomicTake(c *atomic.Int64, n int64) bool {
	for {
		cur := c.Load()
		if n > cur {
			return false
		}
		if c.CompareAndSwap(cur, cur-n) {
			return true
		}
	}
}

func (b *parseBudget) takeSliceBytes(n uint64) error {
	if n > uint64(math.MaxInt64) || !atomicTake(&b.sliceBytes, int64(n)) {
		return fmt.Errorf("%w (need %d bytes)", errSliceBudgetExceeded, n)
	}
	return nil
}

func (b *parseBudget) takeStrBytes(n uint64, maxBudget int64) error {
	if n > uint64(math.MaxInt64) || !atomicTake(&b.strBytes, int64(n)) {
		return fmt.Errorf("string byte budget exceeded (%d)", maxBudget)
	}
	return nil
}

func (b *parseBudget) cachedString(key strRefKey) (Value, bool) {
	b.mu.Lock()
	v, ok := b.refCache[key]
	b.mu.Unlock()
	return v, ok
}

func (b *parseBudget) storeString(key strRefKey, v Value) {
	b.mu.Lock()
	if len(b.refCache) < b.maxCache {
		b.refCache[key] = v
	}
	b.mu.Unlock()
}

// cachedCompact returns a previously decoded full compact string slice. The
// backing array is shared and must only be read by callers.
func (b *parseBudget) cachedCompact(key compactCacheKey) ([]Value, bool) {
	b.mu.Lock()
	v, ok := b.compactCache[key]
	b.mu.Unlock()
	return v, ok
}

func (b *parseBudget) storeCompact(key compactCacheKey, v []Value) {
	b.mu.Lock()
	if len(b.compactCache) < b.maxCache {
		b.compactCache[key] = v
	}
	b.mu.Unlock()
}

const (
	fileHeaderSize   = 24
	nodeHeaderSize   = 8
	nodeMagic        = 0x41414141 // "AAAA" marker at bytes 0..3 of every node header
	supportedVersion = 24
)

// Array wtype values (bits 4..3 of node header flags byte).
const (
	wtypeBits     = 0 // bit-packed elements, width in bits
	wtypeMultiply = 1 // fixed-size elements, width in bytes (also short strings)
	wtypeIgnore   = 2 // raw byte payload, size in bytes
	wtypeLinkList = 3 // mixed/typed payload node (not supported)
)

// ColumnType is the realm-core column type code stored in the table spec.
type ColumnType uint8

const (
	TypeInt       ColumnType = 0
	TypeBool      ColumnType = 1
	TypeString    ColumnType = 2
	TypeBinary    ColumnType = 4 // col_type_Binary; wire value 3 is deprecated OldStringEnum
	TypeFloat     ColumnType = 9
	TypeDouble    ColumnType = 10
	TypeTimestamp ColumnType = 8
	TypeLink      ColumnType = 12
	TypeBackLink  ColumnType = 14
	TypeUUID      ColumnType = 17
)

// Realm file format 24 column type codes (realm-core v14 column_type.hpp):
// Int=0 Bool=1 String=2 Binary=4 Mixed=6 Timestamp=8 Float=9 Double=10
// Decimal=11 Link=12 BackLink=14 ObjectId=15 TypedLink=16 UUID=17.
// Wire values 3 (OldStringEnum), 5 (OldTable), 7 (OldDateTime) are deprecated
// and 13 is unassigned: collection links are a Link column (12) with AttrList,
// not a separate LinkList column type.

// Additional realm-core column types rejected with explicit errors when read.
const (
	typeMixed     ColumnType = 6
	typeDecimal   ColumnType = 11
	typeObjectID  ColumnType = 15
	typeTypedLink ColumnType = 16
)

func (t ColumnType) String() string {
	switch t {
	case TypeInt:
		return "Int"
	case TypeBool:
		return "Bool"
	case TypeString:
		return "String"
	case TypeBinary:
		return "Binary"
	case typeMixed:
		return "Mixed"
	case TypeTimestamp:
		return "Timestamp"
	case TypeFloat:
		return "Float"
	case TypeDouble:
		return "Double"
	case typeDecimal:
		return "Decimal"
	case TypeLink:
		return "Link"
	case TypeBackLink:
		return "BackLink"
	case typeObjectID:
		return "ObjectId"
	case typeTypedLink:
		return "TypedLink"
	case TypeUUID:
		return "UUID"
	default:
		return fmt.Sprintf("Unknown(%d)", uint8(t))
	}
}

// ColumnAttr is the realm-core column attribute bitmask (spec.hpp ColumnAttr).
type ColumnAttr uint8

const (
	AttrIndexed     ColumnAttr = 1 << 0
	AttrUnique      ColumnAttr = 1 << 1
	AttrStrongLinks ColumnAttr = 1 << 3
	AttrNullable    ColumnAttr = 1 << 4
	AttrList        ColumnAttr = 1 << 5
	AttrDictionary  ColumnAttr = 1 << 6
	AttrSet         ColumnAttr = 1 << 7
)

// nodeHeader describes an 8-byte Realm node header.
type nodeHeader struct {
	inner       bool
	hasRefs     bool
	contextFlag bool
	wtype       uint8
	width       uint8 // bits for wtypeBits, bytes for wtypeMultiply
	size        uint32
}

func parseNodeHeader(b []byte) (nodeHeader, error) {
	if len(b) < nodeHeaderSize {
		return nodeHeader{}, errors.New("node header truncated")
	}
	if binary.LittleEndian.Uint32(b[0:4]) != nodeMagic {
		return nodeHeader{}, fmt.Errorf("invalid node header magic %x", b[0:4])
	}
	flags := b[4]
	widthEnc := flags & 0x07
	var width uint8
	if widthEnc > 0 {
		width = 1 << (widthEnc - 1)
	}
	return nodeHeader{
		inner:       flags&0x80 != 0,
		hasRefs:     flags&0x40 != 0,
		contextFlag: flags&0x20 != 0,
		wtype:       (flags & 0x18) >> 3,
		width:       width,
		size:        uint32(b[5])<<16 | uint32(b[6])<<8 | uint32(b[7]),
	}, nil
}

// parseFileHeader validates the 24-byte file header and returns the active
// topRef/version. Realm's SlabAlloc::Header keeps two root slots:
//
//	0..7   m_top_ref[0], 8..15 m_top_ref[1]
//	16..19 "T-DB", 20..21 m_file_format[0..1], 23 m_flags
//
// Bit 0 of m_flags (flags_SelectBit) selects the committed slot; writers
// alternate slots on each transaction so reading slot 0 unconditionally can
// return an older snapshot of the database.
func parseFileHeader(data []byte) (uint64, uint8, error) {
	if len(data) < fileHeaderSize {
		return 0, 0, fmt.Errorf("file too small (%d bytes, need %d)", len(data), fileHeaderSize)
	}
	if string(data[16:20]) != "T-DB" {
		return 0, 0, fmt.Errorf("invalid Realm magic %q", data[16:20])
	}
	slot := 0
	if data[23]&0x01 != 0 {
		slot = 1
	}
	version := data[20+slot]
	if version != supportedVersion {
		return 0, version, fmt.Errorf("unsupported Realm format version %d (only v%d is supported)", version, supportedVersion)
	}
	return binary.LittleEndian.Uint64(data[8*slot : 8*slot+8]), version, nil
}

// slice returns data[off:off+n] with strict overflow-safe bounds checking.
func slice(data []byte, off, n uint64) ([]byte, error) {
	if off > uint64(len(data)) || n > uint64(len(data))-off {
		return nil, fmt.Errorf("out of bounds: offset %#x length %d (file size %d)", off, n, len(data))
	}
	return data[off : off+n], nil
}

// nodeAt returns header and payload of the node at off.
func nodeAt(data []byte, off uint64) (nodeHeader, []byte, error) {
	if off < fileHeaderSize || off&7 != 0 {
		return nodeHeader{}, nil, fmt.Errorf("node at %#x: invalid offset (must be >= %d and 8-byte aligned)", off, fileHeaderSize)
	}
	hdrBytes, err := slice(data, off, nodeHeaderSize)
	if err != nil {
		return nodeHeader{}, nil, err
	}
	h, err := parseNodeHeader(hdrBytes)
	if err != nil {
		return nodeHeader{}, nil, fmt.Errorf("node at %#x: %w", off, err)
	}
	var need uint64
	switch h.wtype {
	case wtypeBits:
		if h.width > 64 && h.size != 0 {
			return nodeHeader{}, nil, fmt.Errorf("node at %#x: invalid bit width %d", off, h.width)
		}
		need = (uint64(h.size)*uint64(h.width) + 7) / 8
	case wtypeMultiply:
		// Width 0 with size > 0 is legal for ArrayStringShort (nullable: all
		// NULL, non-nullable: all empty strings); integer/multiply readers
		// enforce their own non-zero width requirements below.
		if h.width > 64 && h.size != 0 {
			return nodeHeader{}, nil, fmt.Errorf("node at %#x: invalid multiply width %d", off, h.width)
		}
		need = uint64(h.size) * uint64(h.width)
	case wtypeIgnore:
		need = uint64(h.size)
	default:
		return nodeHeader{}, nil, fmt.Errorf("node at %#x: unsupported wtype %d", off, h.wtype)
	}
	payload, err := slice(data, off+nodeHeaderSize, need)
	if err != nil {
		return nodeHeader{}, nil, fmt.Errorf("node at %#x payload: %w", off, err)
	}
	return h, payload, nil
}

// readBitsElem reads element i from a wtypeBits payload.
func readBitsElem(payload []byte, i uint64, width uint8) (uint64, error) {
	switch width {
	case 0:
		return 0, nil
	case 1, 2, 4:
		perByte := uint64(8 / width)
		byteIdx := i / perByte
		if byteIdx >= uint64(len(payload)) {
			return 0, fmt.Errorf("bit element %d out of bounds", i)
		}
		shift := uint((i % perByte) * uint64(width))
		mask := uint64(1<<width) - 1
		return (uint64(payload[byteIdx]) >> shift) & mask, nil
	case 8, 16, 32, 64:
		byteWidth := uint64(width / 8)
		if i >= uint64(len(payload))/byteWidth {
			return 0, fmt.Errorf("bit element %d out of bounds", i)
		}
		off := i * byteWidth
		switch width {
		case 8:
			return uint64(payload[off]), nil
		case 16:
			return uint64(binary.LittleEndian.Uint16(payload[off : off+2])), nil
		case 32:
			return uint64(binary.LittleEndian.Uint32(payload[off : off+4])), nil
		default:
			return binary.LittleEndian.Uint64(payload[off : off+8]), nil
		}
	default:
		return 0, fmt.Errorf("invalid bit width %d", width)
	}
}

// readMultiplyElem returns element i of a wtypeMultiply array as raw bytes.
func readMultiplyElem(payload []byte, i uint64, width uint8) ([]byte, error) {
	w := uint64(width)
	if w == 0 {
		return nil, errors.New("multiply width is zero")
	}
	if i >= uint64(len(payload))/w {
		return nil, fmt.Errorf("multiply element %d out of bounds", i)
	}
	off := i * w
	return payload[off : off+w], nil
}

func multiplyElemUint(payload []byte, i uint64, width uint8) (uint64, error) {
	slot, err := readMultiplyElem(payload, i, width)
	if err != nil {
		return 0, err
	}
	switch len(slot) {
	case 1:
		return uint64(slot[0]), nil
	case 2:
		return uint64(binary.LittleEndian.Uint16(slot)), nil
	case 4:
		return uint64(binary.LittleEndian.Uint32(slot)), nil
	case 8:
		return binary.LittleEndian.Uint64(slot), nil
	default:
		return 0, fmt.Errorf("unsupported multiply width %d", len(slot))
	}
}

const maxZeroWidthBitsElems = 65536

var errArrayLimitExceeded = errors.New("list element budget exceeded")

var errSliceBudgetExceeded = errors.New("allocation element budget exceeded")

// readArray reads a leaf array of unsigned integers. Inner nodes are rejected.
func readArray(data []byte, off uint64) ([]uint64, error) {
	return readArrayB(data, off, nil)
}

func readArrayB(data []byte, off uint64, b *parseBudget) ([]uint64, error) {
	return readNodeElemsPrefixB(data, off, false, 0, false, b)
}

// readArrayPrefix reads up to limit elements from a leaf integer array. When
// strict is true, an array whose declared size exceeds limit is rejected
// before allocating.
func readArrayPrefix(data []byte, off uint64, limit uint64, strict bool) ([]uint64, error) {
	return readArrayPrefixB(data, off, limit, strict, nil)
}

func readArrayPrefixB(data []byte, off uint64, limit uint64, strict bool, b *parseBudget) ([]uint64, error) {
	return readNodeElemsPrefixB(data, off, false, limit, strict, b)
}

// readNodeElems reads an array's integer elements; allowInner is true for
// B+ tree / cluster inner nodes.
func readNodeElems(data []byte, off uint64, allowInner bool) ([]uint64, error) {
	return readNodeElemsB(data, off, allowInner, nil)
}

func readNodeElemsB(data []byte, off uint64, allowInner bool, b *parseBudget) ([]uint64, error) {
	return readNodeElemsPrefixB(data, off, allowInner, 0, false, b)
}

// readNodeElemsPrefix reads up to limit elements (all elements when limit == 0)
// from an integer array node. When strict is true and limit > 0, declaring more
// than limit elements returns an error before any slice allocation.
func readNodeElemsPrefix(data []byte, off uint64, allowInner bool, limit uint64, strict bool) ([]uint64, error) {
	return readNodeElemsPrefixB(data, off, allowInner, limit, strict, nil)
}

func readNodeElemsPrefixB(data []byte, off uint64, allowInner bool, limit uint64, strict bool, b *parseBudget) ([]uint64, error) {
	if b == nil {
		b = newParseBudget(len(data))
	}
	if off == 0 {
		return nil, errors.New("null array reference")
	}
	h, payload, err := nodeAt(data, off)
	if err != nil {
		return nil, err
	}
	if h.inner && !allowInner {
		return nil, fmt.Errorf("array at %#x is an inner node", off)
	}
	switch h.wtype {
	case wtypeBits:
		if h.size == 0 {
			return []uint64{}, nil
		}
		if h.width == 0 {
			// Guard against crafted zero-width bit arrays declaring huge sizes
			// with zero payload bytes.
			if uint64(h.size) > uint64(len(data)) || uint64(h.size) > maxZeroWidthBitsElems {
				return nil, fmt.Errorf("array at %#x: zero-width bit array size %d exceeds limit", off, h.size)
			}
			count := uint64(h.size)
			if limit > 0 {
				if strict && count > limit {
					return nil, fmt.Errorf("array at %#x: size %d exceeds limit %d: %w", off, count, limit, errArrayLimitExceeded)
				}
				if count > limit {
					count = limit
				}
			}
			if err := b.takeSliceBytes(count * uint64(unsafe.Sizeof(uint64(0)))); err != nil {
				return nil, fmt.Errorf("array at %#x: %w", off, err)
			}
			return make([]uint64, count), nil
		}
		if uint64(h.size) > uint64(len(payload))*8/uint64(h.width) {
			return nil, fmt.Errorf("array at %#x: size %d exceeds payload capacity", off, h.size)
		}
		count := uint64(h.size)
		if limit > 0 {
			if strict && count > limit {
				return nil, fmt.Errorf("array at %#x: size %d exceeds limit %d: %w", off, count, limit, errArrayLimitExceeded)
			}
			if count > limit {
				count = limit
			}
		}
		if err := b.takeSliceBytes(count * uint64(unsafe.Sizeof(uint64(0)))); err != nil {
			return nil, fmt.Errorf("array at %#x: %w", off, err)
		}
		out := make([]uint64, 0, count)
		for i := uint64(0); i < count; i++ {
			v, err := readBitsElem(payload, i, h.width)
			if err != nil {
				return nil, fmt.Errorf("array at %#x: %w", off, err)
			}
			out = append(out, v)
		}
		return out, nil
	case wtypeMultiply:
		if h.size == 0 {
			return []uint64{}, nil
		}
		// clamp capacity to avoid huge allocations on corrupt headers
		if h.width == 0 || uint64(h.size) > uint64(len(payload))/uint64(h.width) {
			return nil, fmt.Errorf("array at %#x: size %d exceeds payload capacity", off, h.size)
		}
		count := uint64(h.size)
		if limit > 0 {
			if strict && count > limit {
				return nil, fmt.Errorf("array at %#x: size %d exceeds limit %d: %w", off, count, limit, errArrayLimitExceeded)
			}
			if count > limit {
				count = limit
			}
		}
		if err := b.takeSliceBytes(count * uint64(unsafe.Sizeof(uint64(0)))); err != nil {
			return nil, fmt.Errorf("array at %#x: %w", off, err)
		}
		out := make([]uint64, 0, count)
		for i := uint64(0); i < count; i++ {
			v, err := multiplyElemUint(payload, i, h.width)
			if err != nil {
				return nil, fmt.Errorf("array at %#x: %w", off, err)
			}
			out = append(out, v)
		}
		return out, nil
	case wtypeIgnore:
		return nil, fmt.Errorf("array at %#x: raw byte node is not an integer array", off)
	default:
		return nil, fmt.Errorf("array at %#x: unsupported wtype %d", off, h.wtype)
	}
}

// decodeShortString decodes a Realm short-string slot: the last byte is the
// "tail" count (slot_width - string_len - 1). For nullable short strings,
// tail == slot_width encodes NULL.
func decodeShortString(slot []byte, nullable bool) (string, bool, error) {
	if len(slot) == 0 {
		return "", false, errors.New("empty short string slot")
	}
	tail := uint64(slot[len(slot)-1])
	if tail == uint64(len(slot)) {
		if nullable {
			return "", true, nil
		}
		return "", false, fmt.Errorf("invalid short string tail %d for slot width %d", tail, len(slot))
	}
	if tail > uint64(len(slot)) {
		return "", false, fmt.Errorf("invalid short string tail %d for slot width %d", tail, len(slot))
	}
	n := uint64(len(slot)) - 1 - tail
	return string(slot[:n]), false, nil
}

// decodeColKey extracts index, type, and attributes from a spec ColKey (keys.hpp).
func decodeColKey(v uint64) (index uint16, typ ColumnType, attr ColumnAttr) {
	return uint16(v & 0xFFFF), ColumnType((v >> 16) & 0x3F), ColumnAttr((v >> 22) & 0xFF)
}
