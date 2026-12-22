package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"testing"
	"time"
)

// photo is a noisy picture with a red top left corner: noise keeps the file heavy, the corner shows which way is up.
func photo(w, h int, alpha uint8) *image.NRGBA {
	p := image.NewNRGBA(image.Rect(0, 0, w, h))
	random := rand.New(rand.NewPCG(1, 2))
	for y := range h {
		for x := range w {
			c := color.NRGBA{G: uint8(random.UintN(120)), B: uint8(100 + random.UintN(120)), A: alpha}
			if x < w/2 && y < h/2 {
				c = color.NRGBA{R: 230, G: uint8(random.UintN(30)), A: 255}
			}
			p.SetNRGBA(x, y, c)
		}
	}
	return p
}

func jpegFile(t *testing.T, p image.Image, orientation int) []byte {
	t.Helper()
	var file bytes.Buffer
	if err := jpeg.Encode(&file, p, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	if orientation == 0 {
		return file.Bytes()
	}
	exif := append([]byte("Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00"), byte(orientation), 0, 0, 0, 0, 0, 0)
	header := binary.BigEndian.AppendUint16([]byte{0xFF, 0xD8, 0xFF, 0xE1}, uint16(len(exif)+2))
	return append(append(header, exif...), file.Bytes()[2:]...)
}

func pngFile(t *testing.T, p image.Image) []byte {
	t.Helper()
	var file bytes.Buffer
	if err := png.Encode(&file, p); err != nil {
		t.Fatal(err)
	}
	return file.Bytes()
}

func TestShownImageKeepsThePhotoUpright(t *testing.T) {
	for orientation, corner := range map[int]string{0: "top left", 1: "top left", 2: "top right", 3: "bottom right", 4: "bottom left",
		5: "top left", 6: "top right", 7: "bottom right", 8: "bottom left"} {
		sent := jpegFile(t, photo(1200, 800, 255), orientation)
		small, media := shownImage(sent, "image/jpeg", 320)
		if media != "image/jpeg" || len(small) >= len(sent)/4 {
			t.Fatalf("orientation %d: %s of %d bytes, from %d", orientation, media, len(small), len(sent))
		}
		p, err := jpeg.Decode(bytes.NewReader(small))
		if err != nil {
			t.Fatal(err)
		}
		w, h := p.Bounds().Dx(), p.Bounds().Dy()
		if want := orientation >= 5; (w == 213 && h == 320) != want || (w == 320 && h == 213) == want {
			t.Errorf("orientation %d: %dx%d", orientation, w, h)
		}
		red := ""
		for name, at := range map[string]image.Point{"top left": {10, 10}, "top right": {w - 10, 10}, "bottom left": {10, h - 10}, "bottom right": {w - 10, h - 10}} {
			if r, _, b, _ := p.At(at.X, at.Y).RGBA(); r > b {
				red += name
			}
		}
		if red != corner {
			t.Errorf("orientation %d: corner is %q, want %q", orientation, red, corner)
		}
	}
}

func TestShownImageKeepsTransparency(t *testing.T) {
	sent := pngFile(t, photo(900, 900, 90))
	small, media := shownImage(sent, "image/png", 320)
	p, err := png.Decode(bytes.NewReader(small))
	if err != nil || media != "image/png" || len(small) >= len(sent) {
		t.Fatalf("%s of %d bytes, from %d: %v", media, len(small), len(sent), err)
	}
	if _, _, _, a := p.At(300, 300).RGBA(); a>>8 < 60 || a>>8 > 120 {
		t.Errorf("alpha became %d", a>>8)
	}
}

func TestShownImageLeavesTheRestAlone(t *testing.T) {
	var animated bytes.Buffer
	frame := image.NewPaletted(image.Rect(0, 0, 800, 800), color.Palette{color.Black, color.White})
	if err := gif.EncodeAll(&animated, &gif.GIF{Image: []*image.Paletted{frame, frame}, Delay: []int{5, 5}}); err != nil {
		t.Fatal(err)
	}
	huge := pngFile(t, image.NewPaletted(image.Rect(0, 0, 9000, 9000), color.Palette{color.Black, color.White}))
	for name, file := range map[string]struct {
		sent  []byte
		media string
	}{
		"animated GIF":      {animated.Bytes(), "image/gif"},
		"already small":     {pngFile(t, photo(64, 64, 255)), "image/png"},
		"too many pixels":   {huge, "image/png"},
		"cut short":         {jpegFile(t, photo(1200, 800, 255), 6)[:4000], "image/jpeg"},
		"signature only":    {[]byte{0xFF, 0xD8, 0xFF, 0xE1, 0xFF}, "image/jpeg"},
		"WebP, not decoded": {[]byte("RIFF1234WEBP"), "image/webp"},
	} {
		if got, media := shownImage(file.sent, file.media, 320); !bytes.Equal(got, file.sent) || media != file.media {
			t.Errorf("%s: changed to %s of %d bytes, from %d", name, media, len(got), len(file.sent))
		}
	}
}

// TestShrinkStoredImages needs PostgreSQL (TEST_DATABASE_URL): a photo kept at full size gets lighter behind the same
// address, a GIF and a light picture stay as they are, and a second start has nothing left to do.
func TestShrinkStoredImages(t *testing.T) {
	s, user, call := accountTest(t, func(s *Server, rt *Router) { s.uploadRoutes(rt); s.avatarRoutes(rt) })
	ctx := context.Background()
	heavy, light := jpegFile(t, photo(1500, 1500, 255), 0), pngFile(t, photo(100, 100, 255))
	put := func(id, media string, content []byte) {
		t.Cleanup(func() { s.DB.Exec(ctx, "DELETE FROM user_avatars WHERE user_id = $1", id) })
		if _, err := s.DB.Exec(ctx, "INSERT INTO user_avatars (user_id, media_type, content, version, updated_at) VALUES ($1, $2, $3, $4, $5)",
			id, media, content, imageVersion(content), time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	size := func(id string) (n int, version string) {
		if err := s.DB.QueryRow(ctx, "SELECT octet_length(content), version FROM user_avatars WHERE user_id = $1", id).Scan(&n, &version); err != nil {
			t.Fatal(err)
		}
		return n, version
	}
	put(user+"-heavy", "image/jpeg", heavy)
	put(user+"-light", "image/png", light)
	s.ShrinkStoredImages(ctx)
	first, version := size(user + "-heavy")
	if first >= lightImageBytes || version != imageVersion(heavy) {
		t.Errorf("heavy photo: %d bytes from %d, version changed: %v", first, len(heavy), version != imageVersion(heavy))
	}
	if n, _ := size(user + "-light"); n != len(light) {
		t.Errorf("light picture changed to %d bytes from %d", n, len(light))
	}
	s.ShrinkStoredImages(ctx)
	if n, _ := size(user + "-heavy"); n != first {
		t.Errorf("second pass changed the photo again: %d then %d bytes", first, n)
	}
	served := call("GET", "/avatar/custom/"+user+"-heavy/"+version, "")
	if served.Code != 200 || served.Body.Len() != first {
		t.Errorf("served %d with %d bytes, want %d", served.Code, served.Body.Len(), first)
	}
	if sent := call("PUT", "/profile/avatar/custom", string(heavy)); sent.Code != 200 {
		t.Fatalf("upload answered %d: %s", sent.Code, sent.Body)
	}
	t.Cleanup(func() { s.DB.Exec(ctx, "DELETE FROM user_avatars WHERE user_id = $1", user) })
	if n, _ := size(user); n >= lightImageBytes {
		t.Errorf("uploaded photo kept %d bytes, from %d", n, len(heavy))
	}
}
