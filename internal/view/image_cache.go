package view

import (
	"bytes"
	"image"
	"os"
	"time"

	"github.com/egoist/mygo/ui"
)

// cachedImgEntry is a picture decoded from a file, as the file was when
// decoded: a file written again since is decoded again.
type cachedImgEntry struct {
	src ui.ImageSource
	// w, h are the picture's own size, which src may be smaller than.
	w, h   float32
	failed bool
	mod    time.Time
	size   int64
	// bytes are the pixels src holds; used orders entries by last use.
	bytes int64
	used  uint64
}

// current reports whether e was decoded from the file as info has it.
func (e cachedImgEntry) current(info os.FileInfo) bool {
	return e.mod.Equal(info.ModTime()) && e.size == info.Size()
}

func (e cachedImgEntry) result() (ui.ImageSource, float32, float32, bool) {
	if e.failed || e.src == nil {
		return nil, 0, 0, false
	}
	return e.src, e.w, e.h, true
}

// cachedImage returns a thumbnail of the image at path, no larger than
// thumbMaxSide on either side, with the picture's own size. The cache
// holds at most maxCachedImages thumbnails and maxCachedImageBytes of
// pixels, letting the least recently used go first.
func (m *Model) cachedImage(path string) (ui.ImageSource, float32, float32, bool) {
	if path == "" {
		return nil, 0, 0, false
	}
	if m.imageCache == nil {
		m.imageCache = map[string]cachedImgEntry{}
	}
	m.imageUse++
	info, err := os.Stat(path)
	if entry, ok := m.imageCache[path]; ok && err == nil && entry.current(info) {
		entry.used = m.imageUse
		m.imageCache[path] = entry
		return entry.result()
	}
	delete(m.imageCache, path)
	entry := loadImage(path, info, err, thumbMaxSide)
	entry.used = m.imageUse
	m.evictImages(entry.bytes)
	m.imageCache[path] = entry
	return entry.result()
}

// evictImages makes room in the cache for an entry of n bytes.
func (m *Model) evictImages(n int64) {
	total := n
	for _, e := range m.imageCache {
		total += e.bytes
	}
	for len(m.imageCache) > 0 && (len(m.imageCache) >= maxCachedImages || total > maxCachedImageBytes) {
		oldest, first := "", true
		for p, e := range m.imageCache {
			if first || e.used < m.imageCache[oldest].used {
				oldest, first = p, false
			}
		}
		total -= m.imageCache[oldest].bytes
		delete(m.imageCache, oldest)
	}
}

// previewPicture returns the picture the lightbox shows of the image at
// path, no larger than previewMaxSide, decoded again once the file
// changes. Only the open lightbox's picture is kept.
func (m *Model) previewPicture(path string) (ui.ImageSource, float32, float32, bool) {
	info, err := os.Stat(path)
	if pic := m.imagePreview.pic; err == nil && pic.mod != (time.Time{}) && pic.current(info) {
		return pic.result()
	}
	m.imagePreview.pic = loadImage(path, info, err, previewMaxSide)
	return m.imagePreview.pic.result()
}

// loadImage decodes the image file at path, which info and statErr
// describe, to a picture no larger than maxSide on either side.
func loadImage(path string, info os.FileInfo, statErr error, maxSide int) cachedImgEntry {
	if statErr != nil || info.IsDir() || info.Size() == 0 || info.Size() > maxPreviewImageBytes {
		return cachedImgEntry{failed: true}
	}
	failed := cachedImgEntry{failed: true, mod: info.ModTime(), size: info.Size()}
	data, err := os.ReadFile(path)
	if err != nil {
		return failed
	}
	entry := failed
	entry.failed = false
	bmp, err := ui.DecodeBitmapScaled(data, maxSide)
	if err != nil {
		// Not a bitmap: an SVG, drawn at any size from its few bytes.
		src, err := ui.DecodeImage(data)
		if err != nil || src == nil {
			return failed
		}
		entry.src = src
		entry.w, entry.h = ui.ImageSize(src)
		entry.bytes = int64(len(data))
		return entry
	}
	bw, bh := bmp.Size()
	entry.src, entry.bytes = bmp, int64(bw)*int64(bh)*4
	entry.w, entry.h = float32(bw), float32(bh)
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
		w, h := cfg.Width, cfg.Height
		// A photo turned upright by its EXIF orientation swaps its sides.
		if bw != bh && (bw > bh) != (w > h) {
			w, h = h, w
		}
		entry.w, entry.h = float32(w), float32(h)
	}
	return entry
}
