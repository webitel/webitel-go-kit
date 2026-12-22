package redact

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

const (
	minHidden     = 4   // characters
	minHiddenPart = 8   // a shorter value is hidden only as a whole word
	maxHidden     = 100 // values in one scope
)

var hiddenWarn sync.Once

// Scope masks the records of one logger. The zero value is ready to use.
type Scope struct {
	parent *Scope
	index  atomic.Pointer[hiddenIndex]

	mu     sync.Mutex
	values []hiddenValue // oldest first
}

// Child returns a scope for a derived logger: it also hides what s hides, now and later.
func (s *Scope) Child() *Scope {
	return &Scope{parent: s}
}

// Hide hides value in the records of s and its children, personal data by its form and the rest as a secret.
// A value shorter than 4 characters is not hidden and reported by false, one shorter than 8 is hidden
// only as a whole word. A scope keeps the last 100 values.
func (s *Scope) Hide(c Class, value string) bool {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) < minHidden {
		return false
	}

	if c != ClassPII {
		c = ClassSecret
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if i := slices.IndexFunc(s.values, func(v hiddenValue) bool { return v.text == value }); i >= 0 {
		known := s.values[i]
		s.values = slices.Delete(s.values, i, i+1)

		if known.class >= c {
			s.values = append(s.values, known) // the index does not depend on the order

			return true
		}
	}

	if len(s.values) == maxHidden {
		s.values = slices.Delete(s.values, 0, 1)

		hiddenWarn.Do(func() {
			fmt.Fprintf(os.Stderr, "redact: more than %d values to hide in one scope, the oldest are no longer hidden\n", maxHidden)
		})
	}

	s.values = append(s.values, newHiddenValue(c, value))
	s.index.Store(newHiddenIndex(s.values))

	return true
}

// Hides reports whether text holds a value given to Hide.
func (s *Scope) Hides(text string) bool {
	for ; s != nil; s = s.parent {
		x := s.index.Load()
		if x == nil {
			continue
		}

		if _, form := x.find(text, 0); form != nil {
			return true
		}
	}

	return false
}

// Text returns text masked as by [String] and without hidden values.
func (s *Scope) Text(text string) string {
	return s.masker().text(text)
}

// Attr returns the value to record under name. Structs, maps and slices become [encoding/json.RawMessage].
// Errors and values with a String method are recorded by their text, tags do not apply to it.
func (s *Scope) Attr(name string, value any) any {
	return s.masker().attr(name, value)
}

func (s *Scope) masker() masker {
	p := policy.Load()

	return masker{scope: s, off: p != nil && p.Off}
}

// active reports whether there are values to hide.
func (s *Scope) active() bool {
	for ; s != nil; s = s.parent {
		if s.index.Load() != nil {
			return true
		}
	}

	return false
}

func (s *Scope) hideIn(text string) string {
	for ; s != nil; s = s.parent {
		if x := s.index.Load(); x != nil {
			text = x.hide(text)
		}
	}

	return text
}
