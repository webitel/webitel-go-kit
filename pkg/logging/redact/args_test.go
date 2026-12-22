package redact

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// argsString prints arguments the way gorp v2.2.0 does.
func argsString(args ...any) string {
	printed := make([]string, len(args))

	for i, a := range args {
		verb := "%d:%v"
		if _, ok := a.(string); ok {
			verb = "%d:%q"
		}

		printed[i] = fmt.Sprintf(verb, i+1, a)
	}

	return strings.Join(printed, " ")
}

func TestArgsText(t *testing.T) {
	now := time.Now()
	utc := time.Date(2026, 12, 22, 2, 4, 5, 60000000, time.UTC)

	for name, tt := range map[string]struct{ in, want string }{
		"empty":                  {"", ""},
		"mixed":                  {argsString(42, "Ivan", true, nil, 1.5, 1e21), `1:42 2:"str(4)" 3:true 4:<nil> 5:1.5 6:1e+21`},
		"strings":                {argsString("", "380501234567", "bob@example.com", "1001"), `1:"" 2:"38******4567" 3:"***@example.com" 4:"1001"`},
		"next argument inside":   {argsString(`a" 2:"Ivan`, 7), `1:"str(10)" 2:7`},
		"escapes":                {argsString("x\nй\\", 3), `1:"str(4)" 2:3`},
		"time":                   {argsString(utc, 1, now), "1:" + utc.String() + " 2:1 3:" + now.String()},
		"map":                    {argsString(map[string]any{"password": "Ivan", "2": 5}, 9), "1:str(22) 2:9"},
		"struct":                 {argsString(struct{ P string }{"Ivan"}, 5), "1:str(6) 2:5"},
		"bytes":                  {argsString([]byte("Ivan"), 1), "1:str(15) 2:1"},
		"text after a time":      {"1:" + utc.String() + " m=Ivan", "1:str(39)"},
		"no closing quote":       {`1:5 2:"Ivan 3:380501234567`, "1:5 2:str(20)"},
		"text after a string":    {`1:"a"Ivan`, `1:"str(1)"str(4)`},
		"not arguments":          {"Ivan Petrenko", "str(13)"},
		"more than ten":          {argsString(1, 2, 3, 4, 5, 6, 7, 8, 9, "Ivan", 11), `1:1 2:2 3:3 4:4 5:5 6:6 7:7 8:8 9:9 10:"str(4)" 11:11`},
		"number of another form": {"1:Nan 2:Infinity 3:0x1p-2", "1:str(3) 2:str(8) 3:str(6)"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, ArgsText(tt.in))
		})
	}
}

func TestArgsText_Random(t *testing.T) {
	const secret = "S3"

	runs := 300_000
	if testing.Short() {
		runs = 30_000
	}

	r := rand.New(rand.NewPCG(1, 1))
	alphabet := []rune("ab\"\\ 1:2:3 '~{}[],\n\x00й")

	for range runs {
		args := make([]any, 1+r.IntN(4))
		for i := range args {
			var b strings.Builder
			for range r.IntN(8) {
				b.WriteRune(alphabet[r.IntN(len(alphabet))])
			}

			text := b.String() + secret + b.String()

			switch r.IntN(4) {
			case 0:
				args[i] = r.IntN(100)
			case 1:
				args[i] = []string{text}
			default:
				args[i] = text
			}
		}

		in := argsString(args...)
		out := ArgsText(in)
		require.NotContains(t, out, secret, in)
	}
}

func BenchmarkArgsText(b *testing.B) {
	in := argsString(5501, "Ivan Petrenko", "380501234567", true, nil, 1.5, time.Date(2026, 12, 22, 2, 4, 5, 0, time.UTC),
		"5f0c1e2a-0d1b-4c3e-9f00-1234567890ab", []int64{1, 2, 3}, "bob@example.com")

	b.ReportAllocs()

	for b.Loop() {
		_ = ArgsText(in)
	}
}
