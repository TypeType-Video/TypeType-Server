package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/jpeg"
	"image/png"
	"sync"

	"github.com/jackc/pgx/v5"
	"golang.org/x/image/draw"
)

const (
	avatarSide      = 320
	seekbarIconSide = 160
	// A decoded picture takes up to 8 bytes a pixel, whatever its file weighs.
	maxDecodedPixels = 16_000_000
	lightImageBytes  = 100 << 10
)

// One picture is decoded at a time: a few phone photos sent together would fill a small machine.
var decoding sync.Mutex

// shownImage is a photo at the size the apps show it, or the file as it was sent when that is no lighter. An animated
// GIF is left alone: how much memory its frames take is only known once they are decoded.
func shownImage(sent []byte, media string, side int) ([]byte, string) {
	if media != "image/jpeg" && media != "image/png" {
		return sent, media
	}
	size, _, err := image.DecodeConfig(bytes.NewReader(sent))
	if err != nil || size.Width*size.Height > maxDecodedPixels || size.Width <= side && size.Height <= side && len(sent) <= lightImageBytes {
		return sent, media
	}
	decoding.Lock()
	defer decoding.Unlock()
	picture, _, err := image.Decode(bytes.NewReader(sent))
	if err != nil {
		return sent, media
	}
	small := scaledDown(picture, side)
	if media == "image/jpeg" {
		small = upright(small, exifOrientation(sent))
	}
	var out bytes.Buffer
	if png.Encode(&out, small) != nil {
		return sent, media
	}
	best, kind := out.Bytes(), "image/png"
	if small.Opaque() {
		var photo bytes.Buffer
		if jpeg.Encode(&photo, small, &jpeg.Options{Quality: 88}) == nil && photo.Len() < len(best) {
			best, kind = photo.Bytes(), "image/jpeg"
		}
	}
	if len(best) >= len(sent) {
		return sent, media
	}
	return best, kind
}

func scaledDown(picture image.Image, side int) *image.NRGBA {
	w, h := picture.Bounds().Dx(), picture.Bounds().Dy()
	if longest := max(w, h); longest > side {
		w, h = max(1, w*side/longest), max(1, h*side/longest)
	}
	small := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(small, small.Bounds(), picture, picture.Bounds(), draw.Src, nil)
	return small
}

// upright turns the picture the way its camera asked viewers to: the new file no longer says it.
func upright(p *image.NRGBA, orientation int) *image.NRGBA {
	if orientation < 2 || orientation > 8 {
		return p
	}
	w, h := p.Bounds().Dx(), p.Bounds().Dy()
	from := map[int]func(x, y int) (int, int){
		2: func(x, y int) (int, int) { return w - 1 - x, y },
		3: func(x, y int) (int, int) { return w - 1 - x, h - 1 - y },
		4: func(x, y int) (int, int) { return x, h - 1 - y },
		5: func(x, y int) (int, int) { return y, x },
		6: func(x, y int) (int, int) { return y, h - 1 - x },
		7: func(x, y int) (int, int) { return w - 1 - y, h - 1 - x },
		8: func(x, y int) (int, int) { return w - 1 - y, x },
	}[orientation]
	size := image.Rect(0, 0, w, h)
	if orientation >= 5 {
		size = image.Rect(0, 0, h, w)
	}
	turned := image.NewNRGBA(size)
	for y := range size.Dy() {
		for x := range size.Dx() {
			sx, sy := from(x, y)
			turned.SetNRGBA(x, y, p.NRGBAAt(sx, sy))
		}
	}
	return turned
}

// exifOrientation reads how a JPEG is to be turned, 1 when it does not say.
func exifOrientation(b []byte) int {
	for i := 2; i+4 <= len(b) && b[i] == 0xFF; {
		length := int(binary.BigEndian.Uint16(b[i+2:]))
		end := min(i+2+length, len(b))
		if b[i+1] == 0xDA || length < 2 {
			break
		}
		if exif, ok := bytes.CutPrefix(b[i+4:end], []byte("Exif\x00\x00")); ok && b[i+1] == 0xE1 {
			return tiffOrientation(exif)
		}
		i = end
	}
	return 1
}

func tiffOrientation(b []byte) int {
	if len(b) < 8 {
		return 1
	}
	var order binary.ByteOrder = binary.BigEndian
	if b[0] == 'I' {
		order = binary.LittleEndian
	}
	at := int64(order.Uint32(b[4:]))
	if at+2 > int64(len(b)) {
		return 1
	}
	entries := b[at+2:]
	for range order.Uint16(b[at:]) {
		if len(entries) < 12 {
			break
		}
		if order.Uint16(entries) == 0x0112 {
			return int(order.Uint16(entries[8:]))
		}
		entries = entries[12:]
	}
	return 1
}

// ShrinkStoredImages rewrites the pictures kept at full size by earlier versions. Their address stays the same.
func (s *Server) ShrinkStoredImages(ctx context.Context) {
	for table, side := range map[string]int{"user_avatars": avatarSide, "user_seekbar_icons": seekbarIconSide} {
		rows, err := s.DB.Query(ctx, "SELECT user_id FROM "+table+" WHERE media_type IN ('image/jpeg', 'image/png') AND octet_length(content) > $1", lightImageBytes)
		if err != nil {
			return
		}
		users, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return
		}
		for _, user := range users {
			var content []byte
			var media, version string
			if s.DB.QueryRow(ctx, "SELECT content, media_type, version FROM "+table+" WHERE user_id = $1", user).Scan(&content, &media, &version) != nil {
				continue
			}
			small, kind := shownImage(content, media, side)
			if len(small) == len(content) {
				continue
			}
			if _, err := s.DB.Exec(ctx, "UPDATE "+table+" SET content = $3, media_type = $4 WHERE user_id = $1 AND version = $2", user, version, small, kind); err != nil {
				s.Log.Warn("stored image left at full size", "table", table, "err", err)
			}
		}
	}
}
