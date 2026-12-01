package llm

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writePNG(t *testing.T, path string, w, h int, noisy bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	r := rand.New(rand.NewSource(1))
	for i := 0; i < len(img.Pix); i += 4 {
		if noisy {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2] = byte(r.Intn(256)), byte(r.Intn(256)), byte(r.Intn(256))
		} else {
			x := (i / 4) % w
			img.Pix[i], img.Pix[i+1], img.Pix[i+2] = byte(x), byte(x/2), 128
		}
		img.Pix[i+3] = 255
	}
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestModelImageSmallUnchanged(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.png")
	orig := writePNG(t, p, 100, 80, false)
	data, mime, note, err := modelImage(p, "image/png")
	if err != nil || note != "" || mime != "image/png" || !bytes.Equal(data, orig) {
		t.Fatalf("got len=%d mime=%q note=%q err=%v", len(data), mime, note, err)
	}
	if _, err := os.Stat(p + ".model.png"); err == nil {
		t.Fatal("no cache file expected for an unchanged image")
	}
}

func TestModelImageDownscalesLargePNG(t *testing.T) {
	p := filepath.Join(t.TempDir(), "big.png")
	orig := writePNG(t, p, 4000, 3000, false)
	data, mime, note, err := modelImage(p, "image/png")
	if err != nil || note != "" || mime != "image/png" {
		t.Fatalf("mime=%q note=%q err=%v", mime, note, err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width > 2000 || cfg.Height > 2000 {
		t.Fatalf("size %dx%d", cfg.Width, cfg.Height)
	}
	if d := cfg.Height*4000 - cfg.Width*3000; d > 4000 || d < -4000 {
		t.Fatalf("aspect not kept: %dx%d", cfg.Width, cfg.Height)
	}
	if base64.StdEncoding.EncodedLen(len(data)) > maxModelImageBase64 {
		t.Fatal("over base64 cap")
	}
	after, _ := os.ReadFile(p)
	if !bytes.Equal(after, orig) {
		t.Fatal("original modified")
	}
	cache := p + ".model.png"
	st, err := os.Stat(cache)
	if err != nil {
		t.Fatalf("cache missing: %v", err)
	}
	// Reuse: mark the cache with a sentinel mtime and check it is not rewritten.
	old := time.Now().Add(time.Hour)
	if err := os.Chtimes(cache, old, old); err != nil {
		t.Fatal(err)
	}
	data2, _, _, err := modelImage(p, "image/png")
	if err != nil || !bytes.Equal(data, data2) {
		t.Fatal("cached copy not reused")
	}
	st2, _ := os.Stat(cache)
	if !st2.ModTime().Equal(old) || st.Size() != st2.Size() {
		t.Fatal("cache rewritten")
	}
}

func TestModelImageGIFToPNG(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.gif")
	pal := color.Palette{color.Black, color.White}
	g := image.NewPaletted(image.Rect(0, 0, 10, 10), pal)
	g.SetColorIndex(3, 3, 1)
	var buf bytes.Buffer
	if err := gif.Encode(&buf, g, nil); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(p, buf.Bytes(), 0o644)
	data, mime, note, err := modelImage(p, "image/gif")
	if err != nil || note != "" || mime != "image/png" {
		t.Fatalf("mime=%q note=%q err=%v", mime, note, err)
	}
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
}

func TestModelImageWebPNotSent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.webp")
	os.WriteFile(p, []byte("RIFF\x00\x00\x00\x00WEBPVP8 "), 0o644)
	data, _, note, err := modelImage(p, "image/webp")
	if err != nil || len(data) != 0 || note != "not sent to the model (format)" {
		t.Fatalf("data=%d note=%q err=%v", len(data), note, err)
	}
}

func TestModelImageNoisyPNGFallsBackToJPEG(t *testing.T) {
	p := filepath.Join(t.TempDir(), "noise.png")
	writePNG(t, p, 2000, 2000, true)
	data, mime, note, err := modelImage(p, "image/png")
	if err != nil || note != "" || mime != "image/jpeg" {
		t.Fatalf("mime=%q note=%q err=%v", mime, note, err)
	}
	if base64.StdEncoding.EncodedLen(len(data)) > maxModelImageBase64 {
		t.Fatal("over cap")
	}
	if _, err := jpeg.Decode(bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
}

func TestModelImageRefusesHugeDeclaredSize(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	binary.BigEndian.PutUint32(b[16:], 40000)
	binary.BigEndian.PutUint32(b[20:], 40000)
	binary.BigEndian.PutUint32(b[29:], crc32.ChecksumIEEE(b[12:29]))
	p := filepath.Join(t.TempDir(), "huge.png")
	os.WriteFile(p, b, 0o644)
	start := time.Now()
	data, _, note, err := modelImage(p, "image/png")
	if err != nil || len(data) != 0 || note != "not sent to the model (too large)" {
		t.Fatalf("data=%d note=%q err=%v", len(data), note, err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("too slow: image was probably decoded")
	}
}
