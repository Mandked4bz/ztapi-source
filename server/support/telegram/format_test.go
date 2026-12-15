package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSupportMarkupAndPlainFallback(t *testing.T) {
	input := "**接入** " + "`<>&`" + " [文档](https://ztapi.vip/docs?a=1&b=2) <i> [假站](https://ztapi.vip.attacker.invalid/) [用户信息](https://ztapi.vip@attacker.invalid/)"
	rich, plain := renderSupportMarkup(input)
	require.Contains(t, rich, "<b>接入</b> <code>&lt;&gt;&amp;</code>")
	require.Contains(t, rich, `<a href="https://ztapi.vip/docs?a=1&amp;b=2">文档</a>`)
	require.Contains(t, rich, "&lt;i&gt;")
	require.NotContains(t, rich, `href="https://ztapi.vip.attacker`)
	require.NotContains(t, rich, `href="https://ztapi.vip@`)
	require.NotContains(t, plain, "**")
	attempts := 0
	client, err := NewClient(testToken, &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		attempts++
		var payload map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		if attempts == 1 {
			require.Equal(t, rich, payload["text"])
			require.Equal(t, "HTML", payload["parse_mode"])
			return testResponse(400, `{"ok":false,"error_code":400}`), nil
		}
		require.Equal(t, plain, payload["text"])
		require.NotContains(t, payload, "parse_mode")
		require.Equal(t, float64(42), payload["chat_id"])
		return testResponse(200, `{"ok":true,"result":{"message_id":9}}`), nil
	})})
	require.NoError(t, err)
	id, err := client.send(context.Background(), 42, 0, 0, input)
	require.NoError(t, err)
	require.Equal(t, 9, id)
	require.Equal(t, 2, attempts)
}

func TestSupportMarkupAmbiguousTransportDoesNotRetry(t *testing.T) {
	attempts := 0
	client, err := NewClient(testToken, &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		attempts++
		return nil, context.DeadlineExceeded
	})})
	require.NoError(t, err)
	_, err = client.send(context.Background(), 42, 0, 0, "**fixture**")
	require.Error(t, err)
	require.Equal(t, 1, attempts)
}
