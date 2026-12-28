package ai

import (
	"context"
	"encoding/json"
	"math"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// uuid has the shape of google/uuid and gofrs/uuid.
type uuid [16]byte

func (*uuid) UnmarshalText([]byte) error { return nil }

type ownJSON struct{ A int }

func (*ownJSON) UnmarshalJSON([]byte) error { return nil }

type tree struct {
	Children []tree `json:"children"`
}

func toolOf[In any](opts ...ToolOption) Tool {
	return NewTool("f", "", func(context.Context, In) (int, error) { return 0, nil }, opts...)
}

func schemaJSON(t *testing.T, tool Tool) string {
	t.Helper()

	raw, err := mustTools(t, tool).Definitions()[0].GetParameters().MarshalJSON()
	require.NoError(t, err)

	return string(raw)
}

func TestNewToolSchema(t *testing.T) {
	type owner struct {
		Phone string `json:"phone"`
	}

	type args struct {
		Priority string          `json:"priority" jsonschema:"How urgent it is"`
		Days     int             `json:"days" jsonschema:"Term in days"`
		Share    float64         `json:"share,omitempty"`
		Tags     []string        `json:"tags,omitempty"`
		Owner    *owner          `json:"owner,omitempty"`
		ID       uuid            `json:"id,omitzero"`
		From     netip.Addr      `json:"from,omitzero"`
		At       time.Time       `json:"at,omitzero"`
		File     []byte          `json:"file,omitempty"`
		Extra    json.RawMessage `json:"extra,omitempty"`
		Hidden   ownJSON         `json:"-"`
	}

	got := schemaJSON(t, toolOf[args](
		WithEnum("priority", "low", "high"),
		WithEnum("tags", "a", "b"),
		WithRange("days", 1, 30),
		WithRange("share", 0, 0.5),
	))

	assert.JSONEq(t, `{
		"type": "object",
		"additionalProperties": false,
		"required": ["priority", "days"],
		"properties": {
			"priority": {"type": "string", "description": "How urgent it is", "enum": ["low", "high"]},
			"days": {"type": "integer", "description": "Term in days (from 1 to 30)", "minimum": 1, "maximum": 30},
			"share": {"type": "number", "description": "(from 0 to 0.5)", "minimum": 0, "maximum": 0.5},
			"tags": {"type": "array", "items": {"type": "string", "enum": ["a", "b"]}},
			"owner": {
				"type": "object", "additionalProperties": false,
				"required": ["phone"], "properties": {"phone": {"type": "string"}}
			},
			"id": {"type": "string"},
			"from": {"type": "string"},
			"at": {"type": "string", "format": "date-time"},
			"file": {"type": "string"},
			"extra": true
		}
	}`, got)
	assert.JSONEq(t, schemaJSON(t, toolOf[city]()), schemaJSON(t, toolOf[*city]()), "a pointer is the same")
}

func TestNewToolWithoutArguments(t *testing.T) {
	definition := mustTools(t, toolOf[struct{}]()).Definitions()[0]
	assert.Nil(t, definition.GetParameters())
}

func TestNewToolWithSchema(t *testing.T) {
	const schema = `{"type":"object","properties":{"a":{"type":"string"}}}`

	tool := NewToolWithSchema("f", "", schema, func(context.Context, map[string]any) (int, error) { return 0, nil })

	assert.JSONEq(t, schema, schemaJSON(t, tool))
}

func TestNewToolSchemaFailures(t *testing.T) {
	type args struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}

	for name, tt := range map[string]struct {
		tool Tool
		want string
	}{
		"map":               {toolOf[map[string]any](), "NewToolWithSchema"},
		"raw":               {toolOf[json.RawMessage](), "NewToolWithSchema"},
		"time":              {toolOf[time.Time](), "not an object"},
		"own JSON":          {toolOf[struct{ A []ownJSON }](), "in its own way"},
		"recursive":         {toolOf[tree](), "cycle"},
		"function":          {toolOf[struct{ F func() }](), "unsupported"},
		"enum of nothing":   {toolOf[args](WithEnum("nme", "a")), `no argument "nme"`},
		"enum of a number":  {toolOf[args](WithEnum("count", "a")), "not a string"},
		"empty enum":        {toolOf[args](WithEnum("name")), "no values"},
		"range of nothing":  {toolOf[args](WithRange("cout", 1, 2)), `no argument "cout"`},
		"range of a string": {toolOf[args](WithRange("name", 1, 2)), "not a number"},
		"reversed range":    {toolOf[args](WithRange("count", 2, 1)), "above"},
		"NaN":               {toolOf[args](WithRange("count", math.NaN(), 1)), "above"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewTools(tt.tool)
			require.ErrorContains(t, err, `tool "f"`)
			require.ErrorContains(t, err, tt.want)
		})
	}
}
