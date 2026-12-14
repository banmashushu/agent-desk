//go:build !unix

package codex

import (
	"log/slog"
	"time"
)

func findCodexHelperChildren(int) []helperProc { return nil }

func isCodexComputerUseRunning() bool { return false }

func terminateCodexHelpers(int, []helperProc, time.Duration, *slog.Logger) {}
