package agent

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strconv"
)

// bencode encodes strings, integers, lists and string-keyed maps, as the
// rtpengine ng protocol needs.
func bencode(v any) []byte {
	var b bytes.Buffer
	bencodeTo(&b, v)
	return b.Bytes()
}

func bencodeTo(b *bytes.Buffer, v any) {
	switch x := v.(type) {
	case string:
		b.WriteString(strconv.Itoa(len(x)) + ":" + x)
	case int:
		b.WriteString("i" + strconv.Itoa(x) + "e")
	case []any:
		b.WriteByte('l')
		for _, e := range x {
			bencodeTo(b, e)
		}
		b.WriteByte('e')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('d')
		for _, k := range keys {
			bencodeTo(b, k)
			bencodeTo(b, x[k])
		}
		b.WriteByte('e')
	default:
		bencodeTo(b, fmt.Sprint(x))
	}
}

// bdecode decodes one value; byte strings become Go strings, integers int64.
func bdecode(p []byte) (any, int, error) {
	if len(p) == 0 {
		return nil, 0, errors.New("unexpected end")
	}
	switch c := p[0]; {
	case c == 'i':
		end := bytes.IndexByte(p, 'e')
		if end < 0 {
			return nil, 0, errors.New("unterminated integer")
		}
		n, err := strconv.ParseInt(string(p[1:end]), 10, 64)
		return n, end + 1, err
	case c == 'l':
		out := []any{}
		i := 1
		for i < len(p) && p[i] != 'e' {
			v, n, err := bdecode(p[i:])
			if err != nil {
				return nil, 0, err
			}
			out = append(out, v)
			i += n
		}
		if i >= len(p) {
			return nil, 0, errors.New("unterminated list")
		}
		return out, i + 1, nil
	case c == 'd':
		out := map[string]any{}
		i := 1
		for i < len(p) && p[i] != 'e' {
			k, n, err := bdecode(p[i:])
			if err != nil {
				return nil, 0, err
			}
			ks, ok := k.(string)
			if !ok {
				return nil, 0, errors.New("non-string dictionary key")
			}
			i += n
			v, n, err := bdecode(p[i:])
			if err != nil {
				return nil, 0, err
			}
			out[ks] = v
			i += n
		}
		if i >= len(p) {
			return nil, 0, errors.New("unterminated dictionary")
		}
		return out, i + 1, nil
	case c >= '0' && c <= '9':
		colon := bytes.IndexByte(p, ':')
		if colon < 0 {
			return nil, 0, errors.New("bad string length")
		}
		n, err := strconv.Atoi(string(p[:colon]))
		if err != nil || n < 0 || colon+1+n > len(p) {
			return nil, 0, errors.New("bad string length")
		}
		return string(p[colon+1 : colon+1+n]), colon + 1 + n, nil
	default:
		return nil, 0, fmt.Errorf("unexpected byte %q", c)
	}
}
