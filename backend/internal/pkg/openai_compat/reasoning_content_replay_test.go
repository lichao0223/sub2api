package openai_compat

import "testing"

func TestNormalizeReasoningContentReplay(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want ReasoningContentReplayMode
	}{
		{"empty", "", ReasoningContentReplayStrip},
		{"strip", "strip", ReasoningContentReplayStrip},
		{"preserve", "preserve", ReasoningContentReplayPreserve},
		{"preserve with spaces and case", "  Preserve ", ReasoningContentReplayPreserve},
		{"invalid", "keep", ReasoningContentReplayStrip},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NormalizeReasoningContentReplay(tt.in); got != tt.want {
				t.Fatalf("NormalizeReasoningContentReplay(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestShouldStripReasoningContentReplay(t *testing.T) {
	tests := []struct {
		name  string
		extra map[string]any
		want  bool
	}{
		{"nil extra", nil, true},
		{"empty extra", map[string]any{}, true},
		{"key missing", map[string]any{"other": "value"}, true},
		{"strip", map[string]any{ExtraKeyReasoningContentReplay: string(ReasoningContentReplayStrip)}, true},
		{"preserve", map[string]any{ExtraKeyReasoningContentReplay: string(ReasoningContentReplayPreserve)}, false},
		{"invalid value", map[string]any{ExtraKeyReasoningContentReplay: "keep"}, true},
		{"wrong type", map[string]any{ExtraKeyReasoningContentReplay: true}, true},
		{"nil value", map[string]any{ExtraKeyReasoningContentReplay: nil}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ShouldStripReasoningContentReplay(tt.extra); got != tt.want {
				t.Fatalf("ShouldStripReasoningContentReplay(%v) = %v, want %v", tt.extra, got, tt.want)
			}
		})
	}
}
