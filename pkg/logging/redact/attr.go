package redact

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"
)

// attr returns value as recorded under name.
func (m masker) attr(name string, value any) any {
	mode := m.modeOf(name)

	switch v := value.(type) {
	case nil, bool, time.Time, time.Duration:
		return value
	case string:
		if s := m.value(mode, v); s != v {
			return s
		}

		return value
	case []byte:
		return m.bytes(mode, v)
	}

	rv := reflect.ValueOf(value)
	if rv.Kind() == reflect.Pointer && rv.IsNil() {
		return nil
	}

	switch value.(type) {
	case error, fmt.Stringer:
		return m.value(mode, fmt.Sprint(value)) // Sprint recovers from panics
	}

	switch kind := rv.Kind(); {
	case kind == reflect.Bool:
		return value
	case kind == reflect.String:
		return m.value(mode, rv.String())
	case reflect.Int <= kind && kind <= reflect.Float64:
		if mode == jsonPassword {
			return hidden
		}

		if m.scope.active() {
			data, _ := json.Marshal(value) // unlike Sprint has no exponent in large floats

			text := string(data)
			if out := m.scope.hideIn(text); out != text {
				return out
			}
		}

		return value
	}

	out, err := m.document(value, mode)
	if err != nil {
		return err.Error()
	}

	return json.RawMessage(out)
}

func (m masker) bytes(mode jsonMode, v []byte) any {
	s := string(v)
	out := m.value(mode, s)

	if out == s && !utf8.ValidString(s) {
		return v
	}

	return strings.ToValidUTF8(out, string(utf8.RuneError))
}
