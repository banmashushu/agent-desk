package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"testing"

	"agent-desk/internal/jsonrpc"
)

func TestProviderQuotaErrorsRequireAProviderQuotaSignal(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{fmt.Errorf("codex: turn/start: %w", &jsonrpc.Error{Code: 429, Message: "try later"}), true},
		{fmt.Errorf("acp: %w", &jsonrpc.Error{Code: -32603, Message: "HTTP 429: quota exceeded"}), true},
		{errors.New("response status: 429"), true},
		{errors.New("usage limit reached"), true},
		{errors.New("RESOURCE_EXHAUSTED"), true},
		{errors.New("rate_limit_exceeded"), true},
		{errors.New("rateLimitExceeded"), true},
		{errors.New("loop limit reached"), false},
		{errors.New("unexpected EOF for request 429"), false},
		{errors.New("invalid input\nrequest body: report HTTP 429 Too Many Requests"), false},
		{errors.New("invalid model model-1429"), false},
		{&fs.PathError{Op: "open", Path: "quota_exceeded.cfg", Err: fs.ErrNotExist}, false},
		{errors.New("HTTP 403: cannot change the rate limit"), false},
		{&jsonrpc.Error{Code: 403, Message: "rate_limit_exceeded"}, false},
		{fmt.Errorf("%w: rate_limit_exceeded", ErrPermissionUnsupported), false},
		{fmt.Errorf("%w: loading quota_exceeded.cfg", fs.ErrPermission), false},
	} {
		if got := IsProviderQuotaError(tc.err); got != tc.want {
			t.Errorf("IsProviderQuotaError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}
