package redact

import (
	"cmp"
	"encoding/base64"
	"math/bits"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// componentChars are the characters that encodeURIComponent leaves as they are.
var componentChars = strings.NewReplacer("%21", "!", "%27", "'", "%28", "(", "%29", ")", "%2A", "*")

// hiddenValue is a value to hide with all its forms in a text.
type hiddenValue struct {
	text  string
	class Class
	forms []hiddenForm
}

type hiddenForm struct {
	text   string
	mask   string
	class  Class
	word   bool // hidden only as a whole word
	base64 bool
}

func newHiddenValue(c Class, value string) hiddenValue {
	v := hiddenValue{text: value, class: c}

	for _, s := range phoneForms(value) {
		form := hiddenForm{mask: secretTag(s), class: c, word: utf8.RuneCountInString(s) < minHiddenPart}
		if c == ClassPII {
			form.mask = shape(s)
		}

		html, plain := quoteJSON(s, ""), quoteJSON(s, "&")

		v.add(form, s, html[1:len(html)-1], plain[1:len(plain)-1])
		v.add(form, urlForms(s)...)

		form.word, form.base64 = false, true

		// The first and the last characters depend on the neighbors and are left out.
		for shift := range 3 {
			raw := append(make([]byte, shift), s...)
			from, to := (8*shift+5)/6, 8*len(raw)/6
			v.add(form, base64.RawStdEncoding.EncodeToString(raw)[from:to], base64.RawURLEncoding.EncodeToString(raw)[from:to])
		}
	}

	return v
}

// urlForms returns s as the encoders of Go and JavaScript write it in a URL.
func urlForms(s string) []string {
	query := url.QueryEscape(s)
	component := strings.ReplaceAll(query, "+", "%20")

	return []string{query, component, componentChars.Replace(component), url.PathEscape(s), (&url.URL{Path: s}).EscapedPath()}
}

func (v *hiddenValue) add(form hiddenForm, texts ...string) {
	for _, form.text = range texts {
		if !slices.Contains(v.forms, form) {
			v.forms = append(v.forms, form)
		}
	}
}

// phoneForms returns s and, when it is a phone, its forms with and without the country code.
func phoneForms(s string) []string {
	digits := strings.TrimPrefix(s, "+")
	if len(digits) < minPhoneDigits || strings.Trim(digits, "0123456789") != "" {
		return []string{s}
	}

	switch {
	case len(digits) == 12 && strings.HasPrefix(digits, "380"):
		return []string{"+" + digits, digits, digits[2:]}
	case len(digits) == 10 && digits[0] == '0':
		return []string{"+38" + digits, "38" + digits, digits}
	default:
		return []string{s, digits}
	}
}

// hiddenIndex finds hidden values by their first bytes. It never changes, so reading needs no lock.
type hiddenIndex struct {
	forms  map[uint32][]hiddenForm // longest first
	filter []uint64                // bit set of hashed keys of forms
	shift  int
}

func newHiddenIndex(values []hiddenValue) *hiddenIndex {
	n := 0
	for _, v := range values {
		n += len(v.forms)
	}

	size := bits.Len(uint(32 * n)) // keeps the filter sparse
	x := &hiddenIndex{forms: make(map[uint32][]hiddenForm, n), filter: make([]uint64, 1<<(size-6)), shift: 32 - size}

	for _, v := range values {
		for _, f := range v.forms {
			key := formKey(f.text, 0)
			word, bit := x.slot(key)
			x.filter[word] |= bit
			x.forms[key] = append(x.forms[key], f)
		}
	}

	for _, forms := range x.forms {
		slices.SortStableFunc(forms, func(a, b hiddenForm) int {
			return cmp.Or(cmp.Compare(len(b.text), len(a.text)), cmp.Compare(b.class, a.class))
		})
	}

	return x
}

func formKey(s string, i int) uint32 {
	return uint32(s[i]) | uint32(s[i+1])<<8 | uint32(s[i+2])<<16 | uint32(s[i+3])<<24
}

func (x *hiddenIndex) slot(key uint32) (word int, bit uint64) {
	h := key * 0x9E3779B1 >> x.shift

	return int(h >> 6), 1 << (h & 63)
}

// find returns the first hidden value in s at from or after it.
func (x *hiddenIndex) find(s string, from int) (int, *hiddenForm) {
	for i := from; i+minHidden <= len(s); i++ {
		if form := x.at(s, i); form != nil {
			return i, form
		}
	}

	return 0, nil
}

// at returns the longest hidden value that starts at s[i].
func (x *hiddenIndex) at(s string, i int) *hiddenForm {
	if i+minHidden > len(s) {
		return nil
	}

	key := formKey(s, i)
	if word, bit := x.slot(key); x.filter[word]&bit == 0 {
		return nil
	}

	forms := x.forms[key]
	for j := range forms {
		f := &forms[j]
		if strings.HasPrefix(s[i:], f.text) && (!f.word || isWord(s, i, i+len(f.text))) {
			return f
		}
	}

	return nil
}

func (x *hiddenIndex) hide(s string) string {
	p := patch{src: s}

	for from := 0; ; {
		start, form := x.find(s, from)
		if form == nil {
			return p.String()
		}

		end, mask := start+len(form.text), form.mask

		for i := start + 1; i <= end; i++ {
			if f := x.at(s, i); f != nil && i+len(f.text) > end {
				end, mask = i+len(f.text), hidden
			}
		}

		if form.base64 { // the neighbors hold a few bits of the value
			if start > p.done && isBase64(s[start-1]) {
				start--
			}

			if end < len(s) && isBase64(s[end]) {
				end++
			}
		}

		if _, f := x.find(mask, 0); f != nil { // a form can show the value or another one
			mask = hidden
		}

		p.replace(start, end, mask)
		from = end
	}
}

// isWord reports whether s[start:end] has no letters or digits around it.
func isWord(s string, start, end int) bool {
	before, _ := utf8.DecodeLastRuneInString(s[:start])
	after, _ := utf8.DecodeRuneInString(s[end:])
	escaped := start >= 3 && s[start-3] == '%' || start >= 2 && s[start-2] == '\\' // %20 or \n

	return (escaped || !isAlnum(before)) && !isAlnum(after)
}

func isAlnum(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func isBase64(c byte) bool {
	return 'a' <= c|0x20 && c|0x20 <= 'z' || '0' <= c && c <= '9' || strings.IndexByte("+/-_", c) >= 0
}
