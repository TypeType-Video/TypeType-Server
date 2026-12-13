package youtube

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"net/url"
)

// channelSorts are the orders of the chips above a channel's videos tab.
var channelSorts = map[string]uint64{"latest": 4, "popular": 2, "oldest": 5}

func ValidChannelSort(sort string) bool { return channelSorts[sort] != 0 }

// sortToken is the continuation behind one of those chips. YouTube reads the order from it and accepts any id for the
// grid to reload, so the videos tab need not be read again for each order.
func sortToken(channelID string, order uint64) string {
	grid := protoBytes(nil, 1, []byte("00000000-0000-4000-8000-000000000000"))
	grid = binary.AppendUvarint(grid, 3<<3)
	grid = binary.AppendUvarint(grid, order)
	tab := protoBytes(nil, 110, protoBytes(nil, 3, protoBytes(nil, 15, protoBytes(nil, 8, grid))))
	target := protoBytes(nil, 2, []byte(channelID))
	target = protoBytes(target, 3, []byte(url.QueryEscape(base64.StdEncoding.EncodeToString(tab))))
	return url.QueryEscape(base64.URLEncoding.EncodeToString(protoBytes(nil, 80226972, target)))
}

// SortedChannel is the first page of a channel's videos in another order, under the header of the page already read.
func (c *Client) SortedChannel(ctx context.Context, raw, sort string, header *Channel) (*Channel, error) {
	id, _, err := c.ChannelTarget(ctx, raw)
	if err != nil {
		return nil, err
	}
	res, err := c.call(ctx, Web, "browse", map[string]any{"continuation": sortToken(id, channelSorts[sort])}, channelSkip)
	if err != nil {
		return nil, err
	}
	ch := *header
	ch.ID, ch.Videos, ch.NextPage = id, []VideoItem{}, nil
	c.fillGrid(&ch, continuationItems(res, "reloadContinuationItemsCommand"))
	return &ch, nil
}
