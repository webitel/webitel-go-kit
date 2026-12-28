package ai

import (
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"google.golang.org/protobuf/types/known/structpb"
)

// ToolOption narrows the arguments of a function made with NewTool.
type ToolOption struct {
	apply func(args *jsonschema.Schema) error
}

// WithEnum lists the only values that a string argument may have. For an argument
// that is a list of strings, it is the values of its items. field is the JSON name.
func WithEnum(field string, values ...string) ToolOption {
	return ToolOption{apply: func(args *jsonschema.Schema) error {
		s, err := argument(args, field)
		if err != nil {
			return err
		}

		if s.Type == "array" {
			s = s.Items
		}

		if s.Type != "string" {
			return fmt.Errorf("enum of %q: the argument is not a string", field)
		}

		if len(values) == 0 {
			return fmt.Errorf("enum of %q has no values", field)
		}

		s.Enum = make([]any, 0, len(values))
		for _, v := range values {
			s.Enum = append(s.Enum, v)
		}

		return nil
	}}
}

// WithRange sets the lowest and the highest value of a number, both allowed. field
// is the JSON name. The range is repeated in the description of the argument,
// because not every provider reads it from the schema.
func WithRange(field string, lowest, highest float64) ToolOption {
	return ToolOption{apply: func(args *jsonschema.Schema) error {
		s, err := argument(args, field)
		if err != nil {
			return err
		}

		if s.Type != "integer" && s.Type != "number" {
			return fmt.Errorf("range of %q: the argument is not a number", field)
		}

		// Written so that NaN fails too.
		if !(lowest <= highest) {
			return fmt.Errorf("range of %q: %v is above %v", field, lowest, highest)
		}

		s.Minimum, s.Maximum = &lowest, &highest
		s.Description = strings.TrimSpace(fmt.Sprintf("%s (from %s to %s)", s.Description, decimal(lowest), decimal(highest)))

		return nil
	}}
}

func decimal(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func argument(args *jsonschema.Schema, field string) (*jsonschema.Schema, error) {
	s, ok := args.Properties[field]
	if !ok {
		return nil, fmt.Errorf("there is no argument %q", field)
	}

	return s, nil
}

// schemaOf describes the arguments of a function by the type it takes.
func schemaOf(t reflect.Type, opts []ToolOption) (*structpb.Struct, error) {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("the arguments are %s, not a struct: describe them with NewToolWithSchema", t)
	}

	known := make(map[reflect.Type]*jsonschema.Schema)
	if err := ownForms(t, known, make(map[reflect.Type]bool)); err != nil {
		return nil, err
	}

	args, err := jsonschema.ForType(t, &jsonschema.ForOptions{TypeSchemas: known})
	if err != nil {
		return nil, err
	}

	if args.Type != "object" {
		return nil, fmt.Errorf("the arguments are %s, which is not an object in JSON", t)
	}

	withoutNull(args)

	for _, opt := range opts {
		if err := opt.apply(args); err != nil {
			return nil, err
		}
	}

	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}

	return parseSchema(raw)
}

func parseSchema(raw []byte) (*structpb.Struct, error) {
	s := &structpb.Struct{}
	if err := s.UnmarshalJSON(raw); err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}

	return s, nil
}

// ownForms finds the types inside t that JSON does not write by their fields, such
// as a UUID, which is an array of bytes in Go and a string in JSON.
func ownForms(t reflect.Type, known map[reflect.Type]*jsonschema.Schema, seen map[reflect.Type]bool) error {
	if seen[t] {
		return nil
	}

	seen[t] = true

	switch t {
	case reflect.TypeFor[time.Time]():
		known[t] = &jsonschema.Schema{Type: "string", Format: "date-time"}

		return nil
	case reflect.TypeFor[json.RawMessage]():
		known[t] = &jsonschema.Schema{}

		return nil
	case reflect.TypeFor[[]byte]():
		known[t] = &jsonschema.Schema{Type: "string"}

		return nil
	}

	if t.Kind() != reflect.Pointer && t.Kind() != reflect.Interface {
		switch p := reflect.PointerTo(t); {
		case p.Implements(reflect.TypeFor[json.Unmarshaler]()):
			return fmt.Errorf("%s reads JSON in its own way: describe the arguments with NewToolWithSchema", t)
		case p.Implements(reflect.TypeFor[encoding.TextUnmarshaler]()):
			known[t] = &jsonschema.Schema{Type: "string"}

			return nil
		}
	}

	if t.Kind() == reflect.Struct {
		for f := range t.Fields() {
			if !f.Anonymous && !f.IsExported() || f.Tag.Get("json") == "-" {
				continue
			}

			if err := ownForms(f.Type, known, seen); err != nil {
				return err
			}
		}

		return nil
	}

	if slices.Contains([]reflect.Kind{reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map}, t.Kind()) {
		return ownForms(t.Elem(), known, seen)
	}

	return nil
}

// withoutNull leaves one type where a pointer or a slice may also be null. A model
// omits an optional argument, and not every provider takes a list of types.
func withoutNull(s *jsonschema.Schema) {
	if s == nil {
		return
	}

	types := slices.DeleteFunc(slices.Clone(s.Types), func(t string) bool { return t == "null" })
	if len(types) == 1 {
		s.Type, s.Types = types[0], nil
	}

	for _, p := range s.Properties {
		withoutNull(p)
	}

	withoutNull(s.Items)
	withoutNull(s.AdditionalProperties)
}
