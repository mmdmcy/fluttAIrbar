package cliutil

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// TomlError describes a syntax or schema error in a TOML settings file.
type TomlError struct {
	Msg string
}

func (e *TomlError) Error() string { return e.Msg }

var tomlBareKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
var tomlWordRe = regexp.MustCompile(`^[A-Za-z0-9_+.-]+`)

// ParseTOML parses the subset of TOML used by fluttAIrbar settings files:
// comments, key = value (basic/literal strings, ints, bools, arrays), [table],
// and [[array of tables]].
func ParseTOML(text string) (map[string]any, error) {
	root := map[string]any{}
	current := root
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		lineNum := i + 1
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[[") {
			end := strings.Index(line, "]]")
			if end < 0 {
				return nil, &TomlError{fmt.Sprintf("line %d: [[ without ]]", lineNum)}
			}
			name := strings.TrimSpace(line[2:end])
			if err := checkRest(line[end+2:], lineNum); err != nil {
				return nil, err
			}
			existing, ok := root[name]
			var list []map[string]any
			if ok {
				list, ok = existing.([]map[string]any)
				if !ok {
					return nil, &TomlError{fmt.Sprintf("line %d: %s is not an array of tables", lineNum, name)}
				}
			}
			tbl := map[string]any{}
			list = append(list, tbl)
			root[name] = list
			current = tbl
			continue
		}
		if strings.HasPrefix(line, "[") {
			end := strings.Index(line, "]")
			if end < 0 {
				return nil, &TomlError{fmt.Sprintf("line %d: [ without ]", lineNum)}
			}
			name := strings.TrimSpace(line[1:end])
			if err := checkRest(line[end+1:], lineNum); err != nil {
				return nil, err
			}
			if _, exists := root[name]; exists {
				return nil, &TomlError{fmt.Sprintf("line %d: [%s] is defined twice", lineNum, name)}
			}
			tbl := map[string]any{}
			root[name] = tbl
			current = tbl
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			return nil, &TomlError{fmt.Sprintf("line %d: expected key = value", lineNum)}
		}
		key, err := parseKey(strings.TrimSpace(line[:eq]), lineNum)
		if err != nil {
			return nil, err
		}
		rest := strings.TrimSpace(line[eq+1:])
		for strings.HasPrefix(rest, "[") && !arrayClosed(rest) {
			i++
			if i >= len(lines) {
				return nil, &TomlError{fmt.Sprintf("line %d: an array that never closes", lineNum)}
			}
			rest = rest + "\n" + lines[i]
		}
		r := &tomlReader{text: rest, line: lineNum}
		val, err := r.value()
		if err != nil {
			return nil, err
		}
		if err := r.end(); err != nil {
			return nil, err
		}
		if _, exists := current[key]; exists {
			return nil, &TomlError{fmt.Sprintf("line %d: %s is set twice", lineNum, key)}
		}
		current[key] = val
	}
	return root, nil
}

func checkRest(rest string, lineNum int) error {
	t := strings.TrimSpace(rest)
	if t != "" && !strings.HasPrefix(t, "#") {
		return &TomlError{fmt.Sprintf("line %d: unexpected %s", lineNum, t)}
	}
	return nil
}

func parseKey(raw string, lineNum int) (string, error) {
	if strings.HasPrefix(raw, `"`) || strings.HasPrefix(raw, `'`) {
		r := &tomlReader{text: raw, line: lineNum}
		val, err := r.value()
		if err != nil {
			return "", err
		}
		if err := r.end(); err != nil {
			return "", err
		}
		if s, ok := val.(string); ok {
			return s, nil
		}
	}
	if tomlBareKeyRe.MatchString(raw) {
		return raw, nil
	}
	return "", &TomlError{fmt.Sprintf("line %d: %s is not a key", lineNum, raw)}
}

func arrayClosed(text string) bool {
	depth := 0
	var quote byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '#':
			nl := strings.IndexByte(text[i:], '\n')
			if nl < 0 {
				return false
			}
			i += nl
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return true
			}
		}
	}
	return false
}

type tomlReader struct {
	text string
	line int
	at   int
}

func (r *tomlReader) fail(what string) error {
	return &TomlError{fmt.Sprintf("line %d: %s", r.line, what)}
}

func (r *tomlReader) blank() {
	for r.at < len(r.text) {
		c := r.text[r.at]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			r.at++
		} else if c == '#' {
			nl := strings.IndexByte(r.text[r.at:], '\n')
			if nl < 0 {
				r.at = len(r.text)
			} else {
				r.at += nl
			}
		} else {
			break
		}
	}
}

func (r *tomlReader) end() error {
	r.blank()
	if r.at < len(r.text) {
		return r.fail("unexpected " + strings.TrimSpace(r.text[r.at:]))
	}
	return nil
}

func (r *tomlReader) value() (any, error) {
	r.blank()
	if r.at >= len(r.text) {
		return nil, r.fail("a value is missing")
	}
	switch r.text[r.at] {
	case '"':
		return r.basic()
	case '\'':
		return r.literal()
	case '[':
		return r.array()
	}
	m := tomlWordRe.FindString(r.text[r.at:])
	if m == "" {
		return nil, r.fail("cannot read " + r.text[r.at:])
	}
	r.at += len(m)
	switch m {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	if n, err := strconv.Atoi(m); err == nil {
		return n, nil
	}
	return nil, r.fail("cannot read " + m)
}

func (r *tomlReader) basic() (string, error) {
	r.at++ // skip "
	var b strings.Builder
	for r.at < len(r.text) {
		c := r.text[r.at]
		r.at++
		if c == '"' {
			return b.String(), nil
		}
		if c == '\\' {
			if r.at >= len(r.text) {
				return "", r.fail("unfinished escape in string")
			}
			esc := r.text[r.at]
			r.at++
			switch esc {
			case '"', '\\':
				b.WriteByte(esc)
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			default:
				return "", r.fail(fmt.Sprintf("unknown escape \\%c", esc))
			}
			continue
		}
		if c == '\n' {
			return "", r.fail("unclosed string")
		}
		b.WriteByte(c)
	}
	return "", r.fail("unclosed string")
}

func (r *tomlReader) literal() (string, error) {
	r.at++ // skip '
	start := r.at
	for r.at < len(r.text) {
		c := r.text[r.at]
		if c == '\'' {
			s := r.text[start:r.at]
			r.at++
			return s, nil
		}
		if c == '\n' {
			return "", r.fail("unclosed literal string")
		}
		r.at++
	}
	return "", r.fail("unclosed literal string")
}

func (r *tomlReader) array() ([]any, error) {
	r.at++ // skip [
	var items []any
	for {
		r.blank()
		if r.at >= len(r.text) {
			return nil, r.fail("unclosed array")
		}
		if r.text[r.at] == ']' {
			r.at++
			return items, nil
		}
		v, err := r.value()
		if err != nil {
			return nil, err
		}
		items = append(items, v)
		r.blank()
		if r.at >= len(r.text) {
			return nil, r.fail("unclosed array")
		}
		if r.text[r.at] == ',' {
			r.at++
			continue
		}
		if r.text[r.at] == ']' {
			r.at++
			return items, nil
		}
		return nil, r.fail("expected , or ] in array")
	}
}

// TomlString formats a Go string as a TOML basic string (or literal if it contains backslashes).
func TomlString(s string) string {
	if !strings.Contains(s, "'") && !strings.Contains(s, "\n") && strings.Contains(s, `\`) {
		return "'" + s + "'"
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

// TomlStringList formats a string slice as a TOML inline array.
func TomlStringList(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = TomlString(s)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// TomlStrings extracts a []string from a parsed TOML value.
func TomlStrings(v any, key string) ([]string, error) {
	if v == nil {
		return nil, nil
	}
	raw, ok := v.([]any)
	if !ok {
		return nil, &TomlError{fmt.Sprintf("%s should be a list of strings", key)}
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s, ok := item.(string)
		if !ok {
			return nil, &TomlError{fmt.Sprintf("%s should be a list of strings", key)}
		}
		out = append(out, s)
	}
	return out, nil
}

// TomlText extracts a string from a parsed TOML value.
func TomlText(v any, key string) (string, error) {
	if v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", &TomlError{fmt.Sprintf("%s should be a string", key)}
	}
	return s, nil
}

// TomlInt extracts an int from a parsed TOML value.
func TomlInt(v any, key string) (int, bool, error) {
	if v == nil {
		return 0, false, nil
	}
	n, ok := v.(int)
	if !ok {
		return 0, false, &TomlError{fmt.Sprintf("%s should be an integer", key)}
	}
	return n, true, nil
}
