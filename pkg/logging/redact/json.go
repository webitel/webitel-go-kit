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

// JSON returns data with strings under keys reduced to their form and secrets hidden as in [String].
// The rest stays byte for byte.
// data must not change until the record is written.
func JSON(data []byte, keys ...string) Lazy {
	return func() string {
		names := make(map[string]jsonMode, len(keys))
		for _, key := range keys {
			names[string(normalizeName(nil, key))] = jsonShape
		}

		return masker{names: names}.text(string(data))
	}
}

const whitespace = " \t\r\n"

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
	masker
	patch
}

// document returns v as JSON with everything recorded at least in mode.
func (m masker) document(v any, mode jsonMode) (string, error) {
	data, names, err := marshal(v)
	if err != nil {
		return "", err
	}

	m.names = names
	j := jsonMasker{masker: m, patch: patch{src: data}}
	j.mask(0, mode)

	return j.String(), nil
}

// embedded masks JSON inside a text.
func (m masker) embedded(s string) string {
	if m.nesting == maxNesting {
		return hidden
	}

	m.nesting++
	j := jsonMasker{masker: m, patch: patch{src: s}}

	for i := 0; i < len(s); {
		next := ""
		if s[i] == '{' || s[i] == '[' {
			next = strings.TrimLeft(s[i+1:], whitespace)
		}

		switch {
		case s[i] == '"':
			i = j.field(i)
		case next == "":
			i++
		case next[0] == '"', s[i] == '[' && (next[0] == '{' || next[0] == '['):
			i = j.mask(i, jsonKeep)
		case next[0] == '\\' && s[i] == '{':
			end := i + stringEnd(s[i:])
			j.escaped(i, end)
			i = end
		default:
			i++
		}
	}

	return j.String()
}

// field masks the value of a name that starts at start in broken JSON and returns the offset to continue from.
func (j *jsonMasker) field(start int) int {
	end := start + 1 + stringEnd(j.src[start+1:])

	rest, ok := strings.CutPrefix(strings.TrimLeft(j.src[min(end+1, len(j.src)):], whitespace), ":")
	value := strings.TrimLeft(rest, whitespace)

	mode := j.modeOf(j.src[start+1 : end])
	if !ok || value == "" || mode == jsonKeep {
		return start + 1
	}

	return j.mask(len(j.src)-len(value), mode)
}

// mask masks the JSON value at start and returns the offset to continue from.
func (j *jsonMasker) mask(start int, mode jsonMode) int {
	d := json.NewDecoder(strings.NewReader(j.src[start:]))
	d.UseNumber() // keeps numbers apart from strings without parsing them

	stack := []jsonFrame{{mode: mode}}
	last := start

	for {
		tok, err := d.Token()
		at := len(j.src) - len(strings.TrimLeft(j.src[last:], whitespace+":,"))

		if err != nil {
			return j.fail(at, max(last, start+1), mode)
		}

		last = start + int(d.InputOffset())
		top := &stack[len(stack)-1]

		switch tok := tok.(type) {
		case json.Delim:
			if tok == '{' || tok == '[' {
				stack = append(stack, jsonFrame{mode: mode, object: tok == '{', key: tok == '{'})

				continue
			}

			stack = stack[:len(stack)-1]
		case string:
			if top.key {
				top.key = false
				mode = max(top.mode, j.modeOf(tok))
				j.replaceString(at, last, tok, j.text(tok))

				continue
			}

			j.replaceString(at, last, tok, j.value(mode, tok))
		default: // a number, true, false or null
			old := j.src[at:last]
			text := j.scope.hideIn(old)

			if _, ok := tok.(json.Number); ok && mode == jsonPassword {
				text = hidden
			}

			j.replaceString(at, last, old, text)
		}

		if len(stack) == 1 {
			return last
		}

		top = &stack[len(stack)-1]
		top.key = top.object
		mode = top.mode
	}
}

// fail handles a cut or malformed value at the offset at and returns the offset to continue from.
func (j *jsonMasker) fail(at, next int, mode jsonMode) int {
	switch {
	case at >= len(j.src):
		return next
	case mode != jsonKeep: // the end of the value is unknown
		j.replace(at, len(j.src), `"`+hidden)

		return len(j.src)
	case j.src[at] == '"' && at+1+stringEnd(j.src[at+1:]) == len(j.src):
		j.escaped(at+1, len(j.src))

		return len(j.src)
	default:
		return next
	}
}

// escaped masks the content of a JSON string, maybe cut in the middle of an escape.
func (j *jsonMasker) escaped(from, to int) {
	raw := j.src[from:to]

	var s string
	if json.Unmarshal([]byte(`"`+raw+`"`), &s) != nil {
		raw = raw[:max(0, strings.LastIndexByte(raw, '\\'))]
		if json.Unmarshal([]byte(`"`+raw+`"`), &s) != nil {
			return
		}
	}

	if out := j.text(s); out != s {
		quoted := quoteJSON(out, raw)
		j.replace(from, to, quoted[1:len(quoted)-1])
	}
}

func (j *jsonMasker) replaceString(from, to int, old, text string) {
	if text != old {
		j.replace(from, to, quoteJSON(text, j.src[from:to]))
	}
}

// quoteJSON returns s as a JSON string. HTML characters are escaped unless old has them as is.
func quoteJSON(s, old string) string {
	var out strings.Builder

	e := json.NewEncoder(&out)
	e.SetEscapeHTML(!strings.ContainsAny(old, "&<>"))
	_ = e.Encode(s) // a string always encodes

	return strings.TrimSuffix(out.String(), "\n")
}

// stringEnd returns the offset of the first quote or line break that is not escaped.
func stringEnd(s string) int {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"', '\n':
			return i
		}
	}

	return len(s)
}

func (m masker) modeOf(key string) jsonMode {
	var buf [64]byte

	name := normalizeName(buf[:0], key)

	switch {
	case m.off:
		return m.names[string(name)]
	case nameIsPassword(name):
		return jsonPassword
	case nameIsSecret(name):
		return max(m.names[string(name)], jsonSecret)
	default:
		return m.names[string(name)]
	}
}
