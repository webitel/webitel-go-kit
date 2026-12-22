package redact

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Broken JSON of 128 KB.
var (
	brokenNested = strings.Repeat(`{"a":`, 128<<10/5)
	brokenKeys   = strings.Repeat(`{"`, 64<<10)
)

func TestJSON(t *testing.T) {
	const secret = "S3cr3tValue-9f8e7d"

	tag := secretTag(secret)
	keys := []string{"name", "destination", "variables"}

	for name, tt := range map[string]struct{ in, want string }{
		"event": {
			`{"member_id":5501,"destination":"380501234567","variables":{"note":"Ivan","n":1},"token":"abcd"}`,
			`{"member_id":5501,"destination":"38******4567","variables":{"note":"str(4)","n":1},"token":"***"}`,
		},
		"formatting": {
			"{\n  \"z\" : 1.50 ,\n  \"name\" :\t\"Ivan\" ,\n  \"a\": \"<b>\\u0041\"\n}\n",
			"{\n  \"z\" : 1.50 ,\n  \"name\" :\t\"str(4)\" ,\n  \"a\": \"<b>\\u0041\"\n}\n",
		},
		"nested below a key": {
			`{"variables":{"a":{"b":["Ivan",{"c":"Olha"}]}},"x":"Ivan"}`,
			`{"variables":{"a":{"b":["str(4)",{"c":"str(4)"}]}},"x":"Ivan"}`,
		},
		"key at different depths": {
			`{"name":"Ivan","a":{"name":"Olha","b":[{"name":"Petro"}]},"name":"Ivan"}`,
			`{"name":"str(4)","a":{"name":"str(4)","b":[{"name":"str(5)"}]},"name":"str(4)"}`,
		},
		"other form of a key":    {`{"Name":"Ivan","member.na-me":"Ivan"}`, `{"Name":"str(4)","member.na-me":"str(4)"}`},
		"part of a key":          {`{"queue_name":"sales","names":"a b"}`, `{"queue_name":"sales","names":"a b"}`},
		"escaped key":            {`{"n\u0061me":"Ivan"}`, `{"n\u0061me":"str(4)"}`},
		"escaped quotes":         {`{"name":"I\"v\\","x":"\"name\":\"y\""}`, `{"name":"str(4)","x":"\"name\":\"y\""}`},
		"unicode escapes":        {`{"name":"\u0406\u0432\u0430\u043d","destination":"\u002b380501234567"}`, `{"name":"str(4)","destination":"+38******4567"}`},
		"surrogate pair":         {`{"name":"\ud83d\ude00"}`, `{"name":"str(1)"}`},
		"unchanged escape":       {`{"name":"\u0031001"}`, `{"name":"\u0031001"}`},
		"invalid UTF-8":          {"{\"name\":\"a\xffb\",\"x\":\"\xff\"}", "{\"name\":\"str(3)\",\"x\":\"\xff\"}"},
		"secret":                 {`{"access_token":"` + secret + `"}`, `{"access_token":"` + tag + `"}`},
		"secret in a list":       {`{"headers":{"Authorization":["` + secret + `"]}}`, `{"headers":{"Authorization":["` + tag + `"]}}`},
		"secret below a key":     {`{"variables":{"token":"` + secret + `"}}`, `{"variables":{"token":"` + tag + `"}}`},
		"key below a secret":     {`{"credentials":{"name":"` + secret + `"}}`, `{"credentials":{"name":"` + tag + `"}}`},
		"number as a password":   {`{"password": 1234,"pwd":[1,{"n":-2.5e3}],"n":1}`, `{"password": "***","pwd":["***",{"n":"***"}],"n":1}`},
		"number as a token":      {`{"message_token":42}`, `{"message_token":42}`},
		"flags and nulls":        {`{"has_password":true,"password":null,"token":"","name":false}`, `{"has_password":true,"password":null,"token":"","name":false}`},
		"already masked":         {`{"name":"str(4)","destination":"38******4567","token":"` + tag + `"}`, `{"name":"str(4)","destination":"38******4567","token":"` + tag + `"}`},
		"list at the top":        {`[{"name":"Ivan"},1,"x",{"name":"Olha"}]`, `[{"name":"str(4)"},1,"x",{"name":"str(4)"}]`},
		"several documents":      {`{"name":"Ivan"}{"name":"Olha"} {"token":"a"}`, `{"name":"str(4)"}{"name":"str(4)"} {"token":"***"}`},
		"text around":            {`got { {"name":"Ivan"} in 5s, "name":1`, `got { {"name":"str(4)"} in 5s, "name":1`},
		"JSON in a string":       {`{"body":"{\"name\":\"Ivan\"}"}`, `{"body":"{\"name\":\"str(4)\"}"}`},
		"malformed value of key": {`{"name":'Ivan',"n":1}`, `{"name":"***`},
		"malformed below a key":  {`{"variables":{"a":"b" "Ivan"},"n":1}`, `{"variables":{"a":"str(1)" "***`},
		"cut escape":             {`{"name":"Ivan\`, `{"name":"***`},
		"cut below a key":        {`{"variables":{"a":"b","no`, `{"variables":{"a":"str(1)","***`},
		"cut before a value":     {`{"name": `, `{"name": `},
		"not JSON":               {"not json", "not json"},
		"cut elsewhere":          {`{"name":"Ivan","x":"te`, `{"name":"str(4)","x":"te`},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, JSON([]byte(tt.in), keys...).String())
		})
	}
}

func TestJSON_NoKeys(t *testing.T) {
	assert.Equal(t, `{"name":"Ivan","token":"***"}`, JSON([]byte(`{"name":"Ivan","token":"abcd"}`)).String())
	assert.Empty(t, JSON(nil).String())
}

func TestJSON_StaysLinear(t *testing.T) {
	for _, in := range []string{
		brokenNested,
		brokenKeys,
		strings.Repeat(`{`, 128<<10),
		strings.Repeat(`{}`, 64<<10),
		`{"` + strings.Repeat(`\"{`, 128<<10/3),
		`{"name":` + strings.Repeat(`[`, 128<<10),
	} {
		at := time.Now()
		_ = JSON([]byte(in), "name").String()
		assert.Less(t, time.Since(at), time.Second, in[:8])
	}
}

// Z and 7 occur only in the values to hide.
func TestJSON_CutAnywhere(t *testing.T) {
	const in = `{"id":1,"name":"ZZ\"Z","variables":{"a":["ZZZ",{"b":"\u005aZ"}],"c":"ZZ"},"password":777,"token":"ZZZZ","x":[{"name":"ZZ"}]}`

	full := JSON([]byte(in), "name", "variables").String()
	require.True(t, json.Valid([]byte(full)), full)

	for i := range len(in) + 1 {
		got := JSON([]byte(in[:i]), "name", "variables").String()
		assert.NotContains(t, got, "Z", in[:i])
		assert.NotContains(t, got, "7", in[:i])
		assert.NotContains(t, got, `\u005a`, in[:i])
	}
}

func TestJSON_KeepsInput(t *testing.T) {
	in := []byte(`{"name":"Ivan"}`)
	_ = JSON(in, "name").String()
	assert.Equal(t, `{"name":"Ivan"}`, string(in))
}

func TestLazy(t *testing.T) {
	calls := 0
	text := Lazy(func() string {
		calls++

		return "text"
	})

	var out strings.Builder

	log := slog.New(slog.NewTextHandler(&out, nil))
	log.DebugContext(t.Context(), "dropped", slog.Any("body", text))
	assert.Zero(t, calls)

	log.InfoContext(t.Context(), "written", slog.Any("body", text))
	assert.Equal(t, 1, calls)
	assert.Contains(t, out.String(), "body=text")
}

// newTestBody returns an event with the given number of variables, about 1 KB for 20.
func newTestBody(variables int) []byte {
	var out strings.Builder

	out.WriteString(`{"event":"channel","user_id":12,"data":{"attempt_id":5501,"channel":"call","status":"distribute",` +
		`"timestamp":1766412345678,"distribute":{"queue_id":7,"queue_name":"Sales","member_name":"Ivan Petrenko",` +
		`"communication":{"destination":"380501234567","type":{"id":1,"name":"mobile"},"description":"home"},"variables":{`)

	for i := range variables {
		if i > 0 {
			out.WriteByte(',')
		}

		fmt.Fprintf(&out, `"var_%d":"value of the variable"`, i)
	}

	out.WriteString(`},"has_reporting":true}}}`)

	return []byte(out.String())
}

func BenchmarkJSON(b *testing.B) {
	event := newTestBody(20)

	large := []byte("[" + strings.Repeat(string(event)+",", 128<<10/len(event)) + "null]")
	require.True(b, json.Valid(large))

	for _, bb := range []struct {
		name string
		data []byte
	}{
		{"event", event},
		{"valid 128 KB", large},
		{"broken nested 128 KB", []byte(brokenNested)},
		{"broken keys 128 KB", []byte(brokenKeys)},
	} {
		b.Run(bb.name, func(b *testing.B) {
			b.SetBytes(int64(len(bb.data)))
			b.ReportAllocs()

			for b.Loop() {
				_ = JSON(bb.data, "member_name", "destination", "description", "display", "variables").String()
			}
		})
	}
}
