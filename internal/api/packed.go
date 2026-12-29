package api

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"strings"
	"sync"
)

// packers are reused: a new one allocates 1.2 MB of tables to write 2 KB.
var packers = sync.Pool{New: func() any { return gzip.NewWriter(nil) }}

// pack is the compressed JSON of what the cache keeps in number: lists of videos shrink to a quarter.
func pack(v any) (string, error) {
	var b bytes.Buffer
	z := packers.Get().(*gzip.Writer)
	defer packers.Put(z)
	z.Reset(&b)
	if err := json.NewEncoder(z).Encode(v); err != nil {
		return "", err
	}
	err := z.Close()
	return b.String(), err
}

// unpack also reads the plain JSON written before.
func unpack(raw string, v any) bool {
	if !strings.HasPrefix(raw, "\x1f\x8b") {
		return json.Unmarshal([]byte(raw), v) == nil
	}
	z, err := gzip.NewReader(strings.NewReader(raw))
	return err == nil && json.NewDecoder(z).Decode(v) == nil
}
