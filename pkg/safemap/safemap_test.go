package safemap

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("nil init yields empty map", func(t *testing.T) {
		t.Parallel()
		m := New[string, int](nil)
		if m == nil {
			t.Fatal("New(nil) = nil, want non-nil SafeMap")
		}
		if got := m.Len(); got != 0 {
			t.Errorf("New(nil).Len() = %d, want 0", got)
		}
	})

	t.Run("init seeds values", func(t *testing.T) {
		t.Parallel()
		m := New(map[string]int{"a": 1})
		got, ok := m.Get("a")
		if !ok || got != 1 {
			t.Errorf("New(map).Get(%q) = (%d, %t), want (1, true)", "a", got, ok)
		}
	})
}

func TestSafeMap_Get(t *testing.T) {
	t.Parallel()

	t.Run("missing key", func(t *testing.T) {
		t.Parallel()
		m := New[string, int](nil)
		got, ok := m.Get("missing")
		if ok || got != 0 {
			t.Errorf("Get(%q) = (%d, %t), want (0, false)", "missing", got, ok)
		}
	})

	t.Run("existing key", func(t *testing.T) {
		t.Parallel()
		m := New(map[string]int{"k": 42})
		got, ok := m.Get("k")
		if !ok || got != 42 {
			t.Errorf("Get(%q) = (%d, %t), want (42, true)", "k", got, ok)
		}
	})

	t.Run("nil receiver", func(t *testing.T) {
		t.Parallel()
		var m *SafeMap[string, int]
		got, ok := m.Get("k")
		if ok || got != 0 {
			t.Errorf("(*SafeMap)(nil).Get(%q) = (%d, %t), want (0, false)", "k", got, ok)
		}
	})
}

func TestSafeMap_Set(t *testing.T) {
	t.Parallel()

	t.Run("insert and overwrite", func(t *testing.T) {
		t.Parallel()
		m := New[string, int](nil)
		m.Set("k", 1)
		got, ok := m.Get("k")
		if !ok || got != 1 {
			t.Errorf("after Set(%q, 1): Get = (%d, %t), want (1, true)", "k", got, ok)
		}
		m.Set("k", 2)
		got, ok = m.Get("k")
		if !ok || got != 2 {
			t.Errorf("after Set(%q, 2): Get = (%d, %t), want (2, true)", "k", got, ok)
		}
	})

	t.Run("nil receiver is no-op", func(t *testing.T) {
		t.Parallel()
		var m *SafeMap[string, int]
		m.Set("k", 1) // must not panic
	})

	t.Run("zero-value SafeMap initializes store", func(t *testing.T) {
		t.Parallel()
		m := &SafeMap[string, int]{}
		m.Set("k", 7)
		got, ok := m.Get("k")
		if !ok || got != 7 {
			t.Errorf("zero-value Set then Get(%q) = (%d, %t), want (7, true)", "k", got, ok)
		}
	})
}

func TestSafeMap_LoadOrStore(t *testing.T) {
	t.Parallel()

	t.Run("stores when absent", func(t *testing.T) {
		t.Parallel()
		m := New[string, int](nil)
		actual, loaded := m.LoadOrStore("k", 10)
		if loaded || actual != 10 {
			t.Errorf("LoadOrStore(%q, 10) = (%d, %t), want (10, false)", "k", actual, loaded)
		}
		got, ok := m.Get("k")
		if !ok || got != 10 {
			t.Errorf("Get(%q) = (%d, %t), want (10, true)", "k", got, ok)
		}
	})

	t.Run("does not overwrite when present", func(t *testing.T) {
		t.Parallel()
		m := New(map[string]int{"k": 1})
		actual, loaded := m.LoadOrStore("k", 99)
		if !loaded || actual != 1 {
			t.Errorf("LoadOrStore(%q, 99) = (%d, %t), want (1, true)", "k", actual, loaded)
		}
		got, ok := m.Get("k")
		if !ok || got != 1 {
			t.Errorf("Get(%q) = (%d, %t), want (1, true)", "k", got, ok)
		}
	})

	t.Run("nil receiver", func(t *testing.T) {
		t.Parallel()
		var m *SafeMap[string, int]
		actual, loaded := m.LoadOrStore("k", 1)
		if loaded || actual != 0 {
			t.Errorf("(*SafeMap)(nil).LoadOrStore(%q, 1) = (%d, %t), want (0, false)", "k", actual, loaded)
		}
	})

	t.Run("zero-value SafeMap initializes store", func(t *testing.T) {
		t.Parallel()
		m := &SafeMap[string, int]{}
		actual, loaded := m.LoadOrStore("k", 5)
		if loaded || actual != 5 {
			t.Errorf("zero-value LoadOrStore(%q, 5) = (%d, %t), want (5, false)", "k", actual, loaded)
		}
	})
}

func TestSafeMap_LoadOrStore_Concurrent(t *testing.T) {
	t.Parallel()

	const (
		goroutines = 64
		key        = "k"
	)

	m := New[string, int](nil)
	var stored atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})

	for i := range goroutines {
		wg.Go(func() {
			<-start
			actual, loaded := m.LoadOrStore(key, i)
			if loaded {
				return
			}
			stored.Add(1)
			if actual != i {
				t.Errorf("LoadOrStore(%q, %d) stored actual = %d, want %d", key, i, actual, i)
			}
		})
	}
	close(start)
	wg.Wait()

	if got := stored.Load(); got != 1 {
		t.Errorf("concurrent LoadOrStore store count = %d, want 1", got)
	}
	if got := m.Len(); got != 1 {
		t.Errorf("Len() = %d, want 1 after concurrent LoadOrStore", got)
	}
	got, ok := m.Get(key)
	if !ok {
		t.Fatalf("Get(%q) missing after concurrent LoadOrStore", key)
	}
	if got < 0 || got >= goroutines {
		t.Errorf("Get(%q) = %d, want value in [0, %d)", key, got, goroutines)
	}
}

func TestSafeMap_Range(t *testing.T) {
	t.Parallel()

	t.Run("visits all entries", func(t *testing.T) {
		t.Parallel()
		m := New(map[string]int{"a": 1, "b": 2})
		seen := make(map[string]int)
		err := m.Range(func(k string, v int) error {
			seen[k] = v
			return nil
		})
		if err != nil {
			t.Fatalf("Range() error = %v, want nil", err)
		}
		if len(seen) != 2 || seen["a"] != 1 || seen["b"] != 2 {
			t.Errorf("Range visited %v, want map[a:1 b:2]", seen)
		}
	})

	t.Run("stops on callback error", func(t *testing.T) {
		t.Parallel()
		m := New(map[string]int{"a": 1, "b": 2})
		wantErr := errors.New("stop")
		err := m.Range(func(string, int) error {
			return wantErr
		})
		if !errors.Is(err, wantErr) {
			t.Errorf("Range() error = %v, want %v", err, wantErr)
		}
	})

	t.Run("nil receiver", func(t *testing.T) {
		t.Parallel()
		var m *SafeMap[string, int]
		err := m.Range(func(string, int) error { return nil })
		if err == nil {
			t.Fatal("(*SafeMap)(nil).Range() error = nil, want error")
		}
	})
}

func TestSafeMap_Remove(t *testing.T) {
	t.Parallel()

	t.Run("removes existing key", func(t *testing.T) {
		t.Parallel()
		m := New(map[string]int{"k": 1})
		m.Remove("k")
		got, ok := m.Get("k")
		if ok || got != 0 {
			t.Errorf("after Remove(%q): Get = (%d, %t), want (0, false)", "k", got, ok)
		}
	})

	t.Run("missing key is no-op", func(t *testing.T) {
		t.Parallel()
		m := New(map[string]int{"k": 1})
		m.Remove("missing")
		if got := m.Len(); got != 1 {
			t.Errorf("Len() after Remove(missing) = %d, want 1", got)
		}
	})

	t.Run("nil receiver is no-op", func(t *testing.T) {
		t.Parallel()
		var m *SafeMap[string, int]
		m.Remove("k") // must not panic
	})
}

func TestSafeMap_Copy(t *testing.T) {
	t.Parallel()

	t.Run("returns independent shallow copy", func(t *testing.T) {
		t.Parallel()
		m := New(map[string]int{"a": 1})
		cp, err := m.Copy()
		if err != nil {
			t.Fatalf("Copy() error = %v, want nil", err)
		}
		cp["a"] = 99
		got, ok := m.Get("a")
		if !ok || got != 1 {
			t.Errorf("after mutating copy: Get(%q) = (%d, %t), want (1, true)", "a", got, ok)
		}
	})

	t.Run("nil receiver", func(t *testing.T) {
		t.Parallel()
		var m *SafeMap[string, int]
		cp, err := m.Copy()
		if err == nil || cp != nil {
			t.Errorf("(*SafeMap)(nil).Copy() = (%v, %v), want (nil, error)", cp, err)
		}
	})
}

func TestSafeMap_Len(t *testing.T) {
	t.Parallel()

	t.Run("counts entries", func(t *testing.T) {
		t.Parallel()
		m := New(map[string]int{"a": 1, "b": 2})
		if got := m.Len(); got != 2 {
			t.Errorf("Len() = %d, want 2", got)
		}
		m.Remove("a")
		if got := m.Len(); got != 1 {
			t.Errorf("Len() after Remove = %d, want 1", got)
		}
	})

	t.Run("nil receiver", func(t *testing.T) {
		t.Parallel()
		var m *SafeMap[string, int]
		if got := m.Len(); got != 0 {
			t.Errorf("(*SafeMap)(nil).Len() = %d, want 0", got)
		}
	})
}
