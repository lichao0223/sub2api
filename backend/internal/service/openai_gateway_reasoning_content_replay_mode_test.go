package service

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// 账号级 openai_reasoning_content_replay 配置：默认 strip 保持存量行为，
// 显式 preserve 时回放历史中的 reasoning.content 原样保留。
func TestNormalizeOpenAIResponsesCompatibilityBody_ReasoningContentReplayMode(t *testing.T) {
	body := []byte(`{"model":"gpt-5.6-sol","input":[` +
		`{"type":"message","role":"user","content":"one"},` +
		`{"type":"reasoning","summary":[{"type":"summary_text","text":"portable"}],"content":[{"type":"reasoning_text","text":"visible reasoning"}]},` +
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}` +
		`]}`)

	t.Run("default strips reasoning content", func(t *testing.T) {
		account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
		normalized, changed, err := normalizeOpenAIResponsesCompatibilityBodyWithOptions(body, account, openAIResponsesCompatibilityOptions{})
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, gjson.GetBytes(normalized, "input.1.content").Exists())
		require.Equal(t, "portable", gjson.GetBytes(normalized, "input.1.summary.0.text").String())
	})

	t.Run("preserve keeps reasoning content", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Extra: map[string]any{
				openai_compat.ExtraKeyReasoningContentReplay: string(openai_compat.ReasoningContentReplayPreserve),
			},
		}
		normalized, _, err := normalizeOpenAIResponsesCompatibilityBodyWithOptions(body, account, openAIResponsesCompatibilityOptions{})
		require.NoError(t, err)
		require.Equal(t, "visible reasoning", gjson.GetBytes(normalized, "input.1.content.0.text").String())
		require.Equal(t, "portable", gjson.GetBytes(normalized, "input.1.summary.0.text").String())
	})
}
