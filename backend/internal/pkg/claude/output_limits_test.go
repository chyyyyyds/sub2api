package claude

import "testing"

func TestMaxOutputTokens(t *testing.T) {
	for _, tc := range []struct {
		model string
		want  int
	}{
		{"claude-opus-5-5", 128000},
		{"claude-fable-5-2", 128000},
		{"claude-sonnet-4-6", 128000},
		{"claude-haiku-4-5-20251001", 64000},
		{"anthropic/claude-opus-5.5", 128000},
		{"models/claude-fable-5.2", 128000},
		{"global.anthropic.claude-opus-5-5-v1:0", 128000},
		{"us.anthropic.claude-opus-4-5-20251101-v1:0", 64000},
		{"claude-sonnet-5-5-thinking", 128000},
		{"claude-opus-5-6", 0},
		{"claude-fable-5-3", 0},
		{"claude-opus-5-5-custom", 0},
		{"deepseek-v4-pro", 0},
		{"my-alias", 0},
	} {
		t.Run(tc.model, func(t *testing.T) {
			if got := MaxOutputTokens(tc.model); got != tc.want {
				t.Fatalf("MaxOutputTokens(%q) = %d, want %d", tc.model, got, tc.want)
			}
		})
	}
}
