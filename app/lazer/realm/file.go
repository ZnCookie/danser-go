package realm

import (
	"errors"
	"fmt"
	"io"
	"math/bits"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxRealmFileSize   = 2 << 30 // 2 GiB safety limit
	maxOpenRetries     = 5
	maxClusterLeafRows = 4096
	maxTotalRowsCap    = 4_000_000
	maxListBudgetCap   = 4_000_000
	minListBudgetFloor = 65536
)

func defaultListBudget(dataLen int) int {
	budget := dataLen / 16
	if budget < minListBudgetFloor {
		budget = minListBudgetFloor
	}
	if budget > maxListBudgetCap {
		budget = maxListBudgetCap
	}
	return budget
}

// File is a read-only parsed Realm database.
type File struct {
	data        []byte
	topRef      uint64
	Version     uint8
	tables      []*Table
	tableByName map[string]*Table
	totalRows   uint64
	listBudget  atomic.Int64
	// parseBudget is shared by parseGroup/parseTable and lazily decoded columns.
	// Its atomic counters and mutex-protected refCache are safe for concurrent use.
	parseBudget *parseBudget
}

// Open reads a Realm file from disk without modifying it. If a live writer
// commits while the file is being read (header or size changes), Open retries
// up to five times before failing.
func Open(path string) (*File, error) {
	return openWithReader(path, readStableSnapshot)
}

type snapshotReader func(path string) ([]byte, [fileHeaderSize]byte, bool, error)

func openWithReader(path string, readSnapshot snapshotReader) (*File, error) {
	var lastErr error
	for attempt := 0; attempt <= maxOpenRetries; attempt++ {
		data, hdr, retry, err := readSnapshot(path)
		if err == nil {
			f, parseErr := FromBytes(data)
			if parseErr == nil {
				return f, nil
			}
			if snapshotChanged(path, len(data), hdr) && attempt < maxOpenRetries {
				lastErr = parseErr
				time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
				continue
			}
			return nil, parseErr
		}
		if !retry {
			return nil, err
		}
		lastErr = err
		if attempt < maxOpenRetries {
			time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
		}
	}
	return nil, lastErr
}

func snapshotChanged(path string, prevSize int, prevHdr [fileHeaderSize]byte) bool {
	f, err := openReadOnly(path)
	if err != nil {
		return false
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.Size() != int64(prevSize) {
		return true
	}
	var curHdr [fileHeaderSize]byte
	if _, err := f.ReadAt(curHdr[:], 0); err != nil {
		return true
	}
	return curHdr != prevHdr
}

func readStableSnapshot(path string) (data []byte, hdr [fileHeaderSize]byte, retry bool, err error) {
	return readStableSnapshotWith(path, nil)
}

// readStableSnapshotWith is readStableSnapshot with an optional hook that runs
// after the header bytes are read and before they are validated. Tests use it
// to simulate a concurrent writer rewriting the file at that point.
func readStableSnapshotWith(path string, afterHeaderRead func()) (data []byte, hdr [fileHeaderSize]byte, retry bool, err error) {
	f, err := openReadOnly(path)
	if err != nil {
		return nil, hdr, false, err
	}
	defer f.Close()

	info1, err := f.Stat()
	if err != nil {
		return nil, hdr, false, err
	}
	if !info1.Mode().IsRegular() {
		return nil, hdr, false, fmt.Errorf("realm path %q is not a regular file", path)
	}
	size := info1.Size()
	if err := checkRealmSnapshotSize(size); err != nil {
		return nil, hdr, false, err
	}

	var hdr1 [fileHeaderSize]byte
	if _, err := io.ReadFull(f, hdr1[:]); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return nil, hdr, true, fmt.Errorf("realm file changed while reading header: %w", err)
		}
		return nil, hdr, false, err
	}
	if afterHeaderRead != nil {
		afterHeaderRead()
	}
	// Validate the Realm magic and active format version before sizing the
	// snapshot buffer so a non-Realm or unsupported file cannot force a large
	// allocation. A header that changed since it was read may be the result of
	// a live writer replacing the file, so retry once the snapshot settles;
	// an unchanged invalid header is a terminal error.
	if _, _, err := parseFileHeader(hdr1[:]); err != nil {
		if snapshotChanged(path, int(size), hdr1) {
			return nil, hdr, true, fmt.Errorf("realm header changed while reading %q: %w", path, err)
		}
		return nil, hdr, false, fmt.Errorf("invalid realm header in %q: %w", path, err)
	}

	data = make([]byte, size)
	copy(data[:fileHeaderSize], hdr1[:])
	if size > fileHeaderSize {
		if _, err := io.ReadFull(f, data[fileHeaderSize:]); err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
				return nil, hdr, true, fmt.Errorf("realm file truncated while reading: %w", err)
			}
			return nil, hdr, false, err
		}
	}

	info2, err := f.Stat()
	if err != nil {
		return nil, hdr, false, err
	}
	var hdr2 [fileHeaderSize]byte
	if _, err := f.ReadAt(hdr2[:], 0); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return nil, hdr, true, fmt.Errorf("realm file changed while re-reading header: %w", err)
		}
		return nil, hdr, false, err
	}
	if info2.Size() != size || hdr1 != hdr2 {
		return nil, hdr, true, fmt.Errorf("realm file %q changed concurrently during read", path)
	}
	return data, hdr1, false, nil
}

// checkRealmSnapshotSize validates a Realm file size before allocating the
// snapshot buffer, without requiring the allocation itself.
func checkRealmSnapshotSize(size int64) error {
	if size < fileHeaderSize {
		return fmt.Errorf("file too small (%d bytes, need %d)", size, fileHeaderSize)
	}
	if size > maxRealmFileSize {
		return fmt.Errorf("realm file too large (%d bytes, max %d)", size, maxRealmFileSize)
	}
	return nil
}

// FromBytes parses a Realm database from an in-memory byte slice.
func FromBytes(data []byte) (*File, error) {
	topRef, version, err := parseFileHeader(data)
	if err != nil {
		return nil, err
	}
	f := &File{data: data, topRef: topRef, Version: version, tableByName: make(map[string]*Table)}
	f.listBudget.Store(int64(defaultListBudget(len(data))))
	f.parseBudget = newParseBudget(len(data))
	if err := f.parseGroup(); err != nil {
		return nil, err
	}
	return f, nil
}

// Tables returns all parsed tables in group order.
func (f *File) Tables() []*Table { return f.tables }

// Table returns a table by name (e.g. "class_BeatmapSet"), or nil.
func (f *File) Table(name string) *Table { return f.tableByName[name] }

// ResolveLink resolves an ObjKey (as stored in link columns and link lists) in
// the named table. ObjKeys are row keys, not dense 0-based positions: deletions
// leave gaps, so a valid ObjKey can exceed or skip dense indices.
func (f *File) ResolveLink(tableName string, key uint64) (Row, error) {
	t := f.Table(tableName)
	if t == nil {
		return Row{}, fmt.Errorf("linked table %q not found", tableName)
	}
	return t.RowByKey(key)
}

func (f *File) parseGroup() error {
	group, err := readArrayB(f.data, f.topRef, f.parseBudget)
	if err != nil {
		return fmt.Errorf("read group: %w", err)
	}
	if len(group) < 2 {
		return fmt.Errorf("group array too small (%d entries)", len(group))
	}
	names, err := readStringLeafModeLimitB(f.data, group[0], false, false, 0, false, f.parseBudget)
	if err != nil {
		return fmt.Errorf("read table names: %w", err)
	}
	refs, err := readArrayB(f.data, group[1], f.parseBudget)
	if err != nil {
		return fmt.Errorf("read table refs: %w", err)
	}
	count := len(names)
	if len(refs) < count {
		count = len(refs)
	}
	seenTableRefs := make(map[uint64]struct{}, count)
	for i := 0; i < count; i++ {
		name, ok := names[i].String()
		if !ok || name == "" {
			continue
		}
		if refs[i] == 0 {
			continue
		}
		if _, seen := seenTableRefs[refs[i]]; seen {
			return fmt.Errorf("duplicate table reference %#x for %q", refs[i], name)
		}
		if _, exists := f.tableByName[name]; exists {
			return fmt.Errorf("duplicate table name %q", name)
		}
		seenTableRefs[refs[i]] = struct{}{}
		t, err := f.parseTable(name, refs[i])
		if err != nil {
			return fmt.Errorf("table %q: %w", name, err)
		}
		f.tables = append(f.tables, t)
		f.tableByName[name] = t
	}
	return nil
}

// Column describes a single table column and its cluster slot index.
type Column struct {
	Name      string
	Type      ColumnType
	Attr      ColumnAttr
	LeafIndex uint16
}

type rowLoc struct {
	cluster uint64 // file offset of the cluster leaf node
	index   uint64 // 0-based row index inside that cluster
}

type cacheKey struct {
	cluster uint64
	col     int
}

// Table is a read-only Realm table accessor.
type Table struct {
	Name        string
	Columns     []Column
	file        *File
	locations   []rowLoc
	keys        []uint64       // real ObjKey per dense row, in cluster-tree order
	keyToDense  map[uint64]int // ObjKey -> index in locations
	clusterRows map[uint64]int // cluster leaf ref -> number of rows in that cluster
	colIndex    map[string]int
	mu          sync.Mutex
	cache       map[cacheKey][]Value
}

// RowCount returns the number of rows in the table.
func (t *Table) RowCount() int { return len(t.locations) }

// ColumnIndex returns the index of a named column, or -1.
func (t *Table) ColumnIndex(name string) int {
	if i, ok := t.colIndex[name]; ok {
		return i
	}
	return -1
}

func (f *File) parseTable(name string, tableRef uint64) (*Table, error) {
	top, err := readArrayB(f.data, tableRef, f.parseBudget)
	if err != nil {
		return nil, fmt.Errorf("read table top: %w", err)
	}
	if len(top) < 3 {
		return nil, fmt.Errorf("table top too small (%d entries)", len(top))
	}
	specRef := top[0]
	clusterRoot := top[2]
	spec, err := readArrayB(f.data, specRef, f.parseBudget)
	if err != nil {
		return nil, fmt.Errorf("read spec: %w", err)
	}
	if len(spec) < 6 {
		return nil, fmt.Errorf("spec too small (%d entries)", len(spec))
	}
	typeInts, err := readArrayB(f.data, spec[0], f.parseBudget)
	if err != nil {
		return nil, fmt.Errorf("read spec types: %w", err)
	}
	attrInts, err := readArrayB(f.data, spec[2], f.parseBudget)
	if err != nil {
		return nil, fmt.Errorf("read spec attrs: %w", err)
	}
	keyInts, err := readArrayB(f.data, spec[5], f.parseBudget)
	if err != nil {
		return nil, fmt.Errorf("read spec keys: %w", err)
	}
	nameVals, err := readStringLeafModeLimitB(f.data, spec[1], false, false, 0, false, f.parseBudget)
	if err != nil {
		return nil, fmt.Errorf("read spec column names: %w", err)
	}
	if len(typeInts) != len(keyInts) {
		return nil, fmt.Errorf("spec type/key count mismatch (%d vs %d)", len(typeInts), len(keyInts))
	}
	if len(attrInts) < len(typeInts) {
		return nil, fmt.Errorf("spec type/attr count mismatch (%d vs %d)", len(typeInts), len(attrInts))
	}
	t := &Table{
		Name:        name,
		file:        f,
		colIndex:    make(map[string]int, len(typeInts)),
		keyToDense:  make(map[uint64]int),
		clusterRows: make(map[uint64]int),
		cache:       make(map[cacheKey][]Value),
	}
	namePos := 0
	for i, ti := range typeInts {
		if ti > 0x3F {
			return nil, fmt.Errorf("column %d has invalid type code %d", i, ti)
		}
		leafIdx, keyType, _ := decodeColKey(keyInts[i])
		typ := ColumnType(ti)
		if keyType != typ {
			return nil, fmt.Errorf("column %d type mismatch: spec=%s colkey=%s", i, typ, keyType)
		}
		attr := ColumnAttr(attrInts[i])
		colName := ""
		if typ != TypeBackLink {
			if namePos < len(nameVals) {
				colName, _ = nameVals[namePos].String()
			}
			namePos++
		}
		col := Column{Name: colName, Type: typ, Attr: attr, LeafIndex: leafIdx}
		t.Columns = append(t.Columns, col)
		if colName != "" {
			t.colIndex[colName] = len(t.Columns) - 1
		}
	}
	if clusterRoot == 0 {
		return t, nil
	}
	visited := make(map[uint64]struct{})
	if err := f.collectRows(t, clusterRoot, 0, 0, visited); err != nil {
		return nil, fmt.Errorf("read cluster tree: %w", err)
	}
	return t, nil
}

// clusterNodeShift is ClusterNode::node_shift_factor (8 when REALM_MAX_BPNODE_SIZE
// > 256, which is what produces cluster leaves of up to ~256 rows).
const clusterNodeShift = 8

// collectRows walks a ClusterTree node following ClusterNodeInner::traverse.
// keyOffset is the accumulated m_offset of the subtree rooted at ref; a row's
// real ObjKey is keyOffset + relativeKey.
func (f *File) collectRows(t *Table, ref uint64, keyOffset uint64, depth int, visited map[uint64]struct{}) error {
	if depth > 24 {
		return fmt.Errorf("cluster tree too deep at %#x", ref)
	}
	if _, seen := visited[ref]; seen {
		return fmt.Errorf("duplicate cluster tree node reference at %#x", ref)
	}
	visited[ref] = struct{}{}
	h, _, err := nodeAt(f.data, ref)
	if err != nil {
		return err
	}
	if h.inner {
		elems, err := readNodeElemsB(f.data, ref, true, f.parseBudget)
		if err != nil {
			return err
		}
		if len(elems) == 0 {
			return nil
		}
		// Inner cluster node: [key_ref (0), sub_tree_depth (1), sub_tree_size (2), child0, ...]
		if len(elems) < 3 {
			return fmt.Errorf("inner cluster node at %#x has too few elements (%d)", ref, len(elems))
		}
		if elems[0]&1 != 0 {
			return fmt.Errorf("inner cluster node at %#x has tagged integer in keys_ref slot", ref)
		}
		if elems[1]&1 == 0 {
			return fmt.Errorf("inner cluster node at %#x has untagged sub_tree_depth %#x", ref, elems[1])
		}
		hasKeys := elems[0] != 0
		var keys []uint64
		if hasKeys {
			keys, err = readArrayB(f.data, elems[0], f.parseBudget)
			if err != nil {
				return fmt.Errorf("inner cluster keys: %w", err)
			}
		}
		subDepth := elems[1] >> 1
		if !hasKeys && subDepth >= 8 && len(elems) > 4 {
			return fmt.Errorf("inner cluster node at %#x has excessive shift depth %d", ref, subDepth)
		}
		shift := subDepth * clusterNodeShift
		for i := 3; i < len(elems); i++ {
			ci := i - 3
			child := elems[i]
			if child == 0 {
				continue
			}
			var childOff uint64
			if hasKeys {
				if ci >= len(keys) {
					return fmt.Errorf("inner cluster keys length %d < child index %d", len(keys), ci)
				}
				childOff = keys[ci]
			} else if ci != 0 {
				if shift >= 64 || bits.Len64(uint64(ci))+int(shift) > 64 {
					return fmt.Errorf("inner cluster node at %#x child offset overflow (shift=%d, index=%d)", ref, shift, ci)
				}
				childOff = uint64(ci) << uint(shift)
			}
			nextOff, carry := bits.Add64(keyOffset, childOff, 0)
			if carry != 0 {
				return fmt.Errorf("inner cluster node at %#x key offset overflow", ref)
			}
			if err := f.collectRows(t, child, nextOff, depth+1, visited); err != nil {
				return err
			}
		}
		return nil
	}
	cluster, err := readArrayB(f.data, ref, f.parseBudget)
	if err != nil {
		return err
	}
	if len(cluster) == 0 {
		return nil
	}
	head := cluster[0]
	var rows uint64
	maxTotalRows := uint64(len(f.data)) / 8
	smallFloor := uint64(len(f.data))
	if smallFloor > 64 {
		smallFloor = 64
	}
	if maxTotalRows < smallFloor {
		maxTotalRows = smallFloor
	}
	if maxTotalRows > maxTotalRowsCap {
		maxTotalRows = maxTotalRowsCap
	}
	if head&1 != 0 {
		// Compact cluster form: tagged size in element 0, relative keys are 0..rows-1.
		rows = head >> 1
		if rows > maxClusterLeafRows || rows > maxTotalRows || f.totalRows > maxTotalRows-rows {
			return fmt.Errorf("cluster at %#x has implausible row count %d", ref, rows)
		}
		for i := uint64(0); i < rows; i++ {
			objKey, carry := bits.Add64(keyOffset, i, 0)
			if carry != 0 {
				return fmt.Errorf("cluster at %#x ObjKey overflow", ref)
			}
			t.appendRow(rowLoc{cluster: ref, index: i}, objKey)
		}
	} else if head != 0 {
		// General form: element 0 is a ref to the relative key array.
		keys, err := readArrayPrefixB(f.data, head, maxClusterLeafRows, true, f.parseBudget)
		if err != nil {
			return fmt.Errorf("cluster keys: %w", err)
		}
		rows = uint64(len(keys))
		if rows > maxClusterLeafRows || rows > maxTotalRows || f.totalRows > maxTotalRows-rows {
			return fmt.Errorf("cluster at %#x has implausible row count %d", ref, rows)
		}
		for i := 0; i < len(keys); i++ {
			objKey, carry := bits.Add64(keyOffset, keys[i], 0)
			if carry != 0 {
				return fmt.Errorf("cluster at %#x ObjKey overflow", ref)
			}
			t.appendRow(rowLoc{cluster: ref, index: uint64(i)}, objKey)
		}
	}
	f.totalRows += rows
	t.clusterRows[ref] = int(rows)
	return nil
}

func (t *Table) appendRow(loc rowLoc, objKey uint64) {
	dense := len(t.locations)
	t.locations = append(t.locations, loc)
	t.keys = append(t.keys, objKey)
	if _, exists := t.keyToDense[objKey]; !exists {
		t.keyToDense[objKey] = dense
	}
}

func (t *Table) columnValues(f *File, cluster uint64, colIdx int) ([]Value, error) {
	key := cacheKey{cluster: cluster, col: colIdx}
	t.mu.Lock()
	if vals, ok := t.cache[key]; ok {
		t.mu.Unlock()
		return vals, nil
	}
	t.mu.Unlock()

	clusterArr, err := readArrayB(f.data, cluster, f.parseBudget)
	if err != nil {
		return nil, fmt.Errorf("column %q: %w", t.Columns[colIdx].Name, err)
	}
	col := t.Columns[colIdx]
	slotIdx := uint64(col.LeafIndex) + 1
	var slotRef uint64
	if slotIdx < uint64(len(clusterArr)) {
		slotRef = clusterArr[slotIdx]
	}
	clusterRowCount := t.clusterRows[cluster]
	if clusterRowCount <= 0 {
		// Fallback for manually constructed Table values without clusterRows.
		clusterRowCount = len(t.locations)
	}
	b := f.parseBudget
	if b == nil {
		b = newParseBudget(len(f.data))
	}
	values, err := decodeColumnBudgetB(f.data, slotRef, col, clusterRowCount, &f.listBudget, b)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	t.cache[key] = values
	t.mu.Unlock()
	return values, nil
}

// ErrColumnNotFound is wrapped by Row.Get when a named column does not exist in
// the table spec. It distinguishes structural schema/fixture absence from a
// decode failure on a present column: callers may treat it as an absent optional
// value rather than a corrupt database.
var ErrColumnNotFound = errors.New("realm column not found")

// Row is a lazy read-only single row accessor for one table. Columns are
// decoded and cached per (cluster, column) only when accessed via Get.
type Row struct {
	table *Table
	loc   rowLoc
}

// RowByKey returns the row identified by its Realm ObjKey (link value).
func (t *Table) RowByKey(key uint64) (Row, error) {
	idx, ok := t.keyToDense[key]
	if !ok {
		return Row{}, fmt.Errorf("ObjKey %d not found in %q (%d rows)", key, t.Name, t.RowCount())
	}
	return t.Row(idx)
}

// Row returns the row at dense position idx (0-based over non-deleted rows).
func (t *Table) Row(idx int) (Row, error) {
	if idx < 0 || idx >= len(t.locations) {
		return Row{}, fmt.Errorf("row index %d out of range (%d rows)", idx, len(t.locations))
	}
	return Row{table: t, loc: t.locations[idx]}, nil
}

// ColumnAttr returns a named column's schema attributes and whether the column
// exists in the table spec.
func (r Row) ColumnAttr(name string) (ColumnAttr, bool) {
	if r.table == nil {
		return 0, false
	}
	idx := r.table.ColumnIndex(name)
	if idx < 0 {
		return 0, false
	}
	return r.table.Columns[idx].Attr, true
}

// Get returns a named column's decoded value.
func (r Row) Get(name string) (Value, error) {
	if r.table == nil {
		return nullValue(), errors.New("row is empty")
	}
	idx := r.table.ColumnIndex(name)
	if idx < 0 {
		return nullValue(), fmt.Errorf("column %q not found in %q: %w", name, r.table.Name, ErrColumnNotFound)
	}
	colVals, err := r.table.columnValues(r.table.file, r.loc.cluster, idx)
	if err != nil {
		return nullValue(), err
	}
	if colVals == nil || r.loc.index >= uint64(len(colVals)) {
		return nullValue(), nil
	}
	v := colVals[r.loc.index]
	if v.Kind == KindList && v.List != nil {
		v.List = slices.Clone(v.List)
	}
	return v, nil
}

func (r Row) String(name string) (string, error) {
	v, err := r.Get(name)
	if err != nil {
		return "", err
	}
	if s, ok := v.String(); ok {
		return s, nil
	}
	return "", fmt.Errorf("column %q is %s, not a string", name, kindName(v.Kind))
}

func (r Row) Int64(name string) (int64, error) {
	v, err := r.Get(name)
	if err != nil {
		return 0, err
	}
	switch v.Kind {
	case KindInt, KindTimestamp, KindLink:
		return v.I, nil
	default:
		return 0, fmt.Errorf("column %q is %s, not an integer", name, kindName(v.Kind))
	}
}

func (r Row) Bool(name string) (bool, error) {
	v, err := r.Get(name)
	if err != nil {
		return false, err
	}
	if b, ok := v.Bool(); ok {
		return b, nil
	}
	return false, fmt.Errorf("column %q is %s, not a bool", name, kindName(v.Kind))
}

func (r Row) Float(name string) (float64, error) {
	v, err := r.Get(name)
	if err != nil {
		return 0, err
	}
	if f, ok := v.Float(); ok {
		return f, nil
	}
	return 0, fmt.Errorf("column %q is %s, not a float", name, kindName(v.Kind))
}

func (r Row) Link(name string) (uint64, error) {
	v, err := r.Get(name)
	if err != nil {
		return 0, err
	}
	if l, ok := v.Link(); ok {
		return l, nil
	}
	return 0, fmt.Errorf("column %q is %s, not a link", name, kindName(v.Kind))
}

func (r Row) Timestamp(name string) (time.Time, bool, error) {
	v, err := r.Get(name)
	if err != nil {
		return time.Time{}, false, err
	}
	if tm, ok := v.Timestamp(); ok {
		return tm, true, nil
	}
	if v.IsNull() {
		return time.Time{}, false, nil
	}
	return time.Time{}, false, fmt.Errorf("column %q is %s, not a timestamp", name, kindName(v.Kind))
}

func (r Row) List(name string) ([]Value, error) {
	v, err := r.Get(name)
	if err != nil {
		return nil, err
	}
	if v.Kind == KindList {
		return v.List, nil
	}
	if v.IsNull() {
		return nil, nil
	}
	return nil, fmt.Errorf("column %q is %s, not a list", name, kindName(v.Kind))
}

func kindName(k Kind) string {
	switch k {
	case KindNull:
		return "Null"
	case KindInt:
		return "Int"
	case KindBool:
		return "Bool"
	case KindFloat:
		return "Float"
	case KindString:
		return "String"
	case KindLink:
		return "Link"
	case KindTimestamp:
		return "Timestamp"
	case KindUUID:
		return "UUID"
	case KindList:
		return "List"
	default:
		return "Unknown"
	}
}
