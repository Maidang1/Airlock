package photoprivacy

import (
	"archive/tar"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"testing"

	"golang.org/x/image/webp"
)

const location = "GPSLatitude=31.234;GPSLongitude=121.456"

func pngChunk(kind string, data []byte) []byte {
	payload := append([]byte(kind), data...)
	chunk := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	chunk = append(chunk, payload...)
	return binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(payload))
}

func withMetadataPNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	end := b.Len() - 12
	data := bytes.Clone(b.Bytes()[:end])
	data = append(data, pngChunk("tEXt", []byte("comment\x00"+location))...)
	return append(data, b.Bytes()[end:]...)
}

func cleaned(t *testing.T, name string, src []byte) []byte {
	t.Helper()
	before := bytes.Clone(src)
	reader, size, err := Prepare(name, bytes.NewReader(src), int64(len(src)))
	if err != nil {
		t.Fatal(err)
	}
	result, err := io.ReadAll(reader)
	if err != nil || int64(len(result)) != size || !bytes.Equal(before, src) || bytes.Contains(result, []byte(location)) {
		t.Fatal("bad cleaned copy", err)
	}
	return result
}

func TestMetadataCopies(t *testing.T) {
	t.Run("PNG signature despite renamed extension", func(t *testing.T) {
		data := cleaned(t, "attachment.bin", withMetadataPNG(t))
		if _, err := png.Decode(bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("JPEG EXIF orientation retained, thumbnail and XMP removed", func(t *testing.T) {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
			t.Fatal(err)
		}
		ifd := []byte{'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 18, 1, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0}
		exif := append([]byte("Exif\x00\x00"), ifd...)
		exif = append(exif, location...)
		data := []byte{255, 216}
		for _, payload := range [][]byte{exif, []byte("http://ns.adobe.com/xap/1.0/\x00" + location)} {
			data = append(data, 255, 225)
			data = binary.BigEndian.AppendUint16(data, uint16(len(payload)+2))
			data = append(data, payload...)
		}
		data = append(data, b.Bytes()[2:]...)
		result := cleaned(t, "1.jpg", append(data, location...))
		if _, err := jpeg.Decode(bytes.NewReader(result)); err != nil || !bytes.Contains(result, ifd) {
			t.Fatal("invalid JPEG or lost orientation", err)
		}
	})
	t.Run("GIF animation retained", func(t *testing.T) {
		frame := image.NewPaletted(image.Rect(0, 0, 2, 2), color.Palette{color.Black, color.White})
		var b bytes.Buffer
		if err := gif.EncodeAll(&b, &gif.GIF{Image: []*image.Paletted{frame, frame}, Delay: []int{2, 4}, LoopCount: 3}); err != nil {
			t.Fatal(err)
		}
		data := append(bytes.Clone(b.Bytes()[:b.Len()-1]), 0x21, 0xfe, byte(len(location)))
		data = append(data, location...)
		data = append(data, 0, 0x3b)
		result, err := gif.DecodeAll(bytes.NewReader(cleaned(t, "x.gif", data)))
		if err != nil || len(result.Image) != 2 || result.LoopCount != 3 {
			t.Fatal("animation changed", err)
		}
	})
	t.Run("WebP extended container", func(t *testing.T) {
		base, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		b.Write(base[:12])
		b.WriteString("VP8X")
		b.Write([]byte{10, 0, 0, 0, 4, 0, 0, 0, 0, 0, 0, 0, 0, 0})
		b.Write(base[12 : int(binary.LittleEndian.Uint32(base[4:]))+8])
		b.WriteString("XMP ")
		b.Write(binary.LittleEndian.AppendUint32(nil, uint32(len(location))))
		b.WriteString(location)
		if len(location)%2 != 0 {
			b.WriteByte(0)
		}
		binary.LittleEndian.PutUint32(b.Bytes()[4:], uint32(b.Len()-8))
		if _, err := webp.Decode(bytes.NewReader(cleaned(t, "x.webp", b.Bytes()))); err != nil {
			t.Fatal(err)
		}
	})
}
func TestArchiveAndUnsupportedPhotos(t *testing.T) {
	var archive, output bytes.Buffer
	w := tar.NewWriter(&archive)
	src := withMetadataPNG(t)
	for name, data := range map[string][]byte{"album/photo.png": src, "album/note.txt": []byte("notes")} {
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		w.Write(data)
	}
	w.Close()
	if err := CleanArchive(&output, &archive); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(output.Bytes(), []byte(location)) {
		t.Fatal("metadata survived clipboard archive")
	}
	r := tar.NewReader(&output)
	for i := 0; i < 2; i++ {
		h, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(r)
		if h.Name == "album/photo.png" {
			if _, err := png.Decode(bytes.NewReader(data)); err != nil {
				t.Fatal(err)
			}
		} else if string(data) != "notes" {
			t.Fatal("ordinary file changed")
		}
	}
	for _, in := range []struct {
		name string
		data []byte
	}{{"x.png", src[:len(src)-2]}, {"renamed.bin", []byte("\x00\x00\x00\x14ftypheic\x00\x00\x00\x00")}, {"x.nef", []byte{1}}, {"x.jpg", []byte{255, 216, 255, 255, 255}}} {
		if _, _, err := Prepare(in.name, bytes.NewReader(in.data), -1); err == nil {
			t.Fatalf("accepted invalid or unsupported %s", in.name)
		}
	}
}
