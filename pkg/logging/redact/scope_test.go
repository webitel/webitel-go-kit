package redact

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScope_Text(t *testing.T) {
	const value = `Zq"9<&>/ї+z`

	tag, own := secretTag(testSecret), secretTag(value)

	for name, tt := range map[string]struct {
		class  Class
		hidden string
		in     string
		want   string
	}{
		"text":                      {ClassSecret, testSecret, "x=" + testSecret + "; " + testSecret, "x=" + tag + "; " + tag},
		"part of a word":            {ClassSecret, testSecret, "x" + testSecret + "y", "x" + tag + "y"},
		"rules still work":          {ClassSecret, testSecret, "Bearer abc1 " + testSecret, "Bearer *** " + tag},
		"spaces around the value":   {ClassSecret, " " + testSecret + "\n", testSecret, tag},
		"as is":                     {ClassSecret, value, "a" + value + "b", "a" + own + "b"},
		"in a query":                {ClassSecret, value, "x=" + url.QueryEscape(value), "x=" + own},
		"in a path":                 {ClassSecret, value, "/a/" + url.PathEscape(value) + "/b", "/a/" + own + "/b"},
		"in a path of url.URL":      {ClassSecret, "Zq й/;x", (&url.URL{Path: "/a/Zq й/;x"}).String(), "/a/***"},
		"in encodeURIComponent":     {ClassSecret, "Zq (й)!x", "?a=Zq%20(%D0%B9)!x", "?a=***"},
		"a URL with a secret":       {ClassSecret, "https://a.b/Zq9?key=abc", "to https://a.b/Zq9?key=abc", "to " + secretTag("https://a.b/Zq9?key=abc")},
		"in JSON":                   {ClassSecret, value, `{"a":"x ` + `Zq\"9\u003c\u0026\u003e/ї+z` + `"}`, `{"a":"x ` + own + `"}`},
		"in JSON, other escapes":    {ClassSecret, value, `{"a":"\u005aq\"9<&>\/\u0457+z"}`, `{"a":"` + own + `"}`},
		"in cut JSON":               {ClassSecret, value, `a":"Zq\"9\u003c\u0026\u003e/ї+z","b`, `a":"` + own + `","b`},
		"in cut JSON, plain HTML":   {ClassSecret, value, `a":"Zq\"9<&>/ї+z","b`, `a":"` + own + `","b`},
		"in a number":               {ClassSecret, "1234", `{"pin":1234,"id":812345}`, `{"pin":"***","id":812345}`},
		"in a long number":          {ClassPII, "380501234567", `{"n":[380501234567]}`, `{"n":["38******4567"]}`},
		"a boolean":                 {ClassSecret, "true", `{"a":true}`, `{"a":"***"}`},
		"in a key":                  {ClassSecret, testSecret, `{"` + testSecret + `":1}`, `{"` + tag + `":1}`},
		"in a nested document":      {ClassSecret, "1234", `{"a":"{\"pin\":1234}"}`, `{"a":"{\"pin\":\"***\"}"}`},
		"short in a word":           {ClassSecret, "1234", "812345 x1234 1234й 1234_", "812345 x1234 1234й ***_"},
		"short after an escape":     {ClassSecret, "1234", `text=%201234&x="a\n1234"`, `text=%20***&x="a\n***"`},
		"short Cyrillic":            {ClassSecret, "Київ", "Київ Київський", "*** Київський"},
		"phone":                     {ClassPII, "+380501234567", "+380501234567 380501234567 0501234567", "+38******4567 38******4567 05****4567"},
		"phone without a plus":      {ClassPII, "380501234567", "%2B380501234567 0501234567", "+38******4567 05****4567"},
		"phone without a code":      {ClassPII, "0501234567", "+380501234567", "+38******4567"},
		"foreign phone":             {ClassPII, "+14155550100", "14155550100", "14*****0100"},
		"secret phone":              {ClassSecret, "+380501234567", "0501234567", "***"},
		"email":                     {ClassPII, "bob@example.com", "to bob%40example.com", "to ***@example.com"},
		"name":                      {ClassPII, "Ivan Petrenko", "to Ivan+Petrenko", "to str(13)"},
		"form that shows the value": {ClassPII, "1001", "ext 1001", "ext ***"},
		"unknown class":             {Class(9), "bob@example.com", "bob@example.com", "***"},
	} {
		t.Run(name, func(t *testing.T) {
			var s Scope

			assert.True(t, s.Hide(tt.class, tt.hidden))
			assert.Equal(t, tt.want, s.Text(tt.in))
			assert.False(t, s.Hides(tt.want))
		})
	}
}

func TestScope_Base64(t *testing.T) {
	for _, value := range []string{testSecret, "1234", "p@ss?>", "код>?>?>"} {
		var s Scope

		s.Hide(ClassSecret, value)

		for before := range 6 {
			for after := range 6 {
				in := []byte(strings.Repeat("a", before) + value + strings.Repeat("b", after))

				for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawURLEncoding} {
					text := enc.EncodeToString(in)
					got := s.Text("x " + text + " y")
					assert.Regexp(t, `^x [\w=]*\*\*\*[\w=]* y$`, got, text)
					assert.LessOrEqual(t, len(got), len("x *** y")+len(text)-len(value)+6, text)
				}
			}
		}
	}
}

func TestScope_Overlaps(t *testing.T) {
	var s Scope

	s.Hide(ClassSecret, "abcdefgh")
	s.Hide(ClassSecret, "efghijkl")
	s.Hide(ClassSecret, "abcdefghijklmnop")
	s.Hide(ClassPII, "ivan@example.com")
	s.Hide(ClassSecret, "example.com")

	assert.Equal(t, "x***y", s.Text("xabcdefghijkly"))
	assert.Equal(t, "x"+secretTag("abcdefghijklmnop")+"y", s.Text("xabcdefghijklmnopy"))
	assert.Equal(t, "***", s.Text("ivan@example.com"))
}

func TestScope_Hide(t *testing.T) {
	t.Run("too short", func(t *testing.T) {
		var s Scope

		assert.False(t, s.Hide(ClassSecret, "123"))
		assert.False(t, s.Hide(ClassSecret, "їїї"))
		assert.False(t, s.Hide(ClassSecret, "abc  "))
		assert.Equal(t, "123", s.Text("123"))
	})
	t.Run("only in the scope and below", func(t *testing.T) {
		var root Scope

		early := root.Child()
		sibling := root.Child()
		grandchild := early.Child()

		early.Hide(ClassSecret, "early-value")
		root.Hide(ClassSecret, "root-value")

		const in = "early-value root-value"

		assert.Equal(t, "early-value ***", root.Text(in))
		assert.Equal(t, "early-value ***", sibling.Text(in))
		assert.Equal(t, "*** ***", early.Text(in))
		assert.Equal(t, "*** ***", grandchild.Text(in))
		assert.Equal(t, "*** ***", grandchild.Child().Text(in))
	})
	t.Run("the oldest value leaves", func(t *testing.T) {
		var s Scope

		for i := range maxHidden {
			s.Hide(ClassSecret, fmt.Sprintf("value-%03d", i))
		}

		s.Hide(ClassSecret, "value-000")
		assert.True(t, s.Hides("value-001"))

		s.Hide(ClassSecret, "value-100")
		assert.True(t, s.Hides("value-000"))
		assert.False(t, s.Hides("value-001"))
		assert.True(t, s.Hides("value-002"))
	})
	t.Run("a secret stays a secret", func(t *testing.T) {
		var s Scope

		s.Hide(ClassSecret, "bob@example.com")
		s.Hide(ClassPII, "bob@example.com")
		assert.Equal(t, "***", s.Text("bob@example.com"))
	})
}

func TestScope_Attr(t *testing.T) {
	var s Scope

	s.Hide(ClassSecret, "1234")
	s.Hide(ClassSecret, "123456789")
	s.Hide(ClassSecret, testSecret)

	tag := secretTag(testSecret)
	at := time.Unix(1234, 0)

	for name, tt := range map[string]struct {
		name  string
		value any
		want  any
	}{
		"string":         {"data", "login=" + testSecret, "login=" + tag},
		"error":          {"error", errors.New("bad " + testSecret), "bad " + tag},
		"bytes":          {"body", []byte(testSecret), tag},
		"invalid UTF-8":  {"body", []byte(testSecret + "\xff"), tag + "\uFFFD"},
		"number":         {"pin", 1234, "***"},
		"other number":   {"id", 812345, 812345},
		"large float":    {"n", float64(123456789), "***"},
		"time":           {"at", at, at},
		"map":            {"m", map[string]any{"pin": 1234, testSecret: []any{1234.5, "a " + testSecret}}, json.RawMessage(`{"` + tag + `":["***.5","a ` + tag + `"],"pin":"***"}`)},
		"bytes in a map": {"m", map[string][]byte{"a": []byte(testSecret)}, json.RawMessage(`{"a":"***` + tag[3:] + `"}`)},
		"tagged struct":  {"p", testPerson{Name: "1234", Age: 1234}, json.RawMessage(`{"Name":"***","Age":"***"}`)},
		"secret name":    {"token", "abc", "***"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, s.Attr(tt.name, tt.value))
		})
	}
}

func TestScope_Off(t *testing.T) {
	defer policy.Store(policy.Load())

	SetPolicy(Policy{Off: true})

	const in = `{"token":"abc","url":"https://u:abc@b.c/?key=1","pin":1234}`

	var s Scope

	assert.Equal(t, in, s.Text(in))
	assert.Equal(t, "abc", s.Attr("token", "abc"))
	assert.Equal(t, json.RawMessage(`{"Name":"str(4)","Age":5}`), s.Attr("p", testPerson{Name: "Ivan", Age: 5}))

	s.Hide(ClassSecret, "1234")
	assert.Equal(t, strings.Replace(in, "1234", `"***"`, 1), s.Text(in))
	assert.Equal(t, json.RawMessage(`{"token":"abc","x":"***"}`), s.Attr("p", map[string]any{"token": "abc", "x": 1234}))

	assert.Equal(t, `{"token":"***","url":"https://u:***@b.c/?key=***","pin":1234}`, String(in))
	assert.Equal(t, `{"token":"***"}`, Struct(map[string]string{"token": "abc"}).String())
}

func TestScope_StaysLinear(t *testing.T) {
	var s Scope

	s.Hide(ClassSecret, "aaaaaaaa")
	s.Hide(ClassSecret, "aaaaaaaab")

	for _, part := range []string{"a", "aaaaaaaa ", `{"a":1}`, `{"a":"aaaaaaaa"}`, `{"a":`, `{\"`, "%61"} {
		at := time.Now()
		_ = s.Text(strings.Repeat(part, 128<<10/len(part)))
		assert.Less(t, time.Since(at), 2*time.Second, part)
	}
}

func TestScope_Concurrent(t *testing.T) {
	var (
		s  Scope
		wg sync.WaitGroup
	)

	s.Hide(ClassSecret, testSecret)

	for i := range 8 {
		wg.Go(func() {
			for j := range 200 {
				child := s.Child()
				child.Hide(ClassSecret, fmt.Sprintf("child-%d-%d", i, j))
				s.Hide(ClassSecret, fmt.Sprintf("value-%d-%d", i, j%10))
				assert.NotContains(t, child.Text("x "+testSecret), testSecret)
				assert.Equal(t, json.RawMessage(`{"a":"***"}`), child.Attr("m", map[string]string{"a": fmt.Sprintf("child-%d-%d", i, j)}))
			}
		})
	}

	wg.Wait()
}

func TestScope_Random(t *testing.T) {
	values := []string{"7777", `S"ECRET\`, "SEC RET<&>", "СЕКРЕТ/+?", "777777777", "SECRET-SECRET"}
	forms := []func(string) string{
		func(s string) string { return s },
		url.QueryEscape,
		url.PathEscape,
		func(s string) string { return base64.StdEncoding.EncodeToString([]byte("ab" + s + "c")) },
		func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte("a" + s)) },
	}

	var s Scope
	for _, v := range values {
		require.True(t, s.Hide(ClassSecret, v))
	}

	runs := 100_000
	if testing.Short() {
		runs = 10_000
	}

	r := rand.New(rand.NewPCG(1, 1))

	var value func(depth int) (any, bool)

	value = func(depth int) (any, bool) {
		around := []string{"", " ", `"`, `\`, "\n", "{", "<", "й ", "a: "}[r.IntN(9)]

		switch n := r.IntN(8); {
		case n == 0:
			return []any{r.IntN(1000), 81777712, false, nil, "id 81777712"}[r.IntN(5)], true
		case n == 1:
			return 7777, false
		case n == 2 && depth > 0:
			v, clean := value(depth - 1)
			b, err := json.Marshal(map[string]any{"a": v})
			require.NoError(t, err)

			return string(b), clean
		case n == 3 && depth > 0:
			v, clean := value(depth - 1)

			return []any{v, around}, clean
		case n == 4 && depth > 0:
			v, clean := value(depth - 1)

			return map[string]any{"a" + around: v}, clean
		case n == 5:
			return map[string]any{values[r.IntN(len(values))]: 1}, false
		case n == 6:
			return around, true
		default:
			return around + forms[r.IntN(len(forms))](values[r.IntN(len(values))]) + strings.TrimLeft(around, "aй"), false
		}
	}

	for range runs {
		v, clean := value(4)
		b, err := json.Marshal(map[string]any{"v": v})
		require.NoError(t, err)

		in := string(b)
		got := s.Text(in)
		require.True(t, json.Valid([]byte(got)), "%s\n%s", in, got)
		require.False(t, s.Hides(got), "%s\n%s", in, got)
		require.Equal(t, clean, in == got, "%s\n%s", in, got)
		require.JSONEq(t, got, fmt.Sprintf("%s", s.Attr("x", map[string]any{"v": v})))

		cut := in[:r.IntN(len(in)+1)]
		require.False(t, s.Hides(s.Text(cut)), cut)
	}
}

func newTestScope(values int) *Scope {
	var s Scope
	for i := range values {
		s.Hide(ClassSecret, secretTag(fmt.Sprintf("secret of the scope %d", i))[3:]+fmt.Sprintf("-S3cr3t-%d", i))
	}

	return s.Child()
}

func BenchmarkScope(b *testing.B) {
	headers := map[string]string{
		"Authorization": "Bearer " + testSecret, "Content-Type": "application/json", "Host": "crm.example.com", "X-Request-Id": "812345",
	}

	for _, values := range []int{0, 10, 100} {
		s := newTestScope(values)

		for _, bb := range []struct {
			name string
			run  func()
		}{
			{"ordinary line", func() { _ = s.Text(ordinaryLine) }},
			{"token in a URL", func() { _ = s.Text(`Get "https://crm.example.com/api?phone=1&token=` + testSecret + `": EOF`) }},
			{"ordinary attribute", func() { _ = s.Attr("call_id", "5f0c1e2a-0d1b-4c3e-9f00-1234567890ab") }},
			{"map of headers", func() { _ = s.Attr("headers", headers) }},
		} {
			b.Run(fmt.Sprintf("%s, %d hidden", bb.name, values), func(b *testing.B) {
				b.ReportAllocs()

				for b.Loop() {
					bb.run()
				}
			})
		}

		b.Run(fmt.Sprintf("parallel, %d hidden", values), func(b *testing.B) {
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					_ = s.Text(ordinaryLine)
				}
			})
		})
	}
}

func BenchmarkScope_Hide(b *testing.B) {
	s := newTestScope(maxHidden).parent

	b.Run("known value", func(b *testing.B) {
		s.Hide(ClassSecret, "known-value")
		b.ReportAllocs()

		for b.Loop() {
			s.Hide(ClassSecret, "known-value")
		}
	})

	b.Run("new value", func(b *testing.B) {
		b.ReportAllocs()

		for i := 0; b.Loop(); i++ {
			s.Hide(ClassSecret, fmt.Sprintf("value-%d", i))
		}
	})
}
