package ghattach

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
)

// A read-only SQLite reader just big enough for browser cookie stores: rowid
// tables, UTF-8 text, overflow pages and a pending -wal file. It keeps the
// build free of CGO and works on every GOOS/GOARCH the release matrix ships.

type sqliteDB struct {
	data   []byte
	page   int // page size
	usable int // page size minus reserved bytes
}

// openSQLite reads path and, when path-wal exists, applies its committed
// frames, so cookies a running browser has not checkpointed yet are seen.
func openSQLite(path string) (*sqliteDB, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 100 || string(data[:16]) != "SQLite format 3\x00" {
		return nil, errors.New("不是 SQLite 文件: " + path)
	}
	page := int(binary.BigEndian.Uint16(data[16:18]))
	if page == 1 {
		page = 65536
	}
	if page < 512 || page&(page-1) != 0 {
		return nil, fmt.Errorf("SQLite 页大小不对: %d", page)
	}
	if enc := binary.BigEndian.Uint32(data[56:60]); enc > 1 {
		return nil, errors.New("只支持 UTF-8 编码的 SQLite: " + path)
	}
	if wal, err := os.ReadFile(path + "-wal"); err == nil {
		data = applyWAL(data, wal, page)
	}
	return &sqliteDB{data: data, page: page, usable: page - int(data[20])}, nil
}

// applyWAL copies every frame up to the last valid commit into the image.
func applyWAL(db, wal []byte, page int) []byte {
	if len(wal) < 32 {
		return db
	}
	magic := binary.BigEndian.Uint32(wal[0:4])
	if magic&^1 != 0x377f0682 || int(binary.BigEndian.Uint32(wal[8:12])) != page {
		return db
	}
	var order binary.ByteOrder = binary.LittleEndian
	if magic&1 == 1 {
		order = binary.BigEndian
	}
	s0, s1 := walSum(order, 0, 0, wal[:24])
	if s0 != binary.BigEndian.Uint32(wal[24:28]) || s1 != binary.BigEndian.Uint32(wal[28:32]) {
		return db
	}
	salt := wal[16:24]
	type frame struct {
		pgno int
		off  int
	}
	var pending, done []frame
	size := 0
	for off := 32; off+24+page <= len(wal); off += 24 + page {
		h := wal[off : off+24]
		if string(h[8:16]) != string(salt) {
			break
		}
		s0, s1 = walSum(order, s0, s1, h[:8])
		s0, s1 = walSum(order, s0, s1, wal[off+24:off+24+page])
		if s0 != binary.BigEndian.Uint32(h[16:20]) || s1 != binary.BigEndian.Uint32(h[20:24]) {
			break
		}
		pending = append(pending, frame{int(binary.BigEndian.Uint32(h[0:4])), off + 24})
		if commit := int(binary.BigEndian.Uint32(h[4:8])); commit > 0 {
			done, pending, size = append(done, pending...), nil, commit
		}
	}
	if len(done) == 0 {
		return db
	}
	out := make([]byte, size*page)
	copy(out, db)
	for _, f := range done {
		if f.pgno >= 1 && f.pgno <= size {
			copy(out[(f.pgno-1)*page:f.pgno*page], wal[f.off:f.off+page])
		}
	}
	return out
}

func walSum(order binary.ByteOrder, s0, s1 uint32, b []byte) (uint32, uint32) {
	for i := 0; i+8 <= len(b); i += 8 {
		s0 += order.Uint32(b[i:]) + s1
		s1 += order.Uint32(b[i+4:]) + s0
	}
	return s0, s1
}

func (d *sqliteDB) pageAt(n int) ([]byte, int, error) {
	if n < 1 || n*d.page > len(d.data) {
		return nil, 0, fmt.Errorf("SQLite 页号越界: %d", n)
	}
	hdr := 0
	if n == 1 {
		hdr = 100
	}
	return d.data[(n-1)*d.page : n*d.page], hdr, nil
}

// row is one table row by column name; INTEGER PRIMARY KEY reads as the rowid.
type row map[string]any

// table returns every row of the named rowid table.
func (d *sqliteDB) table(name string) ([]row, error) {
	var root int
	var sql string
	err := d.walk(1, 0, func(rowid int64, vals []any) error {
		if len(vals) >= 5 && vals[0] == "table" && strings.EqualFold(fmt.Sprint(vals[1]), name) {
			root, _ = vals[3].(int)
			if i, ok := vals[3].(int64); ok {
				root = int(i)
			}
			sql, _ = vals[4].(string)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if root == 0 {
		return nil, errors.New("没有这张表: " + name)
	}
	cols, pk := columnsOf(sql)
	var out []row
	err = d.walk(root, 0, func(rowid int64, vals []any) error {
		r := row{}
		for i, c := range cols {
			if i < len(vals) {
				r[c] = vals[i]
			}
			if c == pk {
				r[c] = rowid
			}
		}
		out = append(out, r)
		return nil
	})
	return out, err
}

func (d *sqliteDB) walk(n, depth int, fn func(int64, []any) error) error {
	if depth > 32 {
		return errors.New("SQLite B 树太深, 文件可能损坏")
	}
	p, h, err := d.pageAt(n)
	if err != nil {
		return err
	}
	kind := p[h]
	cells := int(binary.BigEndian.Uint16(p[h+3:]))
	ptrs := h + 8
	if kind == 5 {
		ptrs = h + 12
	} else if kind != 13 {
		return fmt.Errorf("不是表页: 第 %d 页类型 %d", n, kind)
	}
	for i := 0; i < cells; i++ {
		if ptrs+2*i+2 > len(p) {
			return errors.New("SQLite 单元指针越界")
		}
		off := int(binary.BigEndian.Uint16(p[ptrs+2*i:]))
		if off+4 > len(p) {
			return errors.New("SQLite 单元越界")
		}
		if kind == 5 {
			if err := d.walk(int(binary.BigEndian.Uint32(p[off:])), depth+1, fn); err != nil {
				return err
			}
			continue
		}
		size, k := varint(p[off:])
		rowid, k2 := varint(p[off+k:])
		payload, err := d.payload(p, off+k+k2, int(size))
		if err != nil {
			return err
		}
		vals, err := record(payload)
		if err != nil {
			return err
		}
		if err := fn(int64(rowid), vals); err != nil {
			return err
		}
	}
	if kind == 5 {
		return d.walk(int(binary.BigEndian.Uint32(p[h+8:])), depth+1, fn)
	}
	return nil
}

// payload gathers a table-leaf cell's payload across overflow pages.
func (d *sqliteDB) payload(p []byte, at, size int) ([]byte, error) {
	u := d.usable
	local := size
	if x := u - 35; size > x {
		m := (u-12)*32/255 - 23
		local = m + (size-m)%(u-4)
		if local > x {
			local = m
		}
	}
	if at+local > len(p) {
		return nil, errors.New("SQLite 记录越界")
	}
	out := append([]byte(nil), p[at:at+local]...)
	if local == size {
		return out, nil
	}
	if at+local+4 > len(p) {
		return nil, errors.New("SQLite 溢出指针越界")
	}
	next := int(binary.BigEndian.Uint32(p[at+local:]))
	for guard := 0; len(out) < size; guard++ {
		if next == 0 || guard > len(d.data)/d.page {
			return nil, errors.New("SQLite 溢出链断了")
		}
		op, _, err := d.pageAt(next)
		if err != nil {
			return nil, err
		}
		take := min(size-len(out), u-4)
		out = append(out, op[4:4+take]...)
		next = int(binary.BigEndian.Uint32(op[0:4]))
	}
	return out, nil
}

// record decodes a record into int64, float64, string, []byte or nil.
func record(b []byte) ([]any, error) {
	hlen, k := varint(b)
	if int(hlen) > len(b) || k == 0 {
		return nil, errors.New("SQLite 记录头损坏")
	}
	var types []uint64
	for i := k; i < int(hlen); {
		t, n := varint(b[i:])
		if n == 0 {
			return nil, errors.New("SQLite 记录头损坏")
		}
		types, i = append(types, t), i+n
	}
	body := b[hlen:]
	out := make([]any, 0, len(types))
	for _, t := range types {
		n := serialLen(t)
		if n > len(body) {
			return nil, errors.New("SQLite 记录体越界")
		}
		v := body[:n]
		body = body[n:]
		switch {
		case t == 0:
			out = append(out, nil)
		case t <= 6:
			var x int64
			for _, c := range v {
				x = x<<8 | int64(c)
			}
			if shift := 64 - 8*n; shift > 0 {
				x = x << shift >> shift
			}
			out = append(out, x)
		case t == 7:
			out = append(out, math.Float64frombits(binary.BigEndian.Uint64(v)))
		case t == 8, t == 9:
			out = append(out, int64(t-8))
		case t >= 12 && t%2 == 0:
			out = append(out, append([]byte(nil), v...))
		case t >= 13:
			out = append(out, string(v))
		default:
			return nil, fmt.Errorf("SQLite 不认识的类型 %d", t)
		}
	}
	return out, nil
}

func serialLen(t uint64) int {
	switch {
	case t <= 4:
		return []int{0, 1, 2, 3, 4}[t]
	case t == 5:
		return 6
	case t == 6, t == 7:
		return 8
	case t < 12:
		return 0
	}
	return int(t-12) / 2
}

func varint(b []byte) (uint64, int) {
	var x uint64
	for i := 0; i < 9 && i < len(b); i++ {
		if i == 8 {
			return x<<8 | uint64(b[i]), 9
		}
		x = x<<7 | uint64(b[i]&0x7f)
		if b[i] < 0x80 {
			return x, i + 1
		}
	}
	return 0, 0
}

// columnsOf names a CREATE TABLE's columns in order, and its INTEGER PRIMARY
// KEY column (stored as the rowid) if any.
func columnsOf(sql string) (cols []string, pk string) {
	open, close := strings.Index(sql, "("), strings.LastIndex(sql, ")")
	if open < 0 || close < open {
		return nil, ""
	}
	depth, start := 0, open+1
	var parts []string
	for i := open + 1; i < close; i++ {
		switch sql[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts, start = append(parts, sql[start:i]), i+1
			}
		}
	}
	parts = append(parts, sql[start:close])
	for _, p := range parts {
		f := strings.Fields(p)
		if len(f) == 0 {
			continue
		}
		switch strings.ToUpper(f[0]) {
		case "PRIMARY", "UNIQUE", "CHECK", "FOREIGN", "CONSTRAINT":
			continue
		}
		name := strings.Trim(f[0], "\"`[]")
		cols = append(cols, name)
		up := strings.ToUpper(strings.Join(f[1:], " "))
		if strings.HasPrefix(up, "INTEGER PRIMARY KEY") {
			pk = name
		}
	}
	return cols, pk
}
