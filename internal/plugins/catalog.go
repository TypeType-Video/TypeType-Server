package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	CategoryService     = "service"
	CategoryIntegration = "integration"
	CategoryAccount     = "account"
	indexTTL            = 10 * time.Minute
	maxIndexBytes       = 4 << 20
)

// Index is the file an index source publishes; TypeType-Plugins generates it from one entry per plugin.
type Index struct {
	Version int     `json:"version"`
	Plugins []Entry `json:"plugins"`
}

type Entry struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Category    string    `json:"category"`
	Repository  string    `json:"repository"`
	Author      string    `json:"author"`
	License     string    `json:"license"`
	Homepage    string    `json:"homepage,omitempty"`
	Link        string    `json:"link,omitempty"`
	Icon        *Icon     `json:"icon,omitempty"`
	Versions    []Release `json:"versions,omitempty"`
	Tier        string    `json:"tier"`
	Source      string    `json:"source"`
}

type Release struct {
	Version     string    `json:"version"`
	API         int       `json:"api"`
	Wasm        string    `json:"wasm"`
	SHA256      string    `json:"sha256"`
	Commit      string    `json:"commit"`
	PublishedAt int64     `json:"publishedAt"`
	Attestation string    `json:"attestation,omitempty"`
	Manifest    *Manifest `json:"manifest,omitempty"`
}

// Latest is the newest release this server can run.
func (e *Entry) Latest() *Release {
	for i := range e.Versions {
		if r := &e.Versions[i]; r.API == API || r.API == API-1 {
			return r
		}
	}
	return nil
}

type cachedIndex struct {
	at      time.Time
	entries []Entry
	err     error
}

type catalog struct {
	client *http.Client
	mu     sync.Mutex
	cache  map[string]cachedIndex
	icons  map[string][]byte
}

func newCatalog() *catalog {
	return &catalog{client: &http.Client{Timeout: 15 * time.Second}, cache: map[string]cachedIndex{}, icons: map[string][]byte{}}
}

// read returns a source's entries, marked with the source's tier: an index can never promote itself to official.
func (c *catalog) read(ctx context.Context, src Source, fresh bool) ([]Entry, error) {
	c.mu.Lock()
	hit, ok := c.cache[src.URL]
	c.mu.Unlock()
	if ok && !fresh && time.Since(hit.at) < indexTTL {
		return hit.entries, hit.err
	}
	entries, err := c.fetch(ctx, src)
	c.mu.Lock()
	c.cache[src.URL] = cachedIndex{at: time.Now(), entries: entries, err: err}
	c.mu.Unlock()
	return entries, err
}

func (c *catalog) fetch(ctx context.Context, src Source) ([]Entry, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	if err != nil {
		return nil, err
	}
	res, err := c.client.Do(req)
	if err != nil {
		return nil, indexProblem(src, IndexUnreachable, 0, err.Error())
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound:
		return nil, indexProblem(src, IndexNotFound, res.StatusCode, "")
	case res.StatusCode != http.StatusOK:
		return nil, indexProblem(src, IndexHTTPError, res.StatusCode, "")
	}
	var idx Index
	if err := json.NewDecoder(io.LimitReader(res.Body, maxIndexBytes)).Decode(&idx); err != nil {
		return nil, indexProblem(src, IndexInvalid, 0, err.Error())
	}
	if idx.Version != 1 {
		return nil, indexProblem(src, IndexInvalid, 0, fmt.Sprintf("version %d is not supported", idx.Version))
	}
	out := make([]Entry, 0, len(idx.Plugins))
	for _, e := range idx.Plugins {
		if !idRe.MatchString(e.ID) || e.Name == "" {
			continue
		}
		e.Tier, e.Source = src.Tier, src.URL
		out = append(out, e)
	}
	return out, nil
}

// search lists the entries of every enabled source that match q, official first; an id listed by several sources
// keeps its official entry.
func (c *catalog) search(ctx context.Context, sources []Source, q string) ([]Entry, []SourceProblem) {
	q = strings.ToLower(strings.TrimSpace(q))
	seen := map[string]bool{}
	out := []Entry{}
	var problems []SourceProblem
	sources = slices.Clone(sources)
	slices.SortStableFunc(sources, func(a, b Source) int { return strings.Compare(tierRank(a.Tier), tierRank(b.Tier)) })
	for _, src := range sources {
		if !src.Enabled {
			continue
		}
		entries, err := c.read(ctx, src, false)
		if err != nil {
			var p *SourceProblem
			if !errors.As(err, &p) {
				p = indexProblem(src, IndexUnreachable, 0, err.Error())
			}
			problems = append(problems, *p)
			continue
		}
		for _, e := range entries {
			if seen[e.ID] || q != "" && !matches(e, q) {
				continue
			}
			seen[e.ID] = true
			out = append(out, e)
		}
	}
	return out, problems
}

func (c *catalog) find(ctx context.Context, sources []Source, id string) (*Entry, error) {
	entries, problems := c.search(ctx, sources, "")
	for i := range entries {
		if entries[i].ID == id {
			return &entries[i], nil
		}
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("%s is in no enabled index (%w)", id, &problems[0])
	}
	return nil, fmt.Errorf("%s is in no enabled index", id)
}

func tierRank(t string) string {
	if t == TierOfficial {
		return "0"
	}
	return "1"
}

func matches(e Entry, q string) bool {
	for _, s := range []string{e.ID, e.Name, e.Description, e.Author} {
		if strings.Contains(strings.ToLower(s), q) {
			return true
		}
	}
	return false
}

const maxWasmBytes = 32 << 20

func (c *catalog) download(ctx context.Context, rel *Release) ([]byte, error) {
	if !strings.HasPrefix(rel.Wasm, "https://") {
		return nil, fmt.Errorf("release file must be served over https")
	}
	want, err := hex.DecodeString(rel.SHA256)
	if err != nil || len(want) != sha256.Size {
		return nil, fmt.Errorf("release sha256 is malformed")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, rel.Wasm, nil)
	res, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download: answered %d", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxWasmBytes+1))
	if err != nil || len(b) > maxWasmBytes {
		return nil, fmt.Errorf("download: file missing or over %d MB", maxWasmBytes>>20)
	}
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != strings.ToLower(rel.SHA256) {
		return nil, fmt.Errorf("download: sha256 does not match the index")
	}
	return b, nil
}
