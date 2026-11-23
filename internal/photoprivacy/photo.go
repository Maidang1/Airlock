// Package photoprivacy prepares copies of photos for host-to-guest transfers.
package photoprivacy

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	_ "golang.org/x/image/webp"
)

var errFormat = errors.New("无法安全移除照片元数据，请重新导出 JPEG 或 PNG 后再传入")

var errTooLarge = errors.New("照片超过 64 MiB，请缩小副本后再传入")

const maxPhoto = 64 << 20

// Prepare preserves streaming for ordinary files. Photo containers are rebuilt
// before any bytes are returned, so a malformed trailer cannot leak metadata.
func Prepare(name string, input io.Reader, size int64) (io.Reader, int64, error) {
	r := bufio.NewReader(input)
	head, err := r.Peek(512)
	if err != nil && err != io.EOF {
		return nil, 0, err
	}
	var clean func([]byte) ([]byte, error)
	switch http.DetectContentType(head) {
	case "image/jpeg":
		clean = jpegPhoto
	case "image/png":
		clean = CleanPNG
	case "image/webp":
		clean = webpPhoto
	case "image/gif":
		clean = gifPhoto
	}
	if clean == nil {
		ext := strings.ToLower(filepath.Ext(name))
		switch ext {
		case ".jpg", ".jpeg", ".jpe", ".jfif", ".mpo", ".png", ".apng", ".webp", ".gif", ".heic", ".heif", ".hif", ".avif", ".tif", ".tiff", ".dng", ".cr2", ".cr3", ".nef", ".arw", ".orf", ".raf", ".rw2", ".jxl", ".xmp":
			return nil, 0, errFormat
		}
		if bytes.HasPrefix(head, []byte("II\x2a\x00")) || bytes.HasPrefix(head, []byte("MM\x00\x2a")) || isHEIF(head) {
			return nil, 0, errFormat
		}
		return r, size, nil
	}
	if size > maxPhoto {
		return nil, 0, errTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(r, maxPhoto+1))
	if err != nil {
		return nil, 0, err
	}
	if len(data) > maxPhoto {
		return nil, 0, errTooLarge
	}
	data, err = clean(data)
	if err != nil {
		return nil, 0, err
	}
	if _, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil {
		return nil, 0, errFormat
	}
	return bytes.NewReader(data), int64(len(data)), nil
}

func isHEIF(b []byte) bool {
	if len(b) < 16 || string(b[4:8]) != "ftyp" {
		return false
	}
	end := min(uint64(binary.BigEndian.Uint32(b)), uint64(len(b)))
	for i := 8; i+4 <= int(end); i += 4 {
		if i == 12 {
			continue
		}
		switch string(b[i : i+4]) {
		case "heic", "heix", "hevc", "hevx", "heim", "heis", "mif1", "msf1", "avif", "avis", "crx ":
			return true
		}
	}
	return false
}

// Keep only the orientation value, never offsets, thumbnails or other IFDs.
func orientation(b []byte) []byte {
	b = bytes.TrimPrefix(b, []byte("Exif\x00\x00"))
	if len(b) < 8 {
		return nil
	}
	var order binary.ByteOrder
	switch string(b[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return nil
	}
	if order.Uint16(b[2:]) != 42 {
		return nil
	}
	off := uint64(order.Uint32(b[4:]))
	if off+2 > uint64(len(b)) {
		return nil
	}
	n := int(order.Uint16(b[off:]))
	b = b[off+2:]
	for i := 0; i < n && len(b) >= 12; i++ {
		if order.Uint16(b) == 274 && order.Uint16(b[2:]) == 3 && order.Uint32(b[4:]) == 1 {
			v := order.Uint16(b[8:])
			if v < 2 || v > 8 {
				return nil
			}
			return []byte{'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 18, 1, 3, 0, 1, 0, 0, 0, byte(v), 0, 0, 0, 0, 0, 0, 0}
		}
		b = b[12:]
	}
	return nil
}

func jpegPhoto(data []byte) ([]byte, error) {
	var out bytes.Buffer
	out.Write(data[:2])
	b := data[2:]
	for len(b) >= 2 && b[0] == 0xff {
		for len(b) > 1 && b[1] == 0xff {
			b = b[1:]
		}
		if len(b) < 2 {
			return nil, errFormat
		}
		m := b[1]
		if m == 0xd9 {
			out.Write(b[:2])
			return out.Bytes(), nil
		}
		if len(b) < 4 {
			return nil, errFormat
		}
		end := 2 + int(binary.BigEndian.Uint16(b[2:]))
		if end < 4 || end > len(b) {
			return nil, errFormat
		}
		if m == 0xe1 && bytes.HasPrefix(b[4:end], []byte("Exif\x00\x00")) {
			if t := orientation(b[4:end]); t != nil {
				out.Write([]byte{0xff, 0xe1, 0, byte(len(t) + 8)})
				out.WriteString("Exif\x00\x00")
				out.Write(t)
			}
		} else if (m == 0xee && end == 16 && string(b[4:9]) == "Adobe") || (m >= 0xc0 && m <= 0xcf) || (m >= 0xda && m <= 0xdf) {
			out.Write(b[:end])
		}
		b = b[end:]
		if m != 0xda {
			continue
		}
		// Progressive JPEG can contain metadata between scans.
		start := 0
		for {
			k := bytes.IndexByte(b[start:], 0xff)
			if k < 0 {
				return nil, errFormat
			}
			k += start
			j := k + 1
			for j < len(b) && b[j] == 0xff {
				j++
			}
			if j >= len(b) {
				return nil, errFormat
			}
			if b[j] != 0 && !(b[j] >= 0xd0 && b[j] <= 0xd7) {
				out.Write(b[:k])
				b = b[j-1:]
				break
			}
			start = j + 1
		}
	}
	return nil, errFormat
}

// CleanPNG strips metadata chunks while preserving pixel and animation data.
func CleanPNG(b []byte) ([]byte, error) {
	if !bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) {
		return nil, errFormat
	}
	var out bytes.Buffer
	out.Write(b[:8])
	b = b[8:]
	for len(b) >= 12 {
		n := uint64(binary.BigEndian.Uint32(b))
		if n+12 > uint64(len(b)) {
			return nil, errFormat
		}
		chunk := b[:n+12]
		b = b[n+12:]
		if crc32.ChecksumIEEE(chunk[4:8+n]) != binary.BigEndian.Uint32(chunk[8+n:]) {
			return nil, errFormat
		}
		switch string(chunk[4:8]) {
		case "eXIf":
			if t := orientation(chunk[8 : 8+n]); t != nil {
				payload := append([]byte("eXIf"), t...)
				out.Write(binary.BigEndian.AppendUint32(nil, uint32(len(t))))
				out.Write(payload)
				out.Write(binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE(payload)))
			}
		case "IHDR", "IDAT", "PLTE", "tRNS", "sRGB", "gAMA", "cHRM", "pHYs", "sBIT", "bKGD", "acTL", "fcTL", "fdAT":
			out.Write(chunk)
		case "IEND":
			if n != 0 {
				return nil, errFormat
			}
			out.Write(chunk)
			return out.Bytes(), nil
		}
	}
	return nil, errFormat
}

func webpPhoto(b []byte) ([]byte, error) {
	if len(b) < 12 || uint64(binary.LittleEndian.Uint32(b[4:]))+8 != uint64(len(b)) {
		return nil, errFormat
	}
	var out bytes.Buffer
	out.Write(b[:12])
	b = b[12:]
	flag := -1
	var t []byte
	for len(b) >= 8 {
		n := uint64(binary.LittleEndian.Uint32(b[4:]))
		end := 8 + n + n%2
		if end > uint64(len(b)) {
			return nil, errFormat
		}
		switch string(b[:4]) {
		case "VP8X":
			if n != 10 {
				return nil, errFormat
			}
			flag = out.Len() + 8
			out.Write(b[:end])
			out.Bytes()[flag] &^= 0x2c
		case "ANMF":
			// A frame is itself a sequence of RIFF chunks. Copy only the
			// compression and alpha chunks, never nested metadata.
			if n < 16 {
				return nil, errFormat
			}
			frame := b[24 : 8+n]
			offset := out.Len()
			out.Write(b[:24])
			for len(frame) >= 8 {
				length := uint64(binary.LittleEndian.Uint32(frame[4:]))
				frameEnd := 8 + length + length%2
				if frameEnd > uint64(len(frame)) {
					return nil, errFormat
				}
				switch string(frame[:4]) {
				case "VP8 ", "VP8L", "ALPH":
					out.Write(frame[:frameEnd])
				}
				frame = frame[frameEnd:]
			}
			if len(frame) != 0 {
				return nil, errFormat
			}
			binary.LittleEndian.PutUint32(out.Bytes()[offset+4:], uint32(out.Len()-offset-8))
		case "VP8 ", "VP8L", "ALPH", "ANIM":
			out.Write(b[:end])
		case "EXIF":
			t = orientation(b[8 : 8+n])
		}
		b = b[end:]
	}
	if len(b) != 0 {
		return nil, errFormat
	}
	if t != nil && flag >= 0 {
		out.Bytes()[flag] |= 8
		out.WriteString("EXIF")
		out.Write(binary.LittleEndian.AppendUint32(nil, uint32(len(t))))
		out.Write(t)
	}
	result := out.Bytes()
	binary.LittleEndian.PutUint32(result[4:], uint32(len(result)-8))
	return result, nil
}

// Walk GIF blocks without expanding animation frames. Keep only rendering
// controls and the standard loop count, dropping comments and app payloads.
func gifPhoto(b []byte) ([]byte, error) {
	if len(b) < 13 {
		return nil, errFormat
	}
	end := 13 + gifTableSize(b[10])
	if end > len(b) {
		return nil, errFormat
	}
	var out bytes.Buffer
	out.Write(b[:end])
	b = b[end:]
	for len(b) > 0 {
		keep := false
		switch b[0] {
		case 0x3b:
			out.WriteByte(0x3b)
			return out.Bytes(), nil
		case 0x2c:
			if len(b) < 10 {
				return nil, errFormat
			}
			end = 11 + gifTableSize(b[9])
			keep = true
		case 0x21:
			if len(b) < 2 {
				return nil, errFormat
			}
			end = 2
			keep = (b[1] == 0xf9 && len(b) >= 8 && b[2] == 4 && b[7] == 0) || (bytes.HasPrefix(b, []byte("\x21\xff\x0bNETSCAPE2.0\x03\x01")) && len(b) >= 19 && b[18] == 0)
		default:
			return nil, errFormat
		}
		for {
			if end >= len(b) {
				return nil, errFormat
			}
			n := int(b[end])
			end += 1 + n
			if n == 0 {
				break
			}
		}
		if keep {
			out.Write(b[:end])
		}
		b = b[end:]
	}
	return nil, errFormat
}
func gifTableSize(p byte) int {
	if p&128 == 0 {
		return 0
	}
	return 3 << (1 + (p & 7))
}
