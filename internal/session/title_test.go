package session

import "testing"

func TestInitialTitleHandlesURLsAndLongPrompts(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "bare jira url extracts ticket key",
			input: "https://chowbus.atlassian.net/browse/POS-60536",
			want:  "POS-60536",
		},
		{
			name:  "jira url with follow-up line combines ticket and ask",
			input: "https://chowbus.atlassian.net/browse/POS-60536\n排查工单小费同步失败原因",
			want:  "POS-60536 排查工单小费同步失败原因",
		},
		{
			name:  "url inline with description strips raw url",
			input: "帮我看看 https://chowbus.atlassian.net/browse/BBA-128 为什么超时",
			want:  "BBA-128 帮我看看 为什么超时",
		},
		{
			name:  "non-ticket url uses compact host and tail",
			input: "https://gendo.chowbus.com/#/workorder/98765",
			want:  "gendo · workorder/98765",
		},
		{
			name:  "short Chinese prompt kept intact",
			input: "排查工单 60536 小费失败",
			want:  "排查工单 60536 小费失败",
		},
		{
			name:  "long prompt trimmed cleanly under 36 runes",
			input: "请帮我重构设置页双栏布局并修复右侧滚动容器在大量归档会话时撑破顶栏搜索框的问题",
			want:  "请帮我重构设置页双栏布局并修复右侧滚动容器在大量归档会话时撑破顶栏搜索框…",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := InitialTitle(tc.input); got != tc.want {
				t.Fatalf("InitialTitle(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}
