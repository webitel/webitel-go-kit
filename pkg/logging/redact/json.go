package redact

import (
	"encoding/json"
	"log/slog"
	"strings"
)

// Lazy is a text computed only when the record is written.
type Lazy func() string

var _ slog.LogValuer = Lazy(nil)

// String implements [fmt.Stringer].
func (l Lazy) String() string { return l() }

// LogValue implements [slog.LogValuer].
func (l Lazy) LogValue() slog.Value { return slog.StringValue(l()) }

// JSON returns data with strings under keys reduced to their form and secrets hidden by name.
// The rest stays byte for byte.
// data must not change until the record is written.
func JSON(data []byte, keys ...string) Lazy {
	return func() string {
		names := make(map[string]jsonMode, len(keys))
		for _, key := range keys {
			names[normalizeName(key)] = jsonShape
		}

		return maskJSON(string(data), names)
	}
}

// jsonMode is how a value is recorded, from open to closed.
type jsonMode uint8

const (
	jsonKeep jsonMode = iota
	jsonShape
	jsonSecret
	jsonPassword // hides numbers too
)

type jsonFrame struct {
	mode   jsonMode
	object bool
	key    bool // the next token is a key
}

type jsonMasker struct {
	src   string
	names map[string]jsonMode // by normalized name

	out  strings.Builder
	done int // length of src already in out
}

func maskJSON(src string, names map[string]jsonMode) string {
	m := jsonMasker{src: src, names: names}

	for from := 0; ; {
		i := strings.IndexByte(m.src[from:], '{')
		if i < 0 {
			break
		}

		from = m.object(from + i)
	}

	return m.out.String() + m.src[m.done:]
}

// object masks the object at start and returns the offset to continue from.
func (m *jsonMasker) object(start int) int {
	d := json.NewDecoder(strings.NewReader(m.src[start:]))
	d.UseNumber() // keeps numbers apart from strings without parsing them

	var (
		stack []jsonFrame
		mode  jsonMode // of the next value
		last  = start
	)

	for {
		tok, err := d.Token()
		at := len(m.src) - len(strings.TrimLeft(m.src[last:], " \t\r\n:,"))

		if err != nil {
			if mode == jsonKeep {
				return max(last, start+1)
			}

			// The end of a cut or malformed value is unknown.
			if at < len(m.src) {
				m.replace(at, len(m.src), `"`+hidden)
			}

			return len(m.src)
		}

		last = start + int(d.InputOffset())

		switch tok := tok.(type) {
		case json.Delim:
			if tok == '{' || tok == '[' {
				stack = append(stack, jsonFrame{mode: mode, object: tok == '{', key: tok == '{'})

				continue
			}

			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return last
			}
		case string:
			if top := &stack[len(stack)-1]; top.key {
				top.key = false
				mode = max(top.mode, m.modeOf(tok))

				continue
			}

			if s := mode.text(tok); s != tok {
				m.replace(at, last, `"`+s+`"`)
			}
		case json.Number:
			if mode == jsonPassword {
				m.replace(at, last, `"`+hidden+`"`)
			}
		}

		top := &stack[len(stack)-1]
		top.key = top.object
		mode = top.mode
	}
}

func (m *jsonMasker) modeOf(key string) jsonMode {
	name := normalizeName(key)

	switch {
	case isPassword(name):
		return jsonPassword
	case isSecret(name):
		return max(m.names[name], jsonSecret)
	default:
		return m.names[name]
	}
}

func (m *jsonMasker) replace(from, to int, text string) {
	m.out.WriteString(m.src[m.done:from])
	m.out.WriteString(text)
	m.done = to
}

// text returns s as recorded in mode. A changed text needs no JSON escaping.
func (mode jsonMode) text(s string) string {
	switch {
	case mode >= jsonSecret:
		return secretTag(s)
	case mode == jsonShape:
		return shape(s)
	default:
		return s
	}
}
