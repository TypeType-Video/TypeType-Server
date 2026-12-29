package recommender

import (
	"context"
	"time"
)

// CatalogueVideo is what an opened video says about itself, as the recommender's catalogue reads it.
type CatalogueVideo struct {
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	UploaderURL string   `json:"uploader_url"`
	Category    string   `json:"category"`
	Tags        []string `json:"tags"`
	Description string   `json:"description"`
}

const (
	catalogueQueue = 512
	catalogueBatch = 40
	catalogueEvery = 5 * time.Second
	// catalogueDescription is what the recommender keeps of a description.
	catalogueDescription = 300
)

// Catalogue hands the facts of opened videos to the recommender in batches. Opening a video never waits for it: when
// the recommender is slow, away or switched off, the facts are dropped.
type Catalogue struct {
	client *Client
	admin  AdminSource
	queue  chan CatalogueVideo
}

func NewCatalogue(client *Client, admin AdminSource) *Catalogue {
	c := &Catalogue{client: client, admin: admin, queue: make(chan CatalogueVideo, catalogueQueue)}
	if client.cfg.Installed() {
		go c.run()
	}
	return c
}

func (c *Catalogue) Add(v CatalogueVideo) {
	if !c.client.cfg.Installed() || v.Category == "" && len(v.Tags) == 0 {
		return
	}
	if d := []rune(v.Description); len(d) > catalogueDescription {
		v.Description = string(d[:catalogueDescription])
	}
	select {
	case c.queue <- v:
	default:
	}
}

func (c *Catalogue) run() {
	tick := time.NewTicker(catalogueEvery)
	defer tick.Stop()
	var batch []CatalogueVideo
	for {
		select {
		case v := <-c.queue:
			if batch = append(batch, v); len(batch) < catalogueBatch {
				continue
			}
		case <-tick.C:
			if len(batch) == 0 {
				continue
			}
		}
		if a, err := c.admin(context.Background()); err == nil && a.Enabled {
			c.client.post(context.Background(), "/v1/catalogue", map[string]any{"videos": batch}, c.client.cfg.RequestTimeout)
		}
		batch = nil
	}
}
