package redact

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
)

const structTag = "redact"

// maxElemDepth ends the search for a struct in a type that refers to itself, such as type T []T.
const maxElemDepth = 16

// Struct returns v as JSON with fields tagged `redact:"pii"` reduced to their form
// and fields tagged `redact:"secret"` hidden. A tag covers everything below its field
// and all fields with the same JSON name.
// v must not change until the record is written.
func Struct(v any) Lazy {
	return func() string {
		out, err := masker{}.document(v, jsonKeep)
		if err != nil {
			return err.Error()
		}

		return out
	}
}

// marshal returns v as JSON and the names of its tagged fields.
func marshal(v any) (data string, names map[string]jsonMode, err error) {
	defer func() {
		if recover() != nil {
			err = fmt.Errorf("redact: cannot marshal %T: panic", v)
		}
	}()

	var raw strings.Builder

	e := json.NewEncoder(&raw)
	e.SetEscapeHTML(false)

	if err := e.Encode(v); err != nil {
		return "", nil, fmt.Errorf("redact: cannot marshal %T: %T", v, err) // err may quote the value
	}

	w := tagWalker{names: make(map[string]jsonMode)}
	w.walk(reflect.ValueOf(v), jsonKeep)

	return strings.TrimSuffix(raw.String(), "\n"), w.names, nil
}

type structField struct {
	index  int
	name   string // normalized
	mode   jsonMode
	inline bool // embedded, JSON puts its fields in the parent
	nested bool // can hold tagged fields
}

var structFields sync.Map // reflect.Type -> []structField

func fieldsOf(t reflect.Type) []structField {
	if cached, ok := structFields.Load(t); ok {
		if fields, ok := cached.([]structField); ok {
			return fields
		}
	}

	fields := make([]structField, 0, t.NumField())

	for i := range t.NumField() {
		f := t.Field(i)

		embedded := f.Anonymous && indirect(f.Type).Kind() == reflect.Struct
		if !f.IsExported() && !embedded {
			continue
		}

		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}

		name, _, _ := strings.Cut(tag, ",")
		inline := embedded && name == ""

		if name == "" {
			name = f.Name
		}

		fields = append(fields, structField{
			index:  i,
			name:   string(normalizeName(nil, name)),
			mode:   tagMode(f.Tag),
			inline: inline,
			nested: canHoldTags(f.Type),
		})
	}

	structFields.Store(t, fields)

	return fields
}

func tagMode(tag reflect.StructTag) jsonMode {
	switch value, ok := tag.Lookup(structTag); {
	case !ok:
		return jsonKeep
	case value == ClassPII.String():
		return jsonShape
	default:
		return jsonPassword // a typo must not open the field
	}
}

func indirect(t reflect.Type) reflect.Type {
	if t.Kind() == reflect.Pointer {
		return t.Elem()
	}

	return t
}

// canHoldTags reports whether a value of t may contain a struct.
func canHoldTags(t reflect.Type) bool {
	for range maxElemDepth {
		switch t.Kind() { //nolint:exhaustive // other kinds hold no structs
		case reflect.Struct, reflect.Interface:
			return true
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			t = t.Elem()
		default:
			return false
		}
	}

	return true
}

// tagWalker collects the names of tagged fields.
type tagWalker struct {
	names map[string]jsonMode
	seen  map[visit]struct{} // a type with its own marshaler can hide a cycle from JSON
}

type visit struct {
	typ  reflect.Type
	ptr  uintptr
	len  int
	mode jsonMode
}

// walk collects names from v. inherited is the tag on an embedded v.
func (w *tagWalker) walk(v reflect.Value, inherited jsonMode) {
	switch v.Kind() { //nolint:exhaustive // other kinds hold no fields
	case reflect.Interface:
		w.walk(v.Elem(), inherited)
	case reflect.Pointer:
		if w.enter(v, 0, inherited) {
			w.walk(v.Elem(), inherited)
		}
	case reflect.Slice:
		if w.enter(v, v.Len(), inherited) {
			w.walkElems(v)
		}
	case reflect.Array:
		if canHoldTags(v.Type()) {
			w.walkElems(v)
		}
	case reflect.Map:
		if !w.enter(v, 0, inherited) {
			return
		}

		for it := v.MapRange(); it.Next(); {
			w.walk(it.Value(), jsonKeep)
		}
	case reflect.Struct:
		for _, f := range fieldsOf(v.Type()) {
			mode, below := max(f.mode, inherited), jsonKeep

			switch {
			case f.inline:
				below = mode
			case mode != jsonKeep:
				w.names[f.name] = max(w.names[f.name], mode)
			}

			if f.nested {
				w.walk(v.Field(f.index), below)
			}
		}
	}
}

func (w *tagWalker) walkElems(v reflect.Value) {
	for i := range v.Len() {
		w.walk(v.Index(i), jsonKeep)
	}
}

// enter reports whether v can hold tags and is met for the first time.
func (w *tagWalker) enter(v reflect.Value, length int, mode jsonMode) bool {
	if v.IsNil() || !canHoldTags(v.Type()) {
		return false
	}

	key := visit{typ: v.Type(), ptr: v.Pointer(), len: length, mode: mode}
	if _, ok := w.seen[key]; ok {
		return false
	}

	if w.seen == nil {
		w.seen = make(map[visit]struct{})
	}

	w.seen[key] = struct{}{}

	return true
}
