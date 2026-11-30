package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// FileSender is a Session that takes files the user attached to a
// message: images the agent sees, and other files it reads itself.
type FileSender interface {
	SendFiles(ctx context.Context, text string, files []string) error
}

// imageTypes are the media types of the files agents take as images.
var imageTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp",
}

// ImageType is the media type of an image file an agent can see, "" for
// any other file.
func ImageType(path string) string {
	return imageTypes[strings.ToLower(filepath.Ext(path))]
}

// SplitImages parts attached files into the images an agent sees, regular
// image files of at most maxBytes (0 for any size), and the others, which
// it reads itself; both keep their order.
func SplitImages(files []string, maxBytes int64) (images, others []string) {
	for _, f := range files {
		if isImage(f, maxBytes) {
			images = append(images, f)
		} else {
			others = append(others, f)
		}
	}
	return images, others
}

func isImage(path string, maxBytes int64) bool {
	if ImageType(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && (maxBytes <= 0 || info.Size() <= maxBytes)
}

// WithFiles is text followed by the files the agent reads itself.
func WithFiles(text string, files []string) string {
	if len(files) == 0 {
		return text
	}
	var b strings.Builder
	b.WriteString(text)
	if text != "" {
		b.WriteString("\n\n")
	}
	b.WriteString("Attached files:")
	for _, f := range files {
		b.WriteString("\n- ")
		b.WriteString(f)
	}
	return b.String()
}
