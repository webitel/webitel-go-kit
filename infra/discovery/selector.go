package discovery

import (
	"context"
	"strconv"
	"strings"
)

// Selector narrows the instances a call may go to. It never modifies its input
// and may return it, so callers must not modify the result in place.
type Selector func(instances []*ServiceInstance) []*ServiceInstance

type selectorKey struct{}

// ContextWithSelector returns a context whose calls go only to instances s
// keeps. A selector already in ctx is narrowed by s, not replaced. It panics
// if s is nil.
func ContextWithSelector(ctx context.Context, s Selector) context.Context {
	if s == nil {
		panic("discovery: nil selector")
	}
	if prev, ok := SelectorFromContext(ctx); ok {
		s = All(prev, s)
	}
	return context.WithValue(ctx, selectorKey{}, s)
}

// ContextWithInstance returns a context whose calls go to the instance with
// the given ID.
func ContextWithInstance(ctx context.Context, id string) context.Context {
	return ContextWithSelector(ctx, InstanceID(id))
}

// SelectorFromContext returns the selector set by ContextWithSelector or
// ContextWithInstance.
func SelectorFromContext(ctx context.Context) (Selector, bool) {
	s, ok := ctx.Value(selectorKey{}).(Selector)
	return s, ok
}

// Match keeps the instances for which f returns true. It panics if f is nil.
func Match(f func(*ServiceInstance) bool) Selector {
	if f == nil {
		panic("discovery: nil match func")
	}
	return func(instances []*ServiceInstance) []*ServiceInstance {
		var out []*ServiceInstance
		for _, in := range instances {
			if f(in) {
				out = append(out, in)
			}
		}
		return out
	}
}

// InstanceID keeps the instance with the given ID.
func InstanceID(id string) Selector {
	return Match(func(in *ServiceInstance) bool { return in.Id == id })
}

// Metadata keeps the instances whose metadata has key set to value.
func Metadata(key, value string) Selector {
	return Match(func(in *ServiceInstance) bool {
		v, ok := in.Metadata[key]
		return ok && v == value
	})
}

// MinVersion keeps the instances whose version is at least v. Versions have
// the form YY.MM.patch; a suffix after the first '-' or '+' is ignored and
// the numbers are compared as numbers, so 26.2.1 is newer than 26.02.0.
// Instances with no version or an unparsable one are dropped; an unparsable v
// keeps nothing.
func MinVersion(v string) Selector {
	lowest, ok := parseVersion(v)
	if !ok {
		return func([]*ServiceInstance) []*ServiceInstance { return nil }
	}
	return Match(func(in *ServiceInstance) bool {
		got, ok := parseVersion(in.Version)
		return ok && !versionLess(got, lowest)
	})
}

// All keeps the instances every selector keeps, applying them in order. With
// no selectors it keeps everything. It panics if any selector is nil.
func All(s ...Selector) Selector {
	checkSelectors("All", s)
	return func(instances []*ServiceInstance) []*ServiceInstance {
		for _, sel := range s {
			instances = sel(instances)
		}
		return instances
	}
}

// Prefer returns the result of the first selector that keeps any instance, or
// the input unchanged when none does. It panics if any selector is nil.
func Prefer(s ...Selector) Selector {
	checkSelectors("Prefer", s)
	return func(instances []*ServiceInstance) []*ServiceInstance {
		for _, sel := range s {
			if out := sel(instances); len(out) > 0 {
				return out
			}
		}
		return instances
	}
}

func checkSelectors(fn string, s []Selector) {
	for _, sel := range s {
		if sel == nil {
			panic("discovery: nil selector passed to " + fn)
		}
	}
}

func parseVersion(v string) ([3]uint64, bool) {
	var out [3]uint64
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != len(out) {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func versionLess(a, b [3]uint64) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}
