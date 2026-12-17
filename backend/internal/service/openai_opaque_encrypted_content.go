package service

import (
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
)

// isOpenAIOpaqueEncryptedContentRejection reports whether a 400 is an
// encrypted_content rejection this gateway can heal by dropping the密文, from
// an upstream that does not name the field.
//
// 华胜 / api.x9claw.com 这类兼容上游对不可用的 encrypted_content 只回
// {"error":{"type":"invalid_request_error","code":"400001","message":"The request
// is invalid: the request was rejected by an internal MaaS component. ..."}}，
// 既没有 OpenAI 官方的 invalid_encrypted_content code，也没有 error.param。
// 上游不指名，判定只能靠两点：报错形态是这一族（source=client 的 MaaS 拒绝），
// 且当前请求体里确实带了 encrypted_content —— 没有密文就说明这个 400 不是
// 密文引起的，原样上抛。
//
// 官方 invalid_encrypted_content / thinking_signature_invalid 由 Forward 里
// 既有分支先行处理，这里显式排除，避免同一错误被两条规则重复认领。
func isOpenAIOpaqueEncryptedContentRejection(statusCode int, body, responseBody []byte) bool {
	if statusCode != http.StatusBadRequest || len(body) == 0 || len(responseBody) == 0 {
		return false
	}
	if !isOpenAIOpaqueMaaSRejection(responseBody) {
		return false
	}
	return openAIRequestBodyCarriesEncryptedReasoning(body)
}

// isOpenAIOpaqueMaaSRejection 判定错误体是否属于「上游不指名」的 MaaS 拒绝族。
// 只认 message 原文，不认 code：code=400001 是该校验错误的编号，不是字段名，
// 按它匹配等于把任何 400001 都当成密文问题。
func isOpenAIOpaqueMaaSRejection(responseBody []byte) bool {
	message := strings.ToLower(strings.TrimSpace(extractUpstreamErrorMessage(responseBody)))
	if message == "" || !strings.Contains(message, "rejected by an internal maas component") {
		return false
	}
	// 上游一旦指名了密文字段，就走既有精确分支。
	code := strings.ToLower(strings.TrimSpace(extractUpstreamErrorCode(responseBody)))
	if code == "invalid_encrypted_content" || code == "thinking_signature_invalid" {
		return false
	}
	return true
}

// openAIRequestBodyCarriesEncryptedReasoning 报告请求体 input 中是否存在带
// encrypted_content 的 reasoning 项（即 trimOpenAIEncryptedReasoningItems 能
// 改动的那类项）。没有它，重试就是一次无谓的重放。
func openAIRequestBodyCarriesEncryptedReasoning(body []byte) bool {
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return false
	}
	found := false
	input.ForEach(func(_, item gjson.Result) bool {
		if strings.TrimSpace(item.Get("type").String()) != "reasoning" {
			return true
		}
		if item.Get("encrypted_content").Type == gjson.String {
			found = true
			return false
		}
		return true
	})
	return found
}
