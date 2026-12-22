package redact

import (
	"regexp"
	"strings"
)

// String returns s with secrets hidden: JSON strings under secret names, passwords and secret
// parameters in URLs, passwords in PostgreSQL and MySQL connection strings, JWTs, Bearer and Basic
// credentials, bot and device tokens in URL paths.
func String(s string) string {
	return masker{}.text(s)
}

// maxNesting limits JSON inside of JSON strings: each level can double the length of the output.
const maxNesting = 8

// masker applies the rules to texts and named values.
type masker struct {
	names   map[string]jsonMode // by normalized name, added to the secret ones
	nesting int
	scope   *Scope // nil outside of a scope
	off     bool   // no rules by name and format
}

func (m masker) text(s string) string {
	if m.off && len(m.names) == 0 && !m.scope.active() {
		return s
	}

	if strings.IndexByte(s, '{') >= 0 || strings.Contains(s, `["`) {
		s = m.embedded(s)
	}

	s = m.scope.hideIn(s) // before the rules can change a part of a hidden value

	if !m.off {
		s = maskKnown(s)
	}

	return s
}

// maskKnown hides secrets in URLs and in known formats.
func maskKnown(s string) string {
	if strings.Contains(s, "://") || strings.IndexByte(s, '?') >= 0 && strings.IndexByte(s, '/') >= 0 {
		s = maskURLs(s)
	}

	if hasFormat(s) {
		s = maskFormats(s)
	}

	return s
}

// value returns s as recorded in mode.
func (m masker) value(mode jsonMode, s string) string {
	switch mode {
	case jsonPassword:
		return secretTag(s)
	case jsonSecret:
		return namedSecretTag(s)
	case jsonShape:
		return m.scope.hideIn(shape(s))
	case jsonKeep:
	}

	return m.text(s)
}

// reFormats has one group for the secret of each format.
var reFormats = regexp.MustCompile(`(eyJ[\w-]+(?:\.[\w-]*){2,})` +
	`|\b(?i:bearer|basic) +([^\s"'\\<>,;()\[\]{}]*[\d=][^\s"'\\<>,;()\[\]{}]*)` +
	`|(?:/bot\d+:|/3/device/)([\w-]{20,})` +
	`|(?:^|[\s"])(?:ssl)?password\s*=\s*('(?:[^'\\]|\\.)*(?:'|$)|(?:[^\s"'\\]|\\.)(?:[^\s"\\]|\\.)*)` + // PostgreSQL
	`|(?:^|[\s"])[^\s"@:/]*:([^\s"]+)@(?:tcp|unix)\(`) // MySQL

func hasFormat(s string) bool {
	return strings.Contains(s, "eyJ") || strings.Contains(s, "earer ") || strings.Contains(s, "asic ") ||
		strings.Contains(s, "/bot") || strings.Contains(s, "/3/device/") ||
		strings.Contains(s, "password") || strings.Contains(s, "@tcp(") || strings.Contains(s, "@unix(")
}

func maskFormats(s string) string {
	p := patch{src: s}

	for _, m := range reFormats.FindAllStringSubmatchIndex(s, -1) {
		for g := 2; g < len(m); g += 2 {
			if m[g] >= 0 {
				p.replace(m[g], m[g+1], secretTag(s[m[g]:m[g+1]]))
			}
		}
	}

	return p.String()
}

// patch replaces parts of src from left to right.
type patch struct {
	src  string
	out  []byte
	done int // length of src already in out
}

func (p *patch) replace(from, to int, text string) {
	if p.src[from:to] == text {
		return
	}

	p.out = append(p.out, p.src[p.done:from]...)
	p.out = append(p.out, text...)
	p.done = to
}

func (p *patch) String() string {
	if p.done == 0 {
		return p.src
	}

	return string(append(p.out, p.src[p.done:]...))
}
