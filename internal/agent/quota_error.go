package agent

import (
	"errors"
	"io/fs"
	"regexp"
	"strings"

	"agent-desk/internal/jsonrpc"
)

// ErrProviderQuota is safe to record when a transport error includes request details.
var ErrProviderQuota = errors.New("provider quota exceeded")

var (
	providerStatus  = regexp.MustCompile(`(?i)\b(?:http(?:/[0-9.]+)?(?: status(?: code)?)?|status(?: code)?|jsonrpc error)[ :=\t]+([1-5][0-9]{2})\b`)
	quotaSeparators = strings.NewReplacer("_", " ", "-", " ")
)

// IsProviderQuotaError classifies a failure to start or send to a provider.
// A structured status takes precedence over the peer's free-form message.
func IsProviderQuotaError(err error) bool {
	if err == nil || errors.Is(err, ErrPermissionUnsupported) || errors.Is(err, fs.ErrPermission) {
		return false
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return false
	}
	var peer *jsonrpc.Error
	if errors.As(err, &peer) {
		if peer.Code >= 400 && peer.Code < 600 {
			return peer.Code == 429
		}
		switch peer.Code {
		case jsonrpc.CodeParseError, jsonrpc.CodeInvalidRequest, jsonrpc.CodeInvalidParams, jsonrpc.CodeMethodNotFound:
			return false
		}
		return IsProviderQuotaErrorText(peer.Message)
	}
	return IsProviderQuotaErrorText(err.Error())
}

// IsProviderQuotaErrorText recognizes provider quota codes and messages. A
// request number, filename or an unrelated limit does not identify a refusal.
func IsProviderQuotaErrorText(msg string) bool {
	// Transport errors can trail their summary with the request or tool output.
	// Inspect only a bounded first line, before any such embedded content.
	if len(msg) > 2048 {
		msg = msg[:2048]
	}
	line, _, _ := strings.Cut(strings.TrimSpace(msg), "\n")
	s := strings.ToLower(line)
	if strings.Contains(s, ErrPermissionUnsupported.Error()) || strings.Contains(s, "permission denied") || strings.Contains(s, "forbidden") || strings.Contains(s, "unauthorized") {
		return false
	}
	if status := providerStatus.FindStringSubmatch(s); status != nil {
		return status[1] == "429"
	}
	if s == "429" || strings.HasPrefix(s, "429:") || strings.HasPrefix(s, "429 ") {
		return true
	}
	s = quotaSeparators.Replace(s)
	if s == "rate limit" || s == "usage limit" {
		return true
	}
	for _, marker := range []string{
		"rate limit exceeded", "rate limit reached", "rate limit error", "rate limited", "ratelimitexceeded", "too many requests",
		"quota exceeded", "quota exhausted", "insufficient quota", "resource exhausted", "overloaded error",
		"usage limit reached", "usage limit exceeded", "usagelimitexceeded", "hit your usage limit", "reached your usage limit",
		"credit balance is too low", "insufficient credit balance",
	} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}
