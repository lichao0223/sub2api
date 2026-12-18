package openai_compat

import "strings"

// ReasoningContentReplayMode 描述账号级「回放历史时如何处理 reasoning.content」策略。
type ReasoningContentReplayMode string

const (
	// ReasoningContentReplayStrip 是存量行为：转发 /v1/responses 前删掉
	// input[] 中 type=reasoning 项的 content 数组（OpenAI 官方回放只接受空数组）。
	ReasoningContentReplayStrip ReasoningContentReplayMode = "strip"

	// ReasoningContentReplayPreserve 保留 reasoning.content 原样回传，
	// 供需要回放可见思维链的兼容 / 中转上游使用。
	ReasoningContentReplayPreserve ReasoningContentReplayMode = "preserve"
)

// ExtraKeyReasoningContentReplay 是 accounts.extra JSON 中存储该策略的键名。
// 值类型为 string：strip=删除 reasoning.content（默认），preserve=原样保留。
const ExtraKeyReasoningContentReplay = "openai_reasoning_content_replay"

// NormalizeReasoningContentReplay 归一化账号级 reasoning.content 回放策略。
// 缺失或非法值一律按 strip 处理，保持存量账号行为不变。
func NormalizeReasoningContentReplay(mode string) ReasoningContentReplayMode {
	if ReasoningContentReplayMode(strings.ToLower(strings.TrimSpace(mode))) == ReasoningContentReplayPreserve {
		return ReasoningContentReplayPreserve
	}
	return ReasoningContentReplayStrip
}

// ShouldStripReasoningContentReplay 读取账号 extra 中的策略，判断回放历史时
// 是否仍要删除 reasoning.content。只在显式配置 preserve 时返回 false；
// extra 缺失、类型不对或取值非法时返回 true（保持存量行为）。
func ShouldStripReasoningContentReplay(extra map[string]any) bool {
	if extra == nil {
		return true
	}
	raw, ok := extra[ExtraKeyReasoningContentReplay].(string)
	if !ok {
		return true
	}
	return NormalizeReasoningContentReplay(raw) != ReasoningContentReplayPreserve
}
