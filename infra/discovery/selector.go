package discovery

import (
	"context"
	"slices"
	"strconv"
	"strings"
)

// Selector must not modify its argument. It may return it, so the result is read-only.
// A nil Selector does not filter.
type Selector func(instances []*ServiceInstance) []*ServiceInstance

type selectorKey struct{}

// ContextWithSelector narrows the selector already in ctx, if any.
func ContextWithSelector(ctx context.Context, s Selector) context.Context {
	if s == nil {
		return ctx
	}

	if prev, ok := SelectorFromContext(ctx); ok {
		s = All(prev, s)
	}

	return context.WithValue(ctx, selectorKey{}, s)
}

func ContextWithInstance(ctx context.Context, id string) context.Context {
	return ContextWithSelector(ctx, InstanceID(id))
}

func SelectorFromContext(ctx context.Context) (Selector, bool) {
	s, ok := ctx.Value(selectorKey{}).(Selector)

	return s, ok
}

func Match(f func(*ServiceInstance) bool) Selector {
	if f == nil {
		return nil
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

func InstanceID(id string) Selector {
	return Match(func(in *ServiceInstance) bool { return in.Id == id })
}

func Metadata(key, value string) Selector {
	return Match(func(in *ServiceInstance) bool {
		v, ok := in.Metadata[key]

		return ok && v == value
	})
}

// MinVersion compares YY.MM.patch versions as numbers and drops unparsable ones.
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

func All(s ...Selector) Selector {
	s = withoutNil(s)

	return func(instances []*ServiceInstance) []*ServiceInstance {
		for _, sel := range s {
			instances = sel(instances)
		}

		return instances
	}
}

// Prefer returns the first non-empty result, or the input if all are empty.
// Nil selectors are skipped.
func Prefer(s ...Selector) Selector {
	s = withoutNil(s)

	return func(instances []*ServiceInstance) []*ServiceInstance {
		for _, sel := range s {
			if out := sel(instances); len(out) > 0 {
				return out
			}
		}

		return instances
	}
}

func withoutNil(s []Selector) []Selector {
	return slices.DeleteFunc(slices.Clone(s), func(sel Selector) bool { return sel == nil })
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
