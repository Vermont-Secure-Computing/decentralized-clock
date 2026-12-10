package config

// A deliberately small TOML subset, so the daemon has zero dependencies:
//   key = "string" | 'string' | 123 | 0x1f | 1.5 | true | false | ["a", 'b', 3]
//   [table]   [[array.of.tables]]   # comments
// Dotted keys, inline tables and multi-line strings are not supported.

import (
	"fmt"
	"strconv"
	"strings"
)

type table = map[string]any

func parseTOML(src string) (table, error) {
	root := table{}
	cur := root
	for ln, line := range strings.Split(src, "\n") {
		line = strings.TrimSpace(stripComment(line))
		if line == "" {
			continue
		}
		errf := func(f string, a ...any) error {
			return fmt.Errorf("config line %d: %s", ln+1, fmt.Sprintf(f, a...))
		}
		switch {
		case strings.HasPrefix(line, "[["):
			if !strings.HasSuffix(line, "]]") {
				return nil, errf("bad array-of-tables header")
			}
			name := strings.TrimSpace(line[2 : len(line)-2])
			arr, _ := root[name].([]table)
			cur = table{}
			root[name] = append(arr, cur)
		case strings.HasPrefix(line, "["):
			if !strings.HasSuffix(line, "]") {
				return nil, errf("bad table header")
			}
			name := strings.TrimSpace(line[1 : len(line)-1])
			t, _ := root[name].(table)
			if t == nil {
				t = table{}
				root[name] = t
			}
			cur = t
		default:
			k, v, found := strings.Cut(line, "=")
			if !found {
				return nil, errf("expected key = value")
			}
			val, err := parseValue(strings.TrimSpace(v))
			if err != nil {
				return nil, errf("%v", err)
			}
			cur[strings.TrimSpace(k)] = val
		}
	}
	return root, nil
}

func stripComment(s string) string {
	inStr := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inStr != 0 && c == inStr:
			inStr = 0
		case inStr == 0 && (c == '"' || c == '\''):
			inStr = c
		case inStr == 0 && c == '#':
			return s[:i]
		}
	}
	return s
}

func parseValue(v string) (any, error) {
	switch {
	case v == "true":
		return true, nil
	case v == "false":
		return false, nil
	case strings.HasPrefix(v, "\""):
		return strconv.Unquote(v)
	case strings.HasPrefix(v, "'"):
		if len(v) < 2 || !strings.HasSuffix(v, "'") {
			return nil, fmt.Errorf("bad literal string %s", v)
		}
		return v[1 : len(v)-1], nil
	case strings.HasPrefix(v, "["):
		if !strings.HasSuffix(v, "]") {
			return nil, fmt.Errorf("arrays must be on one line")
		}
		var out []any
		for _, item := range splitArray(v[1 : len(v)-1]) {
			if item = strings.TrimSpace(item); item == "" {
				continue
			}
			x, err := parseValue(item)
			if err != nil {
				return nil, err
			}
			out = append(out, x)
		}
		return out, nil
	}
	clean := strings.ReplaceAll(v, "_", "")
	if i, err := strconv.ParseInt(clean, 0, 64); err == nil {
		return i, nil
	}
	if f, err := strconv.ParseFloat(clean, 64); err == nil {
		return f, nil
	}
	return nil, fmt.Errorf("cannot parse value %q", v)
}

func splitArray(s string) []string {
	var out []string
	inStr := byte(0)
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inStr != 0 && c == inStr:
			inStr = 0
		case inStr == 0 && (c == '"' || c == '\''):
			inStr = c
		case inStr == 0 && c == ',':
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}
