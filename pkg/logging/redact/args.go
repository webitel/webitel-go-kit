package redact

import (
	"regexp"
	"strconv"
	"strings"
)

// rePlainArg matches a number, nil and a time printed by %v.
var rePlainArg = regexp.MustCompile(`^(?:[+-]?\d+(?:\.\d+)?(?:e[+-]\d+)?|NaN|[+-]Inf|<nil>|` +
	`\d{4}-\d\d-\d\d \d\d:\d\d:\d\d(?:\.\d+)? [+-]\d{4} [A-Z0-9+-]{3,6}(?: m=[+-]\d+\.\d+)?)$`)

// ArgsText shows only the form of strings in SQL arguments printed as `1:"text" 2:5`.
// Numbers, booleans, dates and nil stay.
func ArgsText(s string) string {
	var out strings.Builder

	for i := 1; s != ""; i++ {
		head := strconv.Itoa(i) + ":"

		arg, ok := strings.CutPrefix(s, head)
		if !ok {
			out.WriteString(shape(s))

			break
		}

		out.WriteString(head)

		if strings.HasPrefix(arg, `"`) {
			quoted, err := strconv.QuotedPrefix(arg)
			if err != nil { // no closing quote, so the end of the argument is unknown
				out.WriteString(shape(arg))

				break
			}

			text, _ := strconv.Unquote(quoted) // valid after QuotedPrefix
			out.WriteString(strconv.Quote(shape(text)))

			s = arg[len(quoted):]
		} else {
			end := strings.Index(arg, " "+strconv.Itoa(i+1)+":")
			if end < 0 {
				end = len(arg)
			}

			if rePlainArg.MatchString(arg[:end]) {
				out.WriteString(arg[:end])
			} else {
				out.WriteString(shape(arg[:end]))
			}

			s = arg[end:]
		}

		if rest, ok := strings.CutPrefix(s, " "); ok {
			out.WriteByte(' ')

			s = rest
		}
	}

	return out.String()
}
