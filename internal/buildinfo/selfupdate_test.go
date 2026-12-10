package buildinfo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
)

func TestDownloadAndApplyUpdateRefusesEmptyChecksumURL(t *testing.T) {
	calls := fakeGitHubAll(t, func(r *http.Request) (int, string, http.Header) {
		t.Errorf("unexpected HTTP request when ChecksumURL is empty: %s", r.URL)
		return http.StatusOK, "", nil
	})

	for _, csURL := range []string{"", "   "} {
		relaunch, err := DownloadAndApplyUpdate(context.Background(), UpdateResult{
			AssetName:   "agent-desk-0.9.0-darwin-arm64.zip",
			AssetURL:    "https://github.com/banmashushu/agent-desk/releases/download/v0.9.0/agent-desk-0.9.0-darwin-arm64.zip",
			ChecksumURL: csURL,
		}, nil)
		if err == nil {
			t.Fatalf("DownloadAndApplyUpdate with ChecksumURL=%q succeeded, want error", csURL)
		}
		if relaunch {
			t.Fatalf("relaunch = true on error")
		}
		if !strings.Contains(strings.ToLower(err.Error()), "checksum") && !strings.Contains(err.Error(), "SHA256SUMS") {
			t.Fatalf("error %q should mention missing checksum", err)
		}
	}
	if len(*calls) != 0 {
		t.Fatalf("expected 0 HTTP calls when ChecksumURL is missing, got %v", *calls)
	}
}

func TestVerifyChecksumFailClosed(t *testing.T) {
	payload := []byte("fake release archive payload")
	sum := sha256.Sum256(payload)
	goodHex := hex.EncodeToString(sum[:])
	badHex := strings.Repeat("0", 64)
	if badHex == goodHex {
		badHex = strings.Repeat("1", 64)
	}

	const sumsURL = "https://github.com/banmashushu/agent-desk/releases/download/v0.9.0/SHA256SUMS.txt"
	const asset = "agent-desk-0.9.0-darwin-arm64.zip"

	t.Run("matching checksum passes", func(t *testing.T) {
		fakeGitHubAll(t, func(r *http.Request) (int, string, http.Header) {
			return http.StatusOK, strings.ToUpper(goodHex) + "  " + asset + "\n", nil
		})
		if err := verifyChecksum(context.Background(), sumsURL, asset, goodHex); err != nil {
			t.Fatalf("verifyChecksum failed for matching digest: %v", err)
		}
	})

	t.Run("missing asset in SHA256SUMS fails closed", func(t *testing.T) {
		fakeGitHubAll(t, func(r *http.Request) (int, string, http.Header) {
			return http.StatusOK, goodHex + "  agent-desk-0.9.0-linux-amd64.tar.gz\n", nil
		})
		err := verifyChecksum(context.Background(), sumsURL, asset, goodHex)
		if err == nil {
			t.Fatalf("verifyChecksum succeeded when asset was missing from SHA256SUMS.txt")
		}
	})

	t.Run("empty SHA256SUMS fails closed", func(t *testing.T) {
		fakeGitHubAll(t, func(r *http.Request) (int, string, http.Header) {
			return http.StatusOK, "\n", nil
		})
		if err := verifyChecksum(context.Background(), sumsURL, asset, goodHex); err == nil {
			t.Fatalf("verifyChecksum succeeded on empty SHA256SUMS.txt")
		}
	})

	t.Run("mismatched SHA256 fails", func(t *testing.T) {
		fakeGitHubAll(t, func(r *http.Request) (int, string, http.Header) {
			return http.StatusOK, badHex + "  " + asset + "\n", nil
		})
		err := verifyChecksum(context.Background(), sumsURL, asset, goodHex)
		if err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
			t.Fatalf("expected SHA256 mismatch error, got %v", err)
		}
	})

	t.Run("non-hex checksum entry fails closed", func(t *testing.T) {
		nonHex := strings.Repeat("z", 64)
		fakeGitHubAll(t, func(r *http.Request) (int, string, http.Header) {
			return http.StatusOK, nonHex + "  " + asset + "\n", nil
		})
		if err := verifyChecksum(context.Background(), sumsURL, asset, nonHex); err == nil {
			t.Fatalf("verifyChecksum accepted non-hex checksum")
		}
	})

	t.Run("HTTP error fails closed", func(t *testing.T) {
		fakeGitHubAll(t, func(r *http.Request) (int, string, http.Header) {
			return http.StatusNotFound, "not found", nil
		})
		if err := verifyChecksum(context.Background(), sumsURL, asset, goodHex); err == nil {
			t.Fatalf("verifyChecksum succeeded on HTTP 404")
		}
	})
}

func TestParseChecksumFor(t *testing.T) {
	validHash := strings.Repeat("a", 64)
	sums := validHash + "  *dist/agent-desk-0.9.0-darwin-arm64.zip\n" +
		strings.Repeat("g", 64) + "  bad-hex.zip\n" +
		"short  short.zip\n"

	got, ok := parseChecksumFor(sums, "agent-desk-0.9.0-darwin-arm64.zip")
	if !ok || got != validHash {
		t.Fatalf("parseChecksumFor valid = (%q, %v), want (%q, true)", got, ok, validHash)
	}
	if _, ok := parseChecksumFor(sums, "bad-hex.zip"); ok {
		t.Fatal("parseChecksumFor accepted non-hex digest")
	}
	if _, ok := parseChecksumFor(sums, "short.zip"); ok {
		t.Fatal("parseChecksumFor accepted short digest")
	}
	if _, ok := parseChecksumFor(sums, "missing.zip"); ok {
		t.Fatal("parseChecksumFor matched absent asset")
	}
}
