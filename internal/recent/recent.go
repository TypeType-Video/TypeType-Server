// Package recent holds what the server remembers in memory, so that nothing it learns stays for ever.
package recent

import "sync"

// Memory keeps at least the last size entries put or read, and at most twice as many. The zero value keeps nothing.
type Memory[K comparable, V any] struct {
	mu          sync.Mutex
	size        int
	latest, old map[K]V
}

func New[K comparable, V any](size int) *Memory[K, V] {
	return &Memory[K, V]{size: size}
}

func (m *Memory[K, V]) Get(key K) (V, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v, ok := m.latest[key]; ok {
		return v, true
	}
	v, ok := m.old[key]
	if ok {
		m.put(key, v)
	}
	return v, ok
}

func (m *Memory[K, V]) Put(key K, value V) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.put(key, value)
}

// Values are the values held, without counting as a use of them.
func (m *Memory[K, V]) Values() []V {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]V, 0, len(m.latest)+len(m.old))
	for _, v := range m.latest {
		out = append(out, v)
	}
	for k, v := range m.old {
		if _, ok := m.latest[k]; !ok {
			out = append(out, v)
		}
	}
	return out
}

func (m *Memory[K, V]) Delete(key K) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.latest, key)
	delete(m.old, key)
}

func (m *Memory[K, V]) put(key K, value V) {
	if m.size <= 0 {
		return
	}
	if _, known := m.latest[key]; !known && len(m.latest) >= m.size {
		m.old, m.latest = m.latest, nil
	}
	if m.latest == nil {
		m.latest = map[K]V{}
	}
	m.latest[key] = value
	delete(m.old, key)
}
