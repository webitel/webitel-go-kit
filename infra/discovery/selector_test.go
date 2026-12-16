package discovery

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	instA = &ServiceInstance{Id: "a", Version: "26.02.0", Metadata: map[string]string{"dc": "dc1"}}
	instB = &ServiceInstance{Id: "b", Version: "26.01.3-dev", Metadata: map[string]string{"dc": "dc2"}}
	instC = &ServiceInstance{Id: "c"}
	instD = &ServiceInstance{Id: "d", Version: "26.2.1"}
	instE = &ServiceInstance{Id: "e", Version: "garbage"}
)

func fixture() []*ServiceInstance {
	return []*ServiceInstance{instA, instB, instC, instD, instE}
}

func TestInstanceID(t *testing.T) {
	assert.Equal(t, []*ServiceInstance{instB}, InstanceID("b")(fixture()))
	assert.Empty(t, InstanceID("x")(fixture()))
}

func TestMetadata(t *testing.T) {
	assert.Equal(t, []*ServiceInstance{instA}, Metadata("dc", "dc1")(fixture()))
	assert.NotPanics(t, func() { Metadata("dc", "dc1")([]*ServiceInstance{instC}) })
}

func TestMinVersion(t *testing.T) {
	tests := []struct {
		name string
		min  string
		want []*ServiceInstance
	}{
		{"numeric compare ignores zero padding", "26.02.0", []*ServiceInstance{instA, instD}},
		{"suffix is ignored", "26.01.3", []*ServiceInstance{instA, instB, instD}},
		{"two components is unparsable", "26.02", nil},
		{"garbage is unparsable", "garbage", nil},
		{"negative component is unparsable", "26.-1.0", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := MinVersion(tt.min)(fixture())
			if tt.want == nil {
				assert.Empty(t, got)

				return
			}

			assert.Equal(t, tt.want, got)
		})
	}
}

func TestMinVersionEdgeCases(t *testing.T) {
	build := &ServiceInstance{Id: "build", Version: "26.03.0+abc"}

	tests := []struct {
		name      string
		min       string
		instances []*ServiceInstance
		want      []*ServiceInstance
	}{
		{"build suffix on instance is ignored", "26.02.0", []*ServiceInstance{build}, []*ServiceInstance{build}},
		{"build suffix does not raise the version", "26.03.1", []*ServiceInstance{build}, nil},
		{"four-part minimum is unparsable", "26.02.0.1", []*ServiceInstance{instA, build}, nil},
		{"empty minimum is unparsable", "", []*ServiceInstance{instA, build}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := MinVersion(tt.min)(tt.instances)
			if tt.want == nil {
				assert.Empty(t, got)

				return
			}

			assert.Equal(t, tt.want, got)
		})
	}
}

func TestAll(t *testing.T) {
	assert.Equal(t, fixture(), All()(fixture()))
	got := All(MinVersion("26.01.0"), Metadata("dc", "dc2"))(fixture())
	assert.Equal(t, []*ServiceInstance{instB}, got)
}

func TestPrefer(t *testing.T) {
	got := Prefer(Metadata("dc", "dc3"), Metadata("dc", "dc2"))(fixture())
	assert.Equal(t, []*ServiceInstance{instB}, got)
	assert.Equal(t, fixture(), Prefer(Metadata("dc", "dc3"))(fixture()))
	assert.Equal(t, fixture(), Prefer()(fixture()))
}

func TestMatch(t *testing.T) {
	got := Match(func(i *ServiceInstance) bool { return i.Id == "c" })(fixture())
	assert.Equal(t, []*ServiceInstance{instC}, got)
}

func TestSelectorsDoNotModifyInput(t *testing.T) {
	selectors := map[string]Selector{
		"Match":      Match(func(i *ServiceInstance) bool { return i.Id != "a" }),
		"InstanceID": InstanceID("b"),
		"Metadata":   Metadata("dc", "dc1"),
		"MinVersion": MinVersion("26.02.0"),
		"All":        All(MinVersion("26.01.0"), Metadata("dc", "dc2")),
		"Prefer":     Prefer(Metadata("dc", "dc3"), Metadata("dc", "dc2")),
	}
	for name, s := range selectors {
		t.Run(name, func(t *testing.T) {
			in := fixture()
			before := slices.Clone(in)
			_ = s(in)
			assert.Equal(t, before, in)
		})
	}
}

func TestContextSelector(t *testing.T) {
	ctx := context.Background()
	_, ok := SelectorFromContext(ctx)
	assert.False(t, ok)

	s, ok := SelectorFromContext(ContextWithInstance(ctx, "a"))
	require.True(t, ok)
	assert.Equal(t, []*ServiceInstance{instA}, s(fixture()))

	narrowed := ContextWithSelector(ContextWithSelector(ctx, MinVersion("26.02.0")), Metadata("dc", "dc1"))
	s, ok = SelectorFromContext(narrowed)
	require.True(t, ok)
	assert.Equal(t, []*ServiceInstance{instA}, s(fixture()))
}

func TestNilSelector(t *testing.T) {
	minVersion := MinVersion("26.02.0")

	assert.Nil(t, Match(nil))
	assert.Equal(t, minVersion(fixture()), All(nil, minVersion, nil)(fixture()))
	assert.Equal(t, fixture(), All(nil)(fixture()))
	assert.Equal(t, []*ServiceInstance{instB}, Prefer(nil, Metadata("dc", "dc2"))(fixture()))
	assert.Equal(t, fixture(), Prefer(nil, Metadata("dc", "dc3"))(fixture()))

	ctx := context.Background()
	assert.Equal(t, ctx, ContextWithSelector(ctx, nil))

	narrowed := ContextWithSelector(ctx, minVersion)
	s, ok := SelectorFromContext(ContextWithSelector(narrowed, nil))
	require.True(t, ok)
	assert.Equal(t, minVersion(fixture()), s(fixture()))
}
