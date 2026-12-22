package redact

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testSecret = "S3cr3tValue-9f8e7d"
	testJWT    = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1g"
	testHex    = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
)

func TestString(t *testing.T) {
	tag := secretTag(testSecret)

	for name, tt := range map[string]struct{ in, want string }{
		"empty": {"", ""},

		"JSON in a text":             {`send {"token":"` + testSecret + `","n":1} in 5s`, `send {"token":"` + tag + `","n":1} in 5s`},
		"JSON in a JSON string":      {`{"body":"{\"a\":{\"pin\":1,\"token\":\"abc\"}}"}`, `{"body":"{\"a\":{\"pin\":1,\"token\":\"***\"}}"}`},
		"JSON three levels deep":     {`{"a":"{\"b\":\"{\\\"token\\\":\\\"abc\\\"}\"}"}`, `{"a":"{\"b\":\"{\\\"token\\\":\\\"***\\\"}\"}"}`},
		"quoted JSON in a text":      {`body="{\"token\":\"abc\",\"n\":1}" n=1`, `body="{\"token\":\"***\",\"n\":1}" n=1`},
		"JSON cut in a string":       {`{"body":"{\"x\":1,\"token\":\"abc\`, `{"body":"{\"x\":1,\"token\":\"***`},
		"JSON cut in a URL":          {`{"url":"https:\/\/a.b\/c?token=abc\u00`, `{"url":"https://a.b/c?token=***`},
		"JSON list of strings":       {`["https://a.b/?x=1\u0026token=abc","x"]`, `["https://a.b/?x=1\u0026token=***","x"]`},
		"URL in JSON":                {`{"url":"https://a.b/?token=abc&x=<1>","n":1}`, `{"url":"https://a.b/?token=***&x=<1>","n":1}`},
		"URL in HTML escaped JSON":   {`{"url":"https://a.b/?x=1\u0026token=abc"}`, `{"url":"https://a.b/?x=1\u0026token=***"}`},
		"URL in a JSON key":          {`{"https://u:abc@b.c/":1}`, `{"https://u:***@b.c/":1}`},
		"Authorization in JSON":      {`{"Authorization":["Bearer ` + testSecret + `"]}`, `{"Authorization":["Bearer ` + tag + `"]}`},
		"flags and nulls":            {`{"has_password":true,"token":null}`, `{"has_password":true,"token":null}`},
		"formatting of clean JSON":   {"{ \"a\" : [ 1.50, \"\\u0041\" ] }\n", "{ \"a\" : [ 1.50, \"\\u0041\" ] }\n"},
		"JSON with a raw line break": {"{\"a\":\"x\ny\",\"token\":\"abc\",\"b\":1}", "{\"a\":\"x\ny\",\"token\":\"***\",\"b\":1}"},
		"JSON with a template":       {`{"id":${id},"password":"abc","n":[NaN,{"pin":1}],"pwd": 12}`, `{"id":${id},"password":"***","n":[NaN,{"pin":1}],"pwd": "***"}`},
		"format in a malformed JSON": {`{"a":Bearer abc1}`, `{"a":Bearer ***}`},

		"URL password":                  {"postgres://u:" + testSecret + "@db:5432/crm?sslmode=off", "postgres://u:" + tag + "@db:5432/crm?sslmode=off"},
		"URL password and @ in a query": {"https://u:abc@a.b/?email=c@d.e", "https://u:***@a.b/?email=c@d.e"},
		"URL password without a user":   {"redis://:abc@db/0", "redis://:***@db/0"},
		"URL password with @":           {"postgres://u:a@b/c@db/crm", "postgres://u:***@db/crm"},
		"URL password with a slash":     {"dial postgres://u:ab/cd@db/crm failed", "dial postgres://u:***@db/crm failed"},
		"URL password with digits":      {"postgres://u:1234@db:5432/crm postgres://u:12,ab@db", "postgres://u:***@db:5432/crm postgres://u:***@db"},
		"URL password without a host":   {"dial postgres://u:ab/cd failed", "dial postgres://u:*** failed"},
		"URL password without scheme":   {"${proto}://u:abc@db", "${proto}://u:***@db"},
		"URL user without a password":   {"ssh://git@a.b/c", "ssh://git@a.b/c"},
		"URL query":                     {"https://a.b/c?x=%20&access_token=" + testSecret + "&y=a+b&code=1#z", "https://a.b/c?x=%20&access_token=" + tag + "&y=a+b&code=***#z"},
		"URL query, escaped name":       {"https://a.b/?access%5Ftoken=abc&sig=1&key=2", "https://a.b/?access%5Ftoken=***&sig=***&key=***"},
		"URL query, empty value":        {"https://a.b/?token=&key&x=", "https://a.b/?token=&key&x="},
		"URL in a URL":                  {"https://a.b/?to=https://u:abc@c.d/?token=abc&x=1", "https://a.b/?to=https://u:***@c.d/?token=***&x=1"},
		"URL fragment":                  {"https://a.b/#access_token=abc&x=1", "https://a.b/#access_token=***&x=1"},
		"URL in a request line":         {"GET /oauth2/callback?state=1&code=abc HTTP/1.1", "GET /oauth2/callback?state=1&code=*** HTTP/1.1"},
		"URL in quotes":                 {`Get "https://a.b/?token=abc": EOF`, `Get "https://a.b/?token=***": EOF`},
		"URL without a scheme":          {"/wh/1?access_token=abc&x=1\n", "/wh/1?access_token=***&x=1\n"},
		"URL without a leading slash":   {"wh/1?access_token=abc", "wh/1?access_token=***"},
		"punctuation after a URL":       {"dial 'http://10.0.0.1:8500': refused (http://a:80), http://b:80.", "dial 'http://10.0.0.1:8500': refused (http://a:80), http://b:80."},
		"list of URLs":                  {"http://a:2379,http://b:2379", "http://a:2379,http://b:2379"},
		"list of hosts":                 {"postgres://a:5432,b:5432/crm", "postgres://a:5432,b:5432/crm"},
		"URL with a port and a path":    {"http://a.b:8080/c?x=1 http://a.b:80?x=1", "http://a.b:8080/c?x=1 http://a.b:80?x=1"},
		"port and @ in the path":        {"http://a.b:8080/users/bob@example.com", "http://a.b:8080/users/bob@example.com"},
		"template host":                 {"https://{host}/ https://{host}:80/c", "https://{host}/ https://{host}:80/c"},
		"broken URL":                    {"get https://a.b/%zz?x=1 failed", "get https://a.b/%zz?x=1 failed"},
		"colon in a path":               {"file:///c:/d https://a.b/c:d", "file:///c:/d https://a.b/c:d"},
		"question is not a URL":         {"why?code=1 or not a :// b", "why?code=1 or not a :// b"},
		"IPv6 URL":                      {"listen http://[::1]:80 http://[::1]", "listen http://[::1]:80 http://[::1]"},
		"code outside of a URL":         {"code=404 key=1 sig=9", "code=404 key=1 sig=9"},

		"JWT":                       {"got " + testJWT + ".", "got " + secretTag(testJWT+".")},
		"JWT with five parts":       {"eyJhbGciOiJkaXIifQ..aXY.Y3Q.dGFn end", secretTag("eyJhbGciOiJkaXIifQ..aXY.Y3Q.dGFn") + " end"},
		"one dot is not a JWT":      {"eyJhbGciOiJIUzI1NiJ9.eyJzdWIi", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIi"},
		"Bearer":                    {"Authorization: Bearer " + testSecret + "\r\nHost: a", "Authorization: Bearer " + tag + "\r\nHost: a"},
		"Bearer with a JWT":         {"Bearer " + testJWT, "Bearer " + secretTag(testJWT)},
		"bearer in a printed map":   {"map[authorization:[bearer 1|abc] x:[1]]", "map[authorization:[bearer ***] x:[1]]"},
		"Basic":                     {"Basic dXNlcjpwYXNz=", "Basic ***"},
		"Bearer without a value":    {"Bearer token is missing, basic settings, Basic", "Bearer token is missing, basic settings, Basic"},
		"bot token":                 {"https://a.b/bot123456:AAGh" + testSecret + "/send", "https://a.b/bot123456:" + secretTag("AAGh"+testSecret) + "/send"},
		"bot path without a token":  {"/bot123:short /bots/12345678901234567890", "/bot123:short /bots/12345678901234567890"},
		"PostgreSQL":                {"host=10.0.0.1 password=Qwe;rt@y user=u", "host=10.0.0.1 password=*** user=u"},
		"PostgreSQL, escaped space": {`password=ab\ cd user=u`, `password=*** user=u`},
		"PostgreSQL, quoted":        {`dial "password = 'Qw \'rty' sslpassword=abc port=1": refused`, `dial "password = *** sslpassword=*** port=1": refused`},
		"PostgreSQL, quote is open": {"password='Qw rty", "password=***"},
		"PostgreSQL in JSON":        {`{"dns":"host=a password=abc"}`, `{"dns":"host=a password=***"}`},
		"MySQL":                     {"user:Qw@r/t:y@tcp(10.0.0.1:3306)/crm", "user:***@tcp(10.0.0.1:3306)/crm"},
		"MySQL without a password":  {"user@tcp(10.0.0.1:3306)/crm", "user@tcp(10.0.0.1:3306)/crm"},
		"password in words":         {"password is empty, sip_auth_password=1 grant_type=password&x=1", "password is empty, sip_auth_password=1 grant_type=password&x=1"},
		"device token":              {"https://a.b/3/device/" + testHex, "https://a.b/3/device/" + secretTag(testHex)},
		"path like a device token":  {"/3/device/123 /3/devices/" + testHex, "/3/device/123 /3/devices/" + testHex},
		"ordinary text stays":       {"[1] connection refused: sip:100@10.0.0.1:5060 {ok}", "[1] connection refused: sip:100@10.0.0.1:5060 {ok}"},
		"SQL stays":                 {`SELECT "id" FROM wbt_contacts WHERE id = $1 AND a ? 'b'`, `SELECT "id" FROM wbt_contacts WHERE id = $1 AND a ? 'b'`},
		"ids and dates stay":        {"5f0c1e2a-0d1b-4c3e-9f00-1234567890ab 2026-12-22T10:00:00Z 812345", "5f0c1e2a-0d1b-4c3e-9f00-1234567890ab 2026-12-22T10:00:00Z 812345"},
		"invalid UTF-8 stays":       {"a\xff?b {\"x\":\"\xff\"}", "a\xff?b {\"x\":\"\xff\"}"},
		"masked and cut in a value": {"Bearer ***56d976, https://u:***56d976@a.b/?token=***56d976", "Bearer ***56d976, https://u:***56d976@a.b/?token=***56d976"},
	} {
		t.Run(name, func(t *testing.T) {
			got := String(tt.in)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, got, String(got), "masked twice")
		})
	}
}

func TestString_CleanTextDoesNotAllocate(t *testing.T) {
	for _, in := range []string{ordinaryLine, "[1] connection refused", "{1 abc} map[] {}", "done? yes"} {
		assert.Zero(t, testing.AllocsPerRun(100, func() { _ = String(in) }), in)
	}
}

func TestString_StaysLinear(t *testing.T) {
	for _, part := range []string{
		`{"a":`, `{"`, `{\"`, `{"a":"\x`, `,"`, `{"a",`, `["`, `[`, `{"a":"{\"`, `\`, "\n",
		"a://", "a://?b=", "a://%zz ", "a://u:p@", "a://?", "?", "&token=", "eyJ", "eyJa.", "Bearer ", "Basic 1", "/bot1:", "/3/device/",
	} {
		in := strings.Repeat(part, 32<<10/len(part))

		for _, in := range []string{in, `{"a":"` + in, "a://" + in} {
			at := time.Now()
			_ = String(in)
			assert.Less(t, time.Since(at), time.Second, in[:20])
		}
	}
}

func TestString_DeepNesting(t *testing.T) {
	escape := strings.NewReplacer(`"`, `\u0022`, `\`, `\u005c`)

	in := `{"token":"abc"}`
	for range 100 {
		in = `{"a":"` + escape.Replace(in) + `"}`
	}

	out := String(in)
	assert.True(t, json.Valid([]byte(out)))
	assert.NotContains(t, out, "abc")
	assert.Less(t, len(out), 10*len(in))
}

// Secrets are written in capitals, which occur nowhere else.
func TestString_Random(t *testing.T) {
	const secret = "SECRET7SECRET7SECRET7"

	runs := 100_000
	if testing.Short() {
		runs = 10_000
	}

	r := rand.New(rand.NewPCG(1, 1))
	pick := func(from ...string) string { return from[r.IntN(len(from))] }
	word := func() string {
		return pick("a", "x y", `"`, `\`, "{", "}", "[1]", "й", "\n", "<b>&", ",", ":", "?", "=", "a://b:1 ", "a@b.c", "%", "\u2028", "12", "")
	}

	var value func(depth int) (any, bool)

	value = func(depth int) (any, bool) {
		switch n := r.IntN(12); {
		case n < 3:
			return word() + word() + word(), true
		case n == 3:
			return []any{r.IntN(1000), true, nil}[r.IntN(3)], true
		case n == 4:
			return "https://u:" + secret + "@a.b/" + pick("", "?x=1"), false
		case n == 5:
			return "/x?a=1&token=" + secret, false
		case n == 6:
			return word() + " Bearer " + secret + " " + word(), false
		case n == 7 && depth > 0:
			v, clean := value(depth - 1)
			b, err := json.Marshal(map[string]any{"a": v})
			require.NoError(t, err)

			return string(b), clean
		case n == 8 && depth > 0:
			v, clean := value(depth - 1)

			return []any{v, 1}, clean
		case n < 11 && depth > 0:
			v, clean := value(depth - 1)

			return map[string]any{pick("a", "name", "код", `q"`): v, "n": r.IntN(9)}, clean
		default:
			return map[string]any{pick("token", "db_password", "Authorization"): pick("", "Bearer ") + secret}, false
		}
	}

	for range runs {
		v, clean := value(4)
		b, err := json.Marshal(v)
		require.NoError(t, err)

		in := string(b)
		if _, ok := v.(string); ok {
			in = fmt.Sprintf(`{"v":%s}`, b)
		}

		got := String(in)
		require.True(t, json.Valid([]byte(got)), "%s\n%s", in, got)
		require.NotContains(t, got, "SECRET", in)
		require.Equal(t, got, String(got), in)

		if clean {
			require.Equal(t, in, got)
		}

		cut := in[:r.IntN(len(in)+1)]
		require.NotContains(t, String(cut), secret, cut)
	}
}

const ordinaryLine = "attempt 5501 of member 812345 moved from queue sales to agent 77 in 35ms, " +
	"call 5f0c1e2a-0d1b-4c3e-9f00-1234567890ab answered by sip:100@10.0.0.1:5060"

func BenchmarkString(b *testing.B) {
	for _, bb := range []struct{ name, in string }{
		{"ordinary line", ordinaryLine},
		{"token in a URL", `Get "https://crm.example.com/api?phone=1&token=` + testSecret + `": context deadline exceeded`},
		{"JSON body", string(newTestBody(20))},
	} {
		b.Run(bb.name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_ = String(bb.in)
			}
		})
	}
}
