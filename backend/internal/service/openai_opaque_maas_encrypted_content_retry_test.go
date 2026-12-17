package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// 华胜（api.x9claw.com）这类兼容上游对不可用的 encrypted_content 只回
// 400 error.code=400001 + "rejected by an internal MaaS component"，不带
// OpenAI 官方的 invalid_encrypted_content 码，也不带 error.param。原先
// 的 invalid_encrypted_content 重试识别不到它，整个账号池原样重放跨上游
// 带过来的密文，把一次可自愈的请求变成一串 400。
func TestOpenAIGatewayServiceRetriesOpaqueMaaSRejectionAfterDroppingEncryptedReasoning(t *testing.T) {
	body := []byte(`{"model":"deepseek-flash-latest","stream":false,"input":[` +
		`{"type":"message","role":"user","content":"one"},` +
		`{"type":"reasoning","id":"rs_from_aliyun","summary":[{"type":"summary_text","text":"keep"}],"encrypted_content":"4174fc97-0d51-431d-96f1-2ca9bbbbf956-0"}` +
		`]}`)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		newOpenAIRejectedFieldTestResponse(http.StatusBadRequest,
			`{"error":{"type":"invalid_request_error","code":"400001","message":"The request is invalid: the request was rejected by an internal MaaS component. Please check the request body, required fields, and request format.","source":"client"}}`),
		newOpenAIRejectedFieldTestResponse(http.StatusOK,
			`{"output":[],"usage":{"input_tokens":1,"output_tokens":1,"input_tokens_details":{"cached_tokens":0}}}`),
	}}

	result, err := newOpenAIRejectedFieldTestService(upstream).Forward(
		context.Background(),
		newOpenAIRejectedFieldTestContext(body),
		newOpenAIRejectedFieldTestAccount(),
		body,
	)

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Len(t, upstream.bodies, 2, "the opaque 400 must be retried on the same account")
	require.False(t, gjson.GetBytes(upstream.bodies[1], "input.1.encrypted_content").Exists(),
		"the unusable encrypted_content must be gone before the retry")
	require.Equal(t, "keep", gjson.GetBytes(upstream.bodies[1], "input.1.summary.0.text").String(),
		"portable reasoning fields must survive the drop")
}

// 400 但请求体里根本没有 encrypted_content 时必须原样上抛，不能把一次真实
// 的请求错误伪装成可重试。
func TestIsOpenAIOpaqueEncryptedContentRejectionRequiresEncryptedReasoningItems(t *testing.T) {
	responseBody := []byte(`{"error":{"type":"invalid_request_error","code":"400001","message":"The request is invalid: the request was rejected by an internal MaaS component. Please check the request body, required fields, and request format.","source":"client"}}`)

	withEncrypted := []byte(`{"input":[{"type":"reasoning","encrypted_content":"4174fc97-0d51-431d-96f1-2ca9bbbbf956-0"}]}`)
	require.True(t, isOpenAIOpaqueEncryptedContentRejection(http.StatusBadRequest, withEncrypted, responseBody))

	withoutEncrypted := []byte(`{"input":[{"type":"reasoning","summary":[{"type":"summary_text","text":"keep"}]}]}`)
	require.False(t, isOpenAIOpaqueEncryptedContentRejection(http.StatusBadRequest, withoutEncrypted, responseBody),
		"no encrypted_content in the request means this 400 is not ours to fix")

	// 官方那句 invalid_encrypted_content 由既有分支处理，这里不重复认领。
	official := []byte(`{"input":[{"type":"reasoning","encrypted_content":"abc"}]}`)
	officialError := []byte(`{"error":{"code":"invalid_encrypted_content","message":"The encrypted content could not be verified."}}`)
	require.False(t, isOpenAIOpaqueEncryptedContentRejection(http.StatusBadRequest, official, officialError))
}
