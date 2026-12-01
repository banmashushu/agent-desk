package view

import (
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// detectCodexPet looks for an installed Codex Desktop pet under ~/.codex/pets/
// (e.g. ~/.codex/pets/ikun/pet.json + spritesheet.webp).
func detectCodexPet(home string) (displayName, spritesheetPath string, ok bool) {
	if home == "" {
		return "", "", false
	}
	petsRoot := filepath.Join(home, ".codex", "pets")
	entries, err := os.ReadDir(petsRoot)
	if err != nil {
		return "", "", false
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(petsRoot, e.Name())
		name := e.Name()
		sheet := filepath.Join(dir, "spritesheet.webp")
		if raw, err := os.ReadFile(filepath.Join(dir, "pet.json")); err == nil {
			var meta struct {
				DisplayName     string `json:"displayName"`
				SpritesheetPath string `json:"spritesheetPath"`
			}
			if json.Unmarshal(raw, &meta) == nil {
				if strings.TrimSpace(meta.DisplayName) != "" {
					name = strings.TrimSpace(meta.DisplayName)
				}
				if strings.TrimSpace(meta.SpritesheetPath) != "" {
					cand := meta.SpritesheetPath
					if !filepath.IsAbs(cand) {
						cand = filepath.Join(dir, cand)
					}
					sheet = cand
				}
			}
		}
		if info, err := os.Stat(sheet); err == nil && info.Mode().IsRegular() {
			return name, sheet, true
		}
	}
	return "", "", false
}

// importCodexPetAvatar converts a Codex pet spritesheet into a cropped square
// avatar PNG saved under ~/.agent-desk/companion-avatar.png.
func importCodexPetAvatar(home, spritesheetPath string) (string, error) {
	if home == "" || spritesheetPath == "" {
		return "", fmt.Errorf("missing home or spritesheet path")
	}
	tmpFile, err := os.CreateTemp("", "agent-desk-pet-*.png")
	if err != nil {
		return "", err
	}
	tmpPNG := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(tmpPNG)

	if strings.HasSuffix(strings.ToLower(spritesheetPath), ".png") {
		raw, err := os.ReadFile(spritesheetPath)
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(tmpPNG, raw, 0o600); err != nil {
			return "", err
		}
	} else {
		cmd := exec.Command("sips", "-s", "format", "png", spritesheetPath, "--out", tmpPNG)
		if out, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("convert spritesheet: %w (%s)", err, strings.TrimSpace(string(out)))
		}
	}

	f, err := os.Open(tmpPNG)
	if err != nil {
		return "", err
	}
	defer f.Close()
	src, err := png.Decode(f)
	if err != nil {
		return "", err
	}
	crop := extractFirstSpriteFrame(src)

	outDir := filepath.Join(home, ".agent-desk")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	outPath := filepath.Join(outDir, "companion-avatar.png")
	outF, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	if err := png.Encode(outF, crop); err != nil {
		_ = outF.Close()
		return "", err
	}
	if err := outF.Close(); err != nil {
		return "", err
	}
	return outPath, nil
}

// extractFirstSpriteFrame locates the first contiguous non-transparent sprite
// in the top-left of a spritesheet and centers it in a square RGBA image.
func extractFirstSpriteFrame(src image.Image) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	// Find first contiguous non-transparent row band.
	rowStart, rowEnd := -1, h
	for y := 0; y < h; y++ {
		hasOpaque := false
		for x := 0; x < w; x++ {
			_, _, _, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			if a > 0x1000 {
				hasOpaque = true
				break
			}
		}
		if hasOpaque {
			if rowStart < 0 {
				rowStart = y
			}
		} else if rowStart >= 0 && y-rowStart >= 16 {
			rowEnd = y
			break
		}
	}
	if rowStart < 0 {
		rowStart, rowEnd = 0, min(h, 256)
	}
	// Within that first row band, find the first contiguous non-transparent column band.
	colStart, colEnd := -1, w
	for x := 0; x < w; x++ {
		hasOpaque := false
		for y := rowStart; y < rowEnd; y++ {
			_, _, _, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			if a > 0x1000 {
				hasOpaque = true
				break
			}
		}
		if hasOpaque {
			if colStart < 0 {
				colStart = x
			}
		} else if colStart >= 0 && x-colStart >= 16 {
			colEnd = x
			break
		}
	}
	if colStart < 0 {
		colStart, colEnd = 0, min(w, 256)
	}

	fw, fh := colEnd-colStart, rowEnd-rowStart
	pad := max(fw, fh) / 12
	side := max(fw, fh) + pad*2
	if side <= 0 {
		side = 128
	}
	dst := image.NewRGBA(image.Rect(0, 0, side, side))
	offX := (side - fw) / 2
	offY := (side - fh) / 2
	draw.Draw(dst, image.Rect(offX, offY, offX+fw, offY+fh), src, image.Pt(b.Min.X+colStart, b.Min.Y+rowStart), draw.Src)
	return dst
}
