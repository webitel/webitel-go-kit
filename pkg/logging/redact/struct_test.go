package redact

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

type testChannel struct {
	AttemptID *int64 `json:"attempt_id,omitempty"`
	Channel   string `json:"channel"`
	Status    string `json:"status"`
	Timestamp int64  `json:"timestamp"`
}

type testType struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type testCommunication struct {
	Destination string   `json:"destination" redact:"pii"`
	Type        testType `json:"type"`
	Display     *string  `json:"display,omitempty" redact:"pii"`
	Description string   `json:"description,omitempty" redact:"pii"`
}

type testDistribute struct {
	QueueID       int               `json:"queue_id"`
	QueueName     string            `json:"queue_name"`
	MemberName    *string           `json:"member_name" redact:"pii"`
	Communication testCommunication `json:"communication"`
	Variables     map[string]string `json:"variables" redact:"pii"`
	HasReporting  bool              `json:"has_reporting"`
}

type testDistributeEvent struct {
	testChannel

	Distribute testDistribute `json:"distribute"`
}

type testEvent struct {
	Name   string `json:"event"`
	UserID int64  `json:"user_id"`
	Data   any    `json:"data"`
}

func newTestEvent(variables map[string]string) testEvent {
	id, name := int64(5501), "Ivan Petrenko"

	return testEvent{Name: "channel", UserID: 12, Data: testDistributeEvent{
		testChannel: testChannel{AttemptID: &id, Channel: "call", Status: "distribute", Timestamp: 1766412345678},
		Distribute: testDistribute{
			QueueID:    7,
			QueueName:  "Sales",
			MemberName: &name,
			Communication: testCommunication{
				Destination: "380501234567",
				Type:        testType{ID: 1, Name: "mobile"},
				Display:     &name,
				Description: "home",
			},
			Variables: variables,
		},
	}}
}

// newLargeTestEvent returns an event of about 1 KB.
func newLargeTestEvent() testEvent {
	variables := make(map[string]string, 20)
	for i := range 20 {
		variables[fmt.Sprintf("var_%d", i)] = "value of the variable"
	}

	return newTestEvent(variables)
}

var testVariables = map[string]string{"city": "Kyiv", "n": "5", "token": "abcd"}

const maskedTestEvent = `{"event":"channel","user_id":12,"data":{"attempt_id":5501,"channel":"call","status":"distribute",` +
	`"timestamp":1766412345678,"distribute":{"queue_id":7,"queue_name":"Sales","member_name":"str(13)",` +
	`"communication":{"destination":"38******4567","type":{"id":1,"name":"mobile"},"display":"str(13)","description":"str(4)"},` +
	`"variables":{"city":"str(4)","n":"5","token":"***"},"has_reporting":false}}}`

type testPerson struct {
	Name string `redact:"pii"`
	Age  int
}

type testContact struct {
	Email string `json:"email"`
	City  string `json:"city,omitempty"`
}

type testMarshaler struct {
	Name   string `json:"name" redact:"pii"`
	Parent any    `json:"parent"`
	err    error
}

func (m *testMarshaler) MarshalJSON() ([]byte, error) {
	return []byte(`{"name":"` + m.Name + `"}`), m.err
}

func TestStruct(t *testing.T) {
	event := newTestEvent(testVariables)
	ivan := testPerson{Name: "Ivan", Age: 33}

	cyclic := &testMarshaler{Name: "Ivan"}
	cyclic.Parent = cyclic

	for name, tt := range map[string]struct {
		in   any
		want string
	}{
		"event":             {event, maskedTestEvent},
		"pointer":           {&event, maskedTestEvent},
		"nil":               {nil, `null`},
		"nil pointer":       {(*testPerson)(nil), `null`},
		"not a struct":      {"Ivan", `"Ivan"`},
		"slice":             {[]testPerson{ivan, {Name: "Olha"}}, `[{"Name":"str(4)","Age":33},{"Name":"str(4)","Age":0}]`},
		"array of pointers": {[2]*testPerson{&ivan}, `[{"Name":"str(4)","Age":33},null]`},
		"map":               {map[string]testPerson{"Ivan": ivan}, `{"Ivan":{"Name":"str(4)","Age":33}}`},
		"map of any":        {map[string]any{"a": []any{1, nil, &ivan}}, `{"a":[1,null,{"Name":"str(4)","Age":33}]}`},
		"nil fields": {
			testDistribute{},
			`{"queue_id":0,"queue_name":"","member_name":null,"communication":{"destination":"","type":{"id":0,"name":""}},"variables":null,"has_reporting":false}`,
		},
		"tag on a struct": {
			struct {
				Contact testContact `json:"contact" redact:"pii"`
			}{testContact{Email: "bob@example.com", City: "Kyiv"}},
			`{"contact":{"email":"***@example.com","city":"str(4)"}}`,
		},
		"tag on an embedded struct": {
			struct {
				testContact `redact:"pii"`

				Status string `json:"status"`
			}{testContact{Email: "bob@example.com", City: "Kyiv"}, "new"},
			`{"email":"***@example.com","city":"str(4)","status":"new"}`,
		},
		"tag on an embedded pointer": {
			struct {
				*testContact `redact:"secret"`
			}{&testContact{Email: "bob@example.com"}},
			`{"email":"***"}`,
		},
		"named embedded struct": {
			struct {
				testPerson `json:"person"`
			}{ivan},
			`{"person":{"Name":"str(4)","Age":33}}`,
		},
		"secret below a tag": {
			struct {
				Body any `json:"body" redact:"pii"`
			}{struct {
				Code string `json:"code" redact:"secret"`
				N    int    `json:"n"`
			}{"380501234567", 1}},
			`{"body":{"code":"***","n":1}}`,
		},
		"secret number": {
			struct {
				Pin  int  `json:"pin" redact:"secret"`
				Good bool `json:"good" redact:"secret"`
				Age  int  `json:"age" redact:"pii"`
			}{1234, true, 33},
			`{"pin":"***","good":true,"age":33}`,
		},
		"unknown tag value": {
			struct {
				A string `json:"a" redact:"PII"`
				B string `json:"b" redact:""`
				C string `json:"c" redact:"pii,omitempty"`
			}{"Ivan", "Ivan", "Ivan"},
			`{"a":"***","b":"***","c":"***"}`,
		},
		"secret name without a tag": {
			struct {
				Token    string `json:"access_token"`
				Password int
			}{"abcd", 1234},
			`{"access_token":"***","Password":"***"}`,
		},
		"skipped fields": {
			struct {
				A      string `json:"-" redact:"pii"`
				status string `redact:"pii"`
				Status string `json:"status"`
			}{"Ivan", "Ivan", "new"},
			`{"status":"new"}`,
		},
		"same name without a tag": {
			struct {
				Contact testCommunication `json:"contact"`
				Text    string            `json:"description"`
			}{testCommunication{}, "Ivan"},
			`{"contact":{"destination":"","type":{"id":0,"name":""}},"description":"str(4)"}`,
		},
		"own marshaler with a cycle": {cyclic, `{"name":"str(4)"}`},
		"HTML characters":            {testType{Name: "<b>"}, `{"id":0,"name":"<b>"}`},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, Struct(tt.in).String())
		})
	}
}

func TestStruct_MarshalError(t *testing.T) {
	assert.Equal(t, "redact: cannot marshal struct { C chan int }: *json.UnsupportedTypeError", Struct(struct{ C chan int }{}).String())
	assert.Equal(t, "redact: cannot marshal *redact.testMarshaler: *json.MarshalerError", Struct(&testMarshaler{err: errors.New("bad name Ivan")}).String())
}

func TestStruct_KeepsValue(t *testing.T) {
	variables := maps.Clone(testVariables)
	event := newTestEvent(variables)

	_ = Struct(&event).String()

	assert.Equal(t, newTestEvent(testVariables), event)
}

func TestStruct_ConcurrentFirstUse(t *testing.T) {
	structFields.Clear()

	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			assert.Equal(t, maskedTestEvent, Struct(newTestEvent(testVariables)).String())
		})
	}

	wg.Wait()
}

type countingMarshaler struct{ calls *int }

func (m countingMarshaler) MarshalJSON() ([]byte, error) {
	*m.calls++

	return []byte(`{}`), nil
}

func TestStruct_DisabledLevel(t *testing.T) {
	calls := 0
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	log.DebugContext(t.Context(), "dropped", slog.Any("body", Struct(countingMarshaler{&calls})))
	assert.Zero(t, calls)

	log.InfoContext(t.Context(), "written", slog.Any("body", Struct(countingMarshaler{&calls})))
	assert.Equal(t, 1, calls)
}

func BenchmarkStruct(b *testing.B) {
	event := newLargeTestEvent()

	b.Run("rendered", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			_ = Struct(event).String()
		}
	})
	b.Run("disabled level", func(b *testing.B) {
		log := slog.New(slog.NewTextHandler(io.Discard, nil))

		b.ReportAllocs()

		for b.Loop() {
			log.DebugContext(b.Context(), "publish", slog.Any("body", Struct(event)))
		}
	})
	b.Run("parallel", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				_ = Struct(event).String()
			}
		})
	})
}

type (
	testTree map[string]testTree
	testList []testList
)

func TestStruct_RecursiveType(t *testing.T) {
	v := struct {
		Name string `redact:"pii"`
		Tree testTree
		List testList
	}{"Ivan", testTree{"a": {"b": nil}}, testList{{}, nil}}

	assert.Equal(t, `{"Name":"str(4)","Tree":{"a":{"b":null}},"List":[[],null]}`, Struct(v).String())
}
