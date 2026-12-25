package realm

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// File is a read-only parsed Realm database.
type File struct {
	data        []byte
	topRef      uint64
	Version     uint8
	tables      []*Table
	tableByName map[string]*Table
}

// Open reads a Realm file from disk without modifying it.
func Open(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return FromBytes(data)
}

// FromBytes parses a Realm database from an in-memory byte slice.
func FromBytes(data []byte) (*File, error) {
	topRef, version, err := parseFileHeader(data)
	if err != nil {
		return nil, err
	}
	f := &File{data: data, topRef: topRef, Version: version, tableByName: make(map[string]*Table)}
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
	group, err := readArray(f.data, f.topRef)
	if err != nil {
		return fmt.Errorf("read group: %w", err)
	}
	if len(group) < 2 {
		return fmt.Errorf("group array too small (%d entries)", len(group))
	}
	names, err := readStringLeaf(f.data, group[0], false)
	if err != nil {
		return fmt.Errorf("read table names: %w", err)
	}
	refs, err := readArray(f.data, group[1])
	if err != nil {
		return fmt.Errorf("read table refs: %w", err)
	}
	count := len(names)
	if len(refs) < count {
		count = len(refs)
	}
	for i := 0; i < count; i++ {
		name, ok := names[i].String()
		if !ok || name == "" {
			continue
		}
		if refs[i] == 0 {
			continue
		}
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
	top, err := readArray(f.data, tableRef)
	if err != nil {
		return nil, fmt.Errorf("read table top: %w", err)
	}
	if len(top) < 3 {
		return nil, fmt.Errorf("table top too small (%d entries)", len(top))
	}
	specRef := top[0]
	clusterRoot := top[2]
	spec, err := readArray(f.data, specRef)
	if err != nil {
		return nil, fmt.Errorf("read spec: %w", err)
	}
	if len(spec) < 6 {
		return nil, fmt.Errorf("spec too small (%d entries)", len(spec))
	}
	typeInts, err := readArray(f.data, spec[0])
	if err != nil {
		return nil, fmt.Errorf("read spec types: %w", err)
	}
	attrInts, err := readArray(f.data, spec[2])
	if err != nil {
		return nil, fmt.Errorf("read spec attrs: %w", err)
	}
	keyInts, err := readArray(f.data, spec[5])
	if err != nil {
		return nil, fmt.Errorf("read spec keys: %w", err)
	}
	nameVals, err := readStringLeaf(f.data, spec[1], false)
	if err != nil {
		return nil, fmt.Errorf("read spec column names: %w", err)
	}
	if len(typeInts) != len(keyInts) {
		return nil, fmt.Errorf("spec type/key count mismatch (%d vs %d)", len(typeInts), len(keyInts))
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
		leafIdx, keyType, _ := decodeColKey(keyInts[i])
		typ := ColumnType(ti)
		if i < len(keyInts) && keyType != typ {
			return nil, fmt.Errorf("column %d type mismatch: spec=%s colkey=%s", i, typ, keyType)
		}
		attr := ColumnAttr(0)
		if i < len(attrInts) {
			attr = ColumnAttr(attrInts[i])
		}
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
		elems, err := readNodeElems(f.data, ref, true)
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
		hasKeys := elems[0] != 0
		var keys []uint64
		if hasKeys {
			keys, err = readArray(f.data, elems[0])
			if err != nil {
				return fmt.Errorf("inner cluster keys: %w", err)
			}
		}
		shift := (elems[1] >> 1) * clusterNodeShift
		if !hasKeys && shift >= 64 && len(elems) > 4 {
			return fmt.Errorf("inner cluster node at %#x has excessive shift %d", ref, shift)
		}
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
			} else {
				childOff = uint64(ci) << uint(shift)
			}
			if err := f.collectRows(t, child, keyOffset+childOff, depth+1, visited); err != nil {
				return err
			}
		}
		return nil
	}
	cluster, err := readArray(f.data, ref)
	if err != nil {
		return err
	}
	if len(cluster) == 0 {
		return nil
	}
	head := cluster[0]
	var rows uint64
	maxRows := uint64(len(f.data))
	if head&1 != 0 {
		// Compact cluster form: tagged size in element 0, relative keys are 0..rows-1.
		rows = head >> 1
		if rows > maxRows || uint64(len(t.locations)) > maxRows-rows {
			return fmt.Errorf("cluster at %#x has implausible row count %d", ref, rows)
		}
		for i := uint64(0); i < rows; i++ {
			t.appendRow(rowLoc{cluster: ref, index: i}, keyOffset+i)
		}
	} else if head != 0 {
		// General form: element 0 is a ref to the relative key array.
		keys, err := readArray(f.data, head)
		if err != nil {
			return fmt.Errorf("cluster keys: %w", err)
		}
		rows = uint64(len(keys))
		if rows > maxRows || uint64(len(t.locations)) > maxRows-rows {
			return fmt.Errorf("cluster at %#x has implausible row count %d", ref, rows)
		}
		for i := 0; i < len(keys); i++ {
			t.appendRow(rowLoc{cluster: ref, index: uint64(i)}, keyOffset+keys[i])
		}
	}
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

	clusterArr, err := readArray(f.data, cluster)
	if err != nil {
		return nil, err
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
	values, err := decodeColumn(f.data, slotRef, col, clusterRowCount)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	t.cache[key] = values
	t.mu.Unlock()
	return values, nil
}

// Row is a read-only single row accessor for one table.
type Row struct {
	table  *Table
	values []Value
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
	loc := t.locations[idx]
	vals := make([]Value, len(t.Columns))
	for ci := range t.Columns {
		colVals, err := t.columnValues(t.file, loc.cluster, ci)
		if err != nil {
			return Row{}, fmt.Errorf("column %q: %w", t.Columns[ci].Name, err)
		}
		if loc.index < uint64(len(colVals)) {
			vals[ci] = colVals[loc.index]
		}
	}
	return Row{table: t, values: vals}, nil
}

// Get returns a named column's decoded value.
func (r Row) Get(name string) (Value, error) {
	idx := r.table.ColumnIndex(name)
	if idx < 0 {
		return nullValue(), fmt.Errorf("column %q not found in %q", name, r.table.Name)
	}
	return r.values[idx], nil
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
	case KindInt, KindTimestamp:
		return v.I, nil
	case KindLink:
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
