package backup

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
)

// A mock restore reads a mariadb-dump as text. It never loads one into a
// database (the owner forbids test restores): this file parses the CREATE
// TABLE statements for the column names and primary keys, and the INSERT
// statements for the rows.

// cellKind is how a value was written in the dump.
type cellKind uint8

const (
	cellNull   cellKind = iota
	cellNumber          // 12, -3, 1.5e3, written bare
	cellString          // 'text' (an _binary 'text' too, unescaped)
	cellHex             // 0x4142 (--hex-blob), X'4142'; S holds the decoded bytes
	cellBit             // b'101', kept as written
)

// cell is one value of a row.
type cell struct {
	Kind cellKind
	S    string
}

// tableDef is a table the dump creates.
type tableDef struct {
	Name string
	Cols []string
	PK   []string // primary key columns, in key order
}

// dumpHandler receives what a dump holds.
type dumpHandler struct {
	// Table is called for each CREATE TABLE.
	Table func(t *tableDef) error
	// Row is called for each row of an INSERT, with the columns the
	// statement names (the table's own when it names none).
	Row func(t *tableDef, cols []string, row []cell) error
}

// errIncomplete means a statement ends beyond the text parsed so far.
var errIncomplete = errors.New("incomplete statement")

// parseDump reads a dump in the form mariadb-dump writes. Text it does
// not know (comments, SET and LOCK statements, DROP, USE, triggers and
// routines between DELIMITER lines) is skipped.
func parseDump(r io.Reader, h dumpHandler) error {
	br := bufio.NewReaderSize(r, 1<<20)
	tables := map[string]*tableDef{}
	var cur *tableDef // CREATE TABLE being read
	skipDelim := false
	var pending []byte // an INSERT that goes on over several lines
	var end stmtEnd    // where the pending INSERT ends
	for {
		line, err := br.ReadBytes('\n')
		if len(line) == 0 && err != nil {
			if errors.Is(err, io.EOF) {
				if len(pending) > 0 {
					return fmt.Errorf("the dump ends inside an INSERT statement")
				}
				return nil
			}
			return err
		}
		line = bytes.TrimRight(line, "\r\n")
		eof := err != nil
		switch {
		case pending != nil:
			// The statement is parsed once, when the line that ends it arrives: mariadb-dump 11.x writes one row
			// per line, and parsing the whole statement again at every line was quadratic.
			pending = append(append(pending, '\n'), line...)
			if end.feed(line) {
				done, perr := handleInsert(pending, tables, h)
				if perr != nil {
					return perr
				}
				if done {
					pending = nil
				}
			}
		case skipDelim:
			if bytes.HasPrefix(line, []byte("DELIMITER ;")) && len(bytes.TrimSpace(line)) == len("DELIMITER ;") {
				skipDelim = false
			}
		case cur != nil:
			t := strings.TrimSpace(string(line))
			switch {
			case strings.HasPrefix(t, ")"):
				tables[cur.Name] = cur
				if h.Table != nil {
					if err := h.Table(cur); err != nil {
						return err
					}
				}
				cur = nil
			case strings.HasPrefix(t, "`"):
				if name, _, ok := ident(t); ok {
					cur.Cols = append(cur.Cols, name)
				}
			case strings.HasPrefix(strings.ToUpper(t), "PRIMARY KEY"):
				cur.PK = identList(t)
			}
		case bytes.HasPrefix(line, []byte("DELIMITER ")) && !bytes.HasPrefix(line, []byte("DELIMITER ;")):
			skipDelim = true
		case bytes.HasPrefix(line, []byte("CREATE TABLE ")):
			rest := strings.TrimSpace(string(line[len("CREATE TABLE "):]))
			rest = strings.TrimPrefix(rest, "IF NOT EXISTS ")
			if name, _, ok := ident(rest); ok {
				cur = &tableDef{Name: name}
			}
		case bytes.HasPrefix(line, []byte("INSERT ")) || bytes.HasPrefix(line, []byte("REPLACE ")):
			end = stmtEnd{}
			if !end.feed(line) {
				pending = append([]byte(nil), line...)
				break
			}
			done, perr := handleInsert(line, tables, h)
			if perr != nil {
				return perr
			}
			if !done {
				pending = append([]byte(nil), line...)
			}
		}
		if eof {
			if pending != nil {
				return fmt.Errorf("the dump ends inside an INSERT statement")
			}
			return nil
		}
	}
}

// ident reads a `quoted` identifier at the start of s, returning it and
// the rest.
func ident(s string) (string, string, bool) {
	if !strings.HasPrefix(s, "`") {
		return "", s, false
	}
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		if s[i] == '`' {
			if i+1 < len(s) && s[i+1] == '`' {
				b.WriteByte('`')
				i++
				continue
			}
			return b.String(), s[i+1:], true
		}
		b.WriteByte(s[i])
	}
	return "", s, false
}

// identList reads the `quoted` identifiers inside the first parentheses
// of s; a key part's length ("name"(10)) is ignored.
func identList(s string) []string {
	i := strings.IndexByte(s, '(')
	if i < 0 {
		return nil
	}
	s = s[i+1:]
	var out []string
	for {
		s = strings.TrimLeft(s, " ,")
		name, rest, ok := ident(s)
		if !ok {
			return out
		}
		out = append(out, name)
		s = rest
		if strings.HasPrefix(s, "(") { // prefix length
			if j := strings.IndexByte(s, ')'); j >= 0 {
				s = s[j+1:]
			}
		}
	}
}

// handleInsert parses one INSERT/REPLACE statement. done is false when
// the statement continues on the next line.
func handleInsert(stmt []byte, tables map[string]*tableDef, h dumpHandler) (bool, error) {
	s := string(stmt)
	p := &sqlScanner{s: s}
	p.word() // INSERT or REPLACE
	if w := p.peekWord(); strings.EqualFold(w, "IGNORE") || strings.EqualFold(w, "LOW_PRIORITY") || strings.EqualFold(w, "DELAYED") || strings.EqualFold(w, "HIGH_PRIORITY") {
		p.word()
	}
	if strings.EqualFold(p.peekWord(), "INTO") {
		p.word()
	}
	p.skipSpace()
	name, rest, ok := ident(p.s[p.i:])
	if !ok {
		return true, nil // not one of ours
	}
	p.i = len(p.s) - len(rest)
	// An optional column list.
	var cols []string
	p.skipSpace()
	if p.more() && p.s[p.i] == '(' {
		cols = identList(p.s[p.i:])
		j := strings.IndexByte(p.s[p.i:], ')')
		if j < 0 {
			return false, nil
		}
		p.i += j + 1
	}
	if !strings.EqualFold(p.word(), "VALUES") {
		return true, nil
	}
	t := tables[name]
	if t == nil {
		t = &tableDef{Name: name}
	}
	if cols == nil {
		cols = t.Cols
	}
	var rows [][]cell
	for {
		p.skipSpace()
		if !p.more() {
			return false, nil
		}
		if p.s[p.i] != '(' {
			return true, fmt.Errorf("table %s: expected a row, found %q", name, snippet(p.s[p.i:]))
		}
		p.i++
		row, err := p.tuple()
		if errors.Is(err, errIncomplete) {
			return false, nil
		}
		if err != nil {
			return true, fmt.Errorf("table %s: %w", name, err)
		}
		if len(cols) != 0 && len(row) != len(cols) {
			return true, fmt.Errorf("table %s: a row has %d values for %d columns", name, len(row), len(cols))
		}
		rows = append(rows, row)
		p.skipSpace()
		if !p.more() {
			return false, nil
		}
		switch p.s[p.i] {
		case ',':
			p.i++
		case ';':
			for _, row := range rows {
				if h.Row != nil {
					if err := h.Row(t, cols, row); err != nil {
						return true, err
					}
				}
			}
			return true, nil
		default:
			return true, fmt.Errorf("table %s: unexpected %q after a row", name, snippet(p.s[p.i:]))
		}
	}
}

func snippet(s string) string {
	if len(s) > 20 {
		s = s[:20]
	}
	return s
}

type sqlScanner struct {
	s string
	i int
}

func (p *sqlScanner) more() bool { return p.i < len(p.s) }

func (p *sqlScanner) skipSpace() {
	for p.i < len(p.s) && (p.s[p.i] == ' ' || p.s[p.i] == '\t' || p.s[p.i] == '\n' || p.s[p.i] == '\r') {
		p.i++
	}
}

func (p *sqlScanner) peekWord() string {
	save := p.i
	w := p.word()
	p.i = save
	return w
}

func (p *sqlScanner) word() string {
	p.skipSpace()
	st := p.i
	for p.i < len(p.s) && (p.s[p.i] == '_' || p.s[p.i] >= 'A' && p.s[p.i] <= 'Z' || p.s[p.i] >= 'a' && p.s[p.i] <= 'z') {
		p.i++
	}
	return p.s[st:p.i]
}

// tuple reads values up to the closing parenthesis.
func (p *sqlScanner) tuple() ([]cell, error) {
	var row []cell
	for {
		p.skipSpace()
		if !p.more() {
			return nil, errIncomplete
		}
		c, err := p.value()
		if err != nil {
			return nil, err
		}
		row = append(row, c)
		p.skipSpace()
		if !p.more() {
			return nil, errIncomplete
		}
		switch p.s[p.i] {
		case ',':
			p.i++
		case ')':
			p.i++
			return row, nil
		default:
			return nil, fmt.Errorf("unexpected %q in a row", snippet(p.s[p.i:]))
		}
	}
}

func (p *sqlScanner) value() (cell, error) {
	c := p.s[p.i]
	switch {
	case c == '\'':
		return p.str()
	case c == '_': // _binary 'x', _utf8mb4'x'
		st := p.i
		for p.i < len(p.s) && (p.s[p.i] == '_' || p.s[p.i] >= 'a' && p.s[p.i] <= 'z' || p.s[p.i] >= 'A' && p.s[p.i] <= 'Z' || p.s[p.i] >= '0' && p.s[p.i] <= '9') {
			p.i++
		}
		if p.i >= len(p.s) {
			return cell{}, errIncomplete
		}
		p.skipSpace()
		if !p.more() {
			return cell{}, errIncomplete
		}
		if p.s[p.i] != '\'' {
			return cell{}, fmt.Errorf("unexpected %q after %s", snippet(p.s[p.i:]), p.s[st:p.i])
		}
		return p.str()
	case (c == 'X' || c == 'x') && p.i+1 < len(p.s) && p.s[p.i+1] == '\'':
		p.i++
		raw, err := p.quotedRaw()
		if err != nil {
			return cell{}, err
		}
		return hexCell(raw)
	case (c == 'b' || c == 'B') && p.i+1 < len(p.s) && p.s[p.i+1] == '\'':
		p.i++
		raw, err := p.quotedRaw()
		if err != nil {
			return cell{}, err
		}
		return cell{Kind: cellBit, S: raw}, nil
	case c == '0' && p.i+1 < len(p.s) && (p.s[p.i+1] == 'x' || p.s[p.i+1] == 'X'):
		p.i += 2
		st := p.i
		for p.i < len(p.s) && isHexDigit(p.s[p.i]) {
			p.i++
		}
		if p.i >= len(p.s) {
			return cell{}, errIncomplete
		}
		return hexCell(p.s[st:p.i])
	}
	st := p.i
	for p.i < len(p.s) && p.s[p.i] != ',' && p.s[p.i] != ')' && p.s[p.i] != ' ' {
		p.i++
	}
	if p.i >= len(p.s) {
		return cell{}, errIncomplete
	}
	tok := p.s[st:p.i]
	switch {
	case strings.EqualFold(tok, "NULL"):
		return cell{Kind: cellNull}, nil
	case tok != "" && (tok[0] == '-' || tok[0] == '+' || tok[0] == '.' || tok[0] >= '0' && tok[0] <= '9'):
		return cell{Kind: cellNumber, S: tok}, nil
	case strings.EqualFold(tok, "TRUE"):
		return cell{Kind: cellNumber, S: "1"}, nil
	case strings.EqualFold(tok, "FALSE"):
		return cell{Kind: cellNumber, S: "0"}, nil
	}
	return cell{}, fmt.Errorf("unknown value %q", snippet(tok))
}

func isHexDigit(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func hexCell(h string) (cell, error) {
	if len(h)%2 == 1 {
		h = "0" + h
	}
	b := make([]byte, len(h)/2)
	for i := range b {
		hi, lo := unhex(h[2*i]), unhex(h[2*i+1])
		if hi < 0 || lo < 0 {
			return cell{}, fmt.Errorf("bad hex literal %q", snippet(h))
		}
		b[i] = byte(hi<<4 | lo)
	}
	return cell{Kind: cellHex, S: string(b)}, nil
}

func unhex(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

// quotedRaw reads 'text' without unescaping.
func (p *sqlScanner) quotedRaw() (string, error) {
	if !p.more() || p.s[p.i] != '\'' {
		return "", errIncomplete
	}
	p.i++
	st := p.i
	for p.i < len(p.s) && p.s[p.i] != '\'' {
		p.i++
	}
	if p.i >= len(p.s) {
		return "", errIncomplete
	}
	raw := p.s[st:p.i]
	p.i++
	return raw, nil
}

// str reads a 'quoted string' with MariaDB's escapes (\0 \n \r \t \b \Z
// \\ \' \" and \x for any other x) and ” for a quote.
func (p *sqlScanner) str() (cell, error) {
	p.i++ // opening quote
	var b strings.Builder
	for p.i < len(p.s) {
		c := p.s[p.i]
		switch c {
		case '\\':
			if p.i+1 >= len(p.s) {
				return cell{}, errIncomplete
			}
			p.i++
			switch e := p.s[p.i]; e {
			case '0':
				b.WriteByte(0)
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'b':
				b.WriteByte('\b')
			case 'Z':
				b.WriteByte(0x1a)
			default:
				b.WriteByte(e)
			}
			p.i++
		case '\'':
			if p.i+1 >= len(p.s) {
				return cell{}, errIncomplete // can't tell '' from the end yet
			}
			if p.s[p.i+1] == '\'' {
				b.WriteByte('\'')
				p.i += 2
				continue
			}
			p.i++
			return cell{Kind: cellString, S: b.String()}, nil
		default:
			b.WriteByte(c)
			p.i++
		}
	}
	return cell{}, errIncomplete
}

// stmtEnd follows quoting over the lines of a statement and reports the ';' that ends it.
type stmtEnd struct {
	q   byte // the open quote, or 0
	esc bool // the last byte was a backslash inside a quote
}

func (e *stmtEnd) feed(s []byte) bool {
	for _, c := range s {
		switch {
		case e.esc:
			e.esc = false
		case e.q != 0:
			if c == '\\' && e.q != '`' {
				e.esc = true
			} else if c == e.q {
				e.q = 0
			}
		case c == '\'' || c == '"' || c == '`':
			e.q = c
		case c == ';':
			return true
		}
	}
	return false
}
