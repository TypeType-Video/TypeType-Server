package recent

import (
	"fmt"
	"sync"
	"testing"
)

func TestMemoryStaysBounded(t *testing.T) {
	m := New[int, int](10)
	for i := range 1000 {
		m.Put(i, i)
		if n := len(m.latest) + len(m.old); n > 20 {
			t.Fatalf("%d entries kept after %d", n, i)
		}
	}
	for i := 990; i < 1000; i++ {
		if v, ok := m.Get(i); !ok || v != i {
			t.Errorf("entry %d is gone", i)
		}
	}
	if _, ok := m.Get(1); ok {
		t.Error("the oldest entry is still there")
	}
}

func TestMemoryKeepsWhatIsRead(t *testing.T) {
	m := New[string, int](4)
	m.Put("read", 1)
	for i := range 100 {
		m.Put(fmt.Sprint(i), i)
		if _, ok := m.Get("read"); !ok {
			t.Fatalf("gone after %d others", i)
		}
	}
	m.Put("read", 2)
	if v, _ := m.Get("read"); v != 2 {
		t.Errorf("kept %d after a change", v)
	}
	m.Delete("read")
	if _, ok := m.Get("read"); ok {
		t.Error("still there once deleted")
	}
}

func TestMemoryIsSharedSafely(t *testing.T) {
	m := New[int, int](8)
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			for i := range 2000 {
				m.Put(i*w%50, i)
				m.Get(i % 50)
				m.Delete(i % 7)
			}
		})
	}
	wg.Wait()
}
