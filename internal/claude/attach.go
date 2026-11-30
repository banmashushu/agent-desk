package claude

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"

	"agent-desk/internal/agent"
)

// maxImageBytes caps an image Claude sees as an image, so its base64 stays
// within the API's 5 MB; a bigger one goes as a file Claude reads itself.
const maxImageBytes = 5 << 20 * 3 / 4

// userContent is a message as Claude takes it: plain text, or with
// images, their blocks before a text block that lists the other files.
// A file named as an image that is none, by its bytes, goes as a file.
func userContent(text string, files []string) (any, error) {
	candidates, others := agent.SplitImages(files, maxImageBytes)
	blocks := make([]map[string]any, 0, len(candidates)+1)
	for _, p := range candidates {
		b, ok, err := imageBlock(p)
		if err != nil {
			return nil, err
		}
		if !ok {
			others = append(others, p)
			continue
		}
		blocks = append(blocks, b)
	}
	text = agent.WithFiles(text, others)
	if len(blocks) == 0 {
		return text, nil
	}
	if text != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": text})
	}
	return blocks, nil
}

// imageBlock reads an image into a content block, typed by its bytes; ok
// is false for a file that is no image Claude takes. It reads no more than
// the cap, so a file that grew since it was looked at fails instead.
func imageBlock(path string) (block map[string]any, ok bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, fmt.Errorf("claude: open an attached image: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxImageBytes+1))
	if err != nil {
		return nil, false, fmt.Errorf("claude: read an attached image: %w", err)
	}
	if len(data) > maxImageBytes {
		return nil, false, fmt.Errorf("claude: an attached image is over %d bytes", maxImageBytes)
	}
	media := http.DetectContentType(data)
	if !imageTypes[media] {
		return nil, false, nil
	}
	return map[string]any{"type": "image", "source": map[string]any{
		"type": "base64", "media_type": media, "data": base64.StdEncoding.EncodeToString(data),
	}}, true, nil
}

// imageTypes are the types of image Claude takes.
var imageTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}
