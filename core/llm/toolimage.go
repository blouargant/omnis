package llm

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
)

const (
	// maxModelImageDim bounds both sides of an image sent to a model.
	maxModelImageDim = 2000
	// maxModelImageBase64 bounds the base64 length of an image sent to a
	// model (4.5 MiB).
	maxModelImageBase64 = 4718592
	// maxModelImagePixels bounds the declared size of an image we agree to
	// decode (64 Mpx), so a tiny file claiming huge dimensions cannot make
	// the decoder allocate gigabytes.
	maxModelImagePixels = 64_000_000

	noteFormat   = "not sent to the model (format)"
	noteTooLarge = "not sent to the model (too large)"
)

// modelImage returns the bytes of the image at path to send to a model:
// the original when it already fits the size caps, else a downscaled and/or
// re-encoded copy cached next to the original as <path>.model.<ext> (reused
// while newer than the original). The original is never modified. When the
// image cannot be sent, data is empty and note says why.
func modelImage(path, mime string) (data []byte, outMIME string, note string, err error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, "", "", err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", "", err
	}
	cfg, format, derr := image.DecodeConfig(bytes.NewReader(raw))
	if derr != nil || (format != "png" && format != "jpeg" && format != "gif") {
		return nil, "", noteFormat, nil
	}
	if format != "gif" && cfg.Width <= maxModelImageDim && cfg.Height <= maxModelImageDim &&
		base64.StdEncoding.EncodedLen(len(raw)) <= maxModelImageBase64 {
		return raw, "image/" + format, "", nil
	}

	if int64(cfg.Width)*int64(cfg.Height) > maxModelImagePixels {
		return nil, "", noteTooLarge, nil
	}

	for _, c := range []struct{ ext, mime string }{{"png", "image/png"}, {"jpg", "image/jpeg"}} {
		cp := path + ".model." + c.ext
		if cst, e := os.Stat(cp); e == nil && cst.ModTime().After(st.ModTime()) {
			if b, e := os.ReadFile(cp); e == nil && base64.StdEncoding.EncodedLen(len(b)) <= maxModelImageBase64 {
				return b, c.mime, "", nil
			}
		}
	}

	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "", noteFormat, nil
	}
	img = scaleToFit(img, maxModelImageDim)

	var out []byte
	var ext string
	if format == "jpeg" {
		out, ext = encodeJPEG(img, 85), "jpg"
	} else {
		out, ext = encodePNG(img), "png"
	}
	if base64.StdEncoding.EncodedLen(len(out)) > maxModelImageBase64 && ext == "png" {
		out, ext = encodeJPEG(img, 85), "jpg"
	}
	if base64.StdEncoding.EncodedLen(len(out)) > maxModelImageBase64 {
		out = encodeJPEG(img, 70)
	}
	if out == nil || base64.StdEncoding.EncodedLen(len(out)) > maxModelImageBase64 {
		return nil, "", noteTooLarge, nil
	}
	// Best effort: a cache write failure never fails the call.
	_ = writeFileAtomic(path+".model."+ext, out)
	if ext == "jpg" {
		return out, "image/jpeg", "", nil
	}
	return out, "image/png", "", nil
}

func encodePNG(img image.Image) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}

// encodeJPEG flattens transparency onto white (JPEG has no alpha).
func encodeJPEG(img image.Image, quality int) []byte {
	b := img.Bounds()
	flat := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(flat, flat.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), img, b.Min, draw.Over)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, flat, &jpeg.Options{Quality: quality}); err != nil {
		return nil
	}
	return buf.Bytes()
}

// writeFileAtomic writes via a temp file in the same directory and a rename,
// so a concurrent reader never sees a half-written file.
func writeFileAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".model-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(name)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0o644); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return fmt.Errorf("cache image: %w", err)
	}
	return nil
}

// scaleToFit returns img as an *image.RGBA no larger than max on either side,
// keeping the aspect ratio, using area averaging (box filter) of
// alpha-premultiplied samples. An image already within max is returned
// converted but unscaled.
func scaleToFit(img image.Image, max int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	var src *image.RGBA
	if rgba, ok := img.(*image.RGBA); ok {
		src = rgba.SubImage(b).(*image.RGBA) // shares Pix; Pix[0] is the (Min) pixel
	} else {
		src = image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
	}
	if w <= max && h <= max {
		return src
	}
	dw, dh := w, h
	if w >= h {
		dw, dh = max, (h*max+w/2)/w
	} else {
		dw, dh = (w*max+h/2)/h, max
	}
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for dy := 0; dy < dh; dy++ {
		y0, y1 := dy*h/dh, (dy+1)*h/dh
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for dx := 0; dx < dw; dx++ {
			x0, x1 := dx*w/dw, (dx+1)*w/dw
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bl, a uint64
			for y := y0; y < y1; y++ {
				row := src.Pix[y*src.Stride:]
				for x := x0; x < x1; x++ {
					p := row[x*4 : x*4+4]
					r += uint64(p[0])
					g += uint64(p[1])
					bl += uint64(p[2])
					a += uint64(p[3])
				}
			}
			n := uint64((y1 - y0) * (x1 - x0))
			o := dst.Pix[dy*dst.Stride+dx*4:]
			o[0], o[1], o[2], o[3] = byte(r/n), byte(g/n), byte(bl/n), byte(a/n)
		}
	}
	return dst
}
