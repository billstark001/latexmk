// Package naming implements a bounded, typed placeholder language over
// fasttemplate. It has no knowledge of CLI options, Git, paths or the clock.
// Callers supply values captured at the appropriate point in their workflow.
package naming

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/valyala/fasttemplate"
)

const MaxBytes = 64 << 10

// Value formats an already captured value. Implementations should be pure:
// repeated occurrences of a variable must not read changing external state.
type Value interface {
	Format(spec string) (string, error)
}

type Values map[string]Value

type operand struct {
	name, spec string
	literal    string // used when name is empty
}

type placeholder struct {
	condition string // empty for an unconditional variable
	yes, no   operand
}

// Template is immutable after Parse and can be rendered concurrently.
type Template struct {
	compiled *fasttemplate.Template
	fields   []placeholder
	names    []string
}

// Parse accepts {variable[:format]} and {condition ? operand | operand}.
// Double braces denote literal braces. A format may itself contain colons.
func Parse(source string) (*Template, error) {
	if len(source) > MaxBytes || !utf8.ValidString(source) || strings.ContainsRune(source, 0) {
		return nil, errors.New("template must be valid UTF-8 without NUL, at most 64 KiB")
	}
	t := &Template{}
	seen := make(map[string]bool)
	var compiled strings.Builder
	for i := 0; i < len(source); {
		switch source[i] {
		case '{':
			if i+1 < len(source) && source[i+1] == '{' {
				compiled.WriteByte('{')
				i += 2
				continue
			}
			end := strings.IndexByte(source[i+1:], '}')
			if end < 0 {
				return nil, fmt.Errorf("unclosed placeholder at byte %d", i)
			}
			end += i + 1
			field, err := parsePlaceholder(source[i+1 : end])
			if err != nil {
				return nil, fmt.Errorf("invalid placeholder at byte %d: %w", i, err)
			}
			// NUL-delimited internal tags cannot collide with user literals,
			// including escaped braces or values containing more placeholders.
			compiled.WriteString("\x00{" + strconv.Itoa(len(t.fields)) + "}\x00")
			t.fields = append(t.fields, field)
			for _, name := range []string{field.condition, field.yes.name, field.no.name} {
				if name != "" && !seen[name] {
					t.names = append(t.names, name)
					seen[name] = true
				}
			}
			i = end + 1
		case '}':
			if i+1 >= len(source) || source[i+1] != '}' {
				return nil, fmt.Errorf("unescaped closing brace at byte %d", i)
			}
			compiled.WriteByte('}')
			i += 2
		default:
			compiled.WriteByte(source[i])
			i++
		}
	}
	var err error
	t.compiled, err = fasttemplate.NewTemplate(compiled.String(), "\x00{", "}\x00")
	return t, err
}

func parsePlaceholder(body string) (placeholder, error) {
	if strings.ContainsRune(body, '{') {
		return placeholder{}, errors.New("nested placeholders are not allowed")
	}
	// A question mark after the first colon belongs to an ordinary format.
	i := strings.IndexAny(body, ":?")
	if i < 0 || body[i] == ':' {
		value, err := parseVariable(body)
		return placeholder{yes: value}, err
	}
	condition := strings.TrimSpace(body[:i])
	if !validName(condition) {
		return placeholder{}, errors.New("condition must be a variable name")
	}
	yes, rest, err := parseBranch(body[i+1:])
	if err != nil {
		return placeholder{}, err
	}
	rest, ok := strings.CutPrefix(rest, "|")
	if !ok {
		return placeholder{}, errors.New("expected | between conditional branches")
	}
	no, rest, err := parseBranch(rest)
	if err != nil {
		return placeholder{}, err
	}
	if rest != "" {
		return placeholder{}, errors.New("unexpected text after conditional branches")
	}
	return placeholder{condition: condition, yes: yes, no: no}, nil
}

func parseVariable(text string) (operand, error) {
	name, spec, formatted := strings.Cut(text, ":")
	if !validName(name) || (formatted && spec == "") {
		return operand{}, errors.New("expected variable or variable:format")
	}
	return operand{name: name, spec: spec}, nil
}

func parseBranch(text string) (operand, string, error) {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, `"`) {
		quoted, err := strconv.QuotedPrefix(text)
		if err != nil {
			return operand{}, "", errors.New("invalid quoted string")
		}
		value, err := strconv.Unquote(quoted)
		if err != nil || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
			return operand{}, "", errors.New("expected a UTF-8 string without NUL")
		}
		return operand{literal: value}, strings.TrimSpace(text[len(quoted):]), nil
	}
	end := strings.IndexByte(text, '|')
	if end == -1 {
		end = len(text)
	}
	if strings.ContainsAny(text[:end], `?"`) {
		return operand{}, "", errors.New("expected a quoted string or a single variable")
	}
	value, err := parseVariable(strings.TrimSpace(text[:end]))
	return value, text[end:], err
}

func validName(name string) bool {
	for _, part := range strings.Split(name, ".") {
		if part == "" {
			return false
		}
		for i, c := range part {
			if c != '_' && !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') &&
				!(i > 0 && c >= '0' && c <= '9') {
				return false
			}
		}
	}
	return true
}

// Variables includes both branches, once per name in first-occurrence order.
func (t *Template) Variables() []string { return slices.Clone(t.names) }

func (t *Template) Render(values Values) (string, error) {
	return t.RenderFunc(func(name string) (Value, error) { return values[name], nil }, nil)
}

// RenderFunc resolves only selected operands. An optional check applies to
// each expanded fragment, including quoted literals, before it is inserted.
func (t *Template) RenderFunc(resolve func(string) (Value, error), check func(string) error) (string, error) {
	lookup := func(name string) (Value, error) {
		value, err := resolve(name)
		if err != nil {
			return nil, err
		}
		if value == nil {
			return nil, fmt.Errorf("template variable %q is unavailable", name)
		}
		return value, nil
	}
	output := &boundedWriter{}
	_, err := t.compiled.ExecuteFunc(output, func(w io.Writer, tag string) (int, error) {
		index, err := strconv.Atoi(tag)
		if err != nil || index < 0 || index >= len(t.fields) {
			return 0, errors.New("invalid internal template tag")
		}
		field := t.fields[index]
		selected := field.yes
		if field.condition != "" {
			value, err := lookup(field.condition)
			if err != nil {
				return 0, err
			}
			condition, ok := value.(Bool)
			if !ok {
				return 0, fmt.Errorf("template condition %q must be boolean", field.condition)
			}
			if !condition {
				selected = field.no
			}
		}
		formatted := selected.literal
		if selected.name != "" {
			value, err := lookup(selected.name)
			if err != nil {
				return 0, err
			}
			formatted, err = value.Format(selected.spec)
			if err != nil {
				return 0, fmt.Errorf("template variable %q: %w", selected.name, err)
			}
		}
		if check != nil {
			if err := check(formatted); err != nil {
				return 0, err
			}
		}
		return io.WriteString(w, formatted)
	})
	if err != nil {
		return "", err
	}
	return output.String(), nil
}

type boundedWriter struct{ strings.Builder }

func (w *boundedWriter) Write(p []byte) (int, error) {
	if len(p) > MaxBytes-w.Len() {
		return 0, errors.New("rendered template exceeds 64 KiB")
	}
	return w.Builder.Write(p)
}

func (w *boundedWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

// String accepts no format specifier.
type String string

func (v String) Format(spec string) (string, error) {
	if spec != "" {
		return "", errors.New("string values do not accept a format")
	}
	return string(v), nil
}

// Bool can be used as a condition or rendered directly as true or false.
type Bool bool

func (v Bool) Format(spec string) (string, error) {
	if spec != "" {
		return "", errors.New("boolean values do not accept a format")
	}
	return strconv.FormatBool(bool(v)), nil
}

// Hash accepts an optional positive decimal prefix length. Prefixes are for
// display and do not claim uniqueness within any particular repository.
type Hash string

func (v Hash) Format(spec string) (string, error) {
	if len(v) == 0 {
		return "", errors.New("hash is empty")
	}
	for _, c := range v {
		if !(c >= '0' && c <= '9') && !(c >= 'a' && c <= 'f') && !(c >= 'A' && c <= 'F') {
			return "", errors.New("hash must be hexadecimal")
		}
	}
	if spec == "" {
		return string(v), nil
	}
	for _, c := range spec {
		if c < '0' || c > '9' {
			return "", errors.New("hash format must be a positive decimal prefix length")
		}
	}
	n, err := strconv.Atoi(spec)
	if err != nil || n < 1 || n > len(v) {
		return "", fmt.Errorf("hash prefix length must be between 1 and %d", len(v))
	}
	return string(v[:n]), nil
}

// Time represents a captured instant and its default Go layout. All named
// presets override that default; custom layouts require the explicit go: prefix.
type Time struct {
	Time   time.Time
	Layout string
}

func (v Time) Format(spec string) (string, error) {
	layout := v.Layout
	switch spec {
	case "":
		if layout == "" {
			layout = "20060102T150405"
		}
	case "date":
		layout = time.DateOnly
	case "time":
		layout = "15-04-05"
	case "compact":
		layout = "20060102T150405"
	case "iso8601", "rfc3339":
		layout = time.RFC3339
	case "rfc3339nano":
		layout = time.RFC3339Nano
	default:
		var ok bool
		layout, ok = strings.CutPrefix(spec, "go:")
		if !ok || layout == "" {
			return "", errors.New("unknown time format; use a named preset or go:LAYOUT")
		}
	}
	return v.Time.Format(layout), nil
}
