package redact

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

type (
	testID     string
	testNumber int
	testText   string
)

func (s testText) String() string { return string(s) }

type testPanic struct{ Name string }

func (testPanic) String() string { panic("boom") }

type testPanicJSON struct{}

func (testPanicJSON) MarshalJSON() ([]byte, error) { panic("boom") }

func TestAttr(t *testing.T) {
	tag := secretTag(testSecret)
	now := time.Now()
	id := int64(5)

	for name, tt := range map[string]struct {
		name  string
		value any
		want  any
	}{
		"text":                          {"url", "https://a.b/?token=" + testSecret, "https://a.b/?token=" + tag},
		"clean text":                    {"table", "wbt_contacts", "wbt_contacts"},
		"secret name":                   {"http.request.header.X-Webitel-Access", testSecret, tag},
		"secret name with a scheme":     {"authorization", "Bearer " + testSecret, "Bearer " + tag},
		"password like a scheme":        {"password", "Basic instinct", "***"},
		"empty secret":                  {"token", "", ""},
		"common name":                   {"code", "404", "404"},
		"number":                        {"code", 404, 404},
		"number under a secret name":    {"token", 5, 5},
		"number under a password name":  {"password", 1234, "***"},
		"named number":                  {"pwd", testNumber(5), "***"},
		"boolean":                       {"password", true, true},
		"nil":                           {"password", nil, nil},
		"nil pointer":                   {"password", (*url.URL)(nil), nil},
		"NaN":                           {"n", math.Inf(1), math.Inf(1)},
		"time":                          {"at", now, now},
		"duration":                      {"in", time.Second, time.Second},
		"error":                         {"error", errors.New("Bearer " + testSecret), "Bearer " + tag},
		"stringer":                      {"x", testText("Bearer " + testSecret), "Bearer " + tag},
		"stringer under a secret name":  {"token", testText(testSecret), tag},
		"stringer with a panic":         {"x", testPanic{"Ivan"}, "%!v(PANIC=String method: boom)"},
		"lazy":                          {"body", JSON([]byte(`{"name":"Ivan","token":"abc"}`), "name"), `{"name":"str(4)","token":"***"}`},
		"named string":                  {"token", testID(testSecret), tag},
		"bytes":                         {"body", []byte(`{"token":"abc"}`), `{"token":"***"}`},
		"bytes of invalid UTF-8":        {"body", []byte("\xff\x00"), []byte("\xff\x00")},
		"secret in invalid UTF-8":       {"body", []byte("\xff{\"token\":\"abc\"}"), "\uFFFD{\"token\":\"***\"}"},
		"bytes under a secret name":     {"token", []byte("\xff\x00"), "***"},
		"map":                           {"h", map[string]any{"b": 1.5, "a": "<x>", "Cookie": []string{"a", "b"}}, json.RawMessage(`{"Cookie":["***","***"],"a":"<x>","b":1.5}`)},
		"map under a secret name":       {"credentials", map[string]any{"user": "a", "n": 1}, json.RawMessage(`{"n":1,"user":"***"}`)},
		"map under a password name":     {"passwd", map[string]any{"user": "a", "n": 1}, json.RawMessage(`{"n":"***","user":"***"}`)},
		"list of URLs":                  {"urls", []any{1, "https://a.b/?x=1&token=abc"}, json.RawMessage(`[1,"https://a.b/?x=1&token=***"]`)},
		"list under a secret name":      {"authorization", []string{"Bearer " + testSecret}, json.RawMessage(`["Bearer ` + tag + `"]`)},
		"struct with tags":              {"event", newTestEvent(testVariables), json.RawMessage(maskedTestEvent)},
		"pointer to a number":           {"n", &id, json.RawMessage(`5`)},
		"raw JSON":                      {"body", json.RawMessage(`{"token":"abc"}`), json.RawMessage(`{"token":"***"}`)},
		"value that cannot be JSON":     {"c", struct{ C chan int }{}, "redact: cannot marshal struct { C chan int }: *json.UnsupportedTypeError"},
		"marshaler with a panic":        {"c", testPanicJSON{}, "redact: cannot marshal redact.testPanicJSON: panic"},
		"JSON document in a map string": {"m", map[string]string{"body": `{"token":"abc"}`}, json.RawMessage(`{"body":"{\"token\":\"***\"}"}`)},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, new(Scope).Attr(tt.name, tt.value))
		})
	}
}

func TestAttr_KeepsValue(t *testing.T) {
	headers := map[string][]string{"Authorization": {"Bearer " + testSecret}}
	body := []byte(`{"token":"abc"}`)

	_ = new(Scope).Attr("headers", headers)
	_ = new(Scope).Attr("body", body)

	assert.Equal(t, map[string][]string{"Authorization": {"Bearer " + testSecret}}, headers)
	assert.Equal(t, `{"token":"abc"}`, string(body))
}

func BenchmarkAttr(b *testing.B) {
	for _, bb := range []struct {
		name, key string
		value     any
	}{
		{"ordinary string", "call_id", "5f0c1e2a-0d1b-4c3e-9f00-1234567890ab"},
		{"number", "attempt_id", 5501},
		{"map of headers", "headers", map[string]string{
			"Authorization": "Bearer " + testSecret, "Content-Type": "application/json", "Host": "crm.example.com", "X-Request-Id": "812345",
		}},
	} {
		b.Run(bb.name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_ = new(Scope).Attr(bb.key, bb.value)
			}
		})
	}
}

// Formats of records seen in production. The secret must go, the text in keep must stay.
var recordFormats = map[string]struct {
	name   string
	value  any
	secret string
	keep   []string
}{
	"JSON body in an attribute": {
		"data", `{"access_token":"` + testSecret + `","bot":{"id":12,"metadata":{"webhook":"https://a.b/c"}}}`, testSecret,
		[]string{`"id":12`, "https://a.b/c"},
	},
	"nested secret in a JSON body": {
		"data", `{"bot":{"id":12,"metadata":{"secret":"` + testSecret + `","webhook":"https://a.b/c"}}}`, testSecret,
		[]string{`"id":12`, "https://a.b/c"},
	},
	"request arguments with headers": {
		"args",
		map[string]any{"url": "https://crm/api", "method": "POST", "headers": map[string]any{"Authorization": "Bearer " + testSecret}},
		testSecret,
		[]string{"https://crm/api", "POST", "Bearer ***"},
	},
	"arguments with a DSN": {
		"args",
		map[string]any{"dsn": "postgres://u:" + testSecret + "@db:5432/crm"},
		testSecret,
		[]string{"postgres://u:", "@db:5432/crm"},
	},
	"HTTP client error": {
		"msg", `Get "https://crm/api?phone=1&token=` + testSecret + `": context deadline exceeded: timeout`, testSecret,
		[]string{"https://crm/api?phone=1&token=", "timeout"},
	},
	"HTTP client error with a bot token": {
		"msg", `Post "https://api.telegram.org/bot123456789:AAGh` + testSecret + testSecret + `/sendMessage": EOF`, testSecret,
		[]string{"api.telegram.org/bot123456789:", "/sendMessage", "EOF"},
	},
	"indented JSON as a message": {
		"msg", "{\n\t\"Endpoints\": [\n\t\t\"sofia/sip/100@example.com\"\n\t],\n\t\"Variables\": {\n\t\t\"wbt_push_fcm\": \"" + testSecret + "\"\n\t}\n}", testSecret,
		[]string{"\t\t\"sofia/sip/100@example.com\"\n\t]"},
	},
	"error with a token in a URL": {
		"error", fmt.Errorf(`send: %w`, &url.Error{Op: "Get", URL: "https://a.b/v1/me?access_token=" + testSecret + "&fields=id", Err: fmt.Errorf("EOF")}), testSecret,
		[]string{"https://a.b/v1/me?", "fields=id", "EOF"},
	},
	"token in an attribute": {"token", testSecret, testSecret, []string{"***"}},
	"error with a device token": {
		"error", `Post "https://api.push.apple.com/3/device/` + testHex + `": EOF`, testHex,
		[]string{"https://api.push.apple.com/3/device/", "EOF"},
	},
	"presigned URL": {
		"url", "https://s3.example.com/file.pdf?X-Amz-Expires=60&X-Amz-Signature=" + testSecret, testSecret,
		[]string{"https://s3.example.com/file.pdf?X-Amz-Expires=60"},
	},
	"HTTP dump": {
		"msg", "POST /token HTTP/1.1\r\nHost: idp\r\nAuthorization: Basic " + base64.StdEncoding.EncodeToString([]byte("trunk1:super")) + "\r\n\r\n",
		base64.StdEncoding.EncodeToString([]byte("trunk1:super")),
		[]string{"POST /token HTTP/1.1\r\nHost: idp\r\nAuthorization: Basic ***"},
	},
}

func TestRecordFormats(t *testing.T) {
	for name, tt := range recordFormats {
		t.Run(name, func(t *testing.T) {
			got := fmt.Sprintf("%s", new(Scope).Attr(tt.name, tt.value))
			assert.NotContains(t, got, tt.secret)

			for _, s := range tt.keep {
				assert.Contains(t, got, s)
			}
		})
	}
}
