package controller

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWorkbenchProvisionalStreamWithholdsSettlementTerminal(t *testing.T) {
	for _, tc := range []struct{ delta, terminal string }{
		{"content_block_delta", "message_stop"},
		{"response.output_text.delta", "response.completed"},
	} {
		t.Run(tc.terminal, func(t *testing.T) {
			r := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(r)
			s := newWorkbenchProvisionalStream(c.Writer, context.Background(), "test-hold", tc.terminal)
			require.NoError(t, s.consume([]byte(": ping\n\n")))
			require.False(t, r.Flushed)
			delta := "event: " + tc.delta + "\r\ndata: {\"type\":\"" + tc.delta + "\",\"delta\":\"partial\"}\r\n\r\n"
			for i := range delta {
				require.NoError(t, s.consume([]byte(delta[i:i+1])))
			}
			require.True(t, r.Flushed)
			require.Equal(t, "no", r.Result().Header.Get("X-Accel-Buffering"))
			require.Equal(t, "test-hold", r.Result().Header.Get("X-ZTAPI-Budget-Hold"))
			require.Contains(t, r.Body.String(), "partial")
			terminal := "event: " + tc.terminal + "\ndata: {\"type\":\"" + tc.terminal + "\"}\n\n"
			require.NoError(t, s.consume([]byte(terminal)))
			require.NotContains(t, r.Body.String(), tc.terminal)
			called := 0
			require.True(t, s.finish(func() bool { called++; return true }))
			require.Equal(t, 1, called)
			require.True(t, s.started)
			require.Contains(t, r.Body.String(), terminal)
			require.False(t, s.finish(func() bool { t.Fatal("must not finalize twice"); return true }))
		})
	}
}

func TestWorkbenchProvisionalStreamStopsBoundedResponse(t *testing.T) {
	r := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(r)
	s := newWorkbenchProvisionalStream(c.Writer, context.Background(), "test-hold", "message_stop")
	require.NoError(t, s.consume([]byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\"}\n\n")))
	require.ErrorIs(t, s.consume(bytes.Repeat([]byte{'a'}, workbenchResponseLimit)), errWorkbenchStream)
	require.False(t, s.finish(func() bool { t.Fatal("must not confirm oversized stream"); return true }))
	require.NotContains(t, r.Body.String(), "message_stop")
}

func TestWorkbenchSSETruncationWaitsForSettlement(t *testing.T) {
	const frame = "event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"response\":{\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"max_output_tokens\"},\"usage\":{\"input_tokens\":4,\"output_tokens\":2,\"total_tokens\":6}}}\n\n"
	for _, paid := range []bool{false, true} {
		r := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(r)
		s := newWorkbenchResumableStream(c.Writer, context.Background(), nil, "test-hold", "response.completed", "")
		require.NoError(t, s.consume([]byte(frame)))
		require.NotContains(t, r.Body.String(), "response.incomplete")
		result := s.finish(func() bool { return paid }, false)
		require.Equal(t, paid, result.verified)
		require.Equal(t, paid, result.written)
		require.Equal(t, paid, bytes.Contains(r.Body.Bytes(), []byte("response.incomplete")))
	}
	require.True(t, workbenchBufferedTerminal([]byte(frame), "response.completed"))
	require.False(t, workbenchBufferedTerminal(bytes.ReplaceAll([]byte(frame), []byte("max_output_tokens"), []byte("cancelled")), "response.completed"))
}

func TestWorkbenchProvisionalStreamNeverReleasesInvalidOrUnsettledTerminal(t *testing.T) {
	const delta = "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":\"part\"}\n\n"
	const terminal = "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	for _, tc := range []struct {
		name, remaining string
		cancel          bool
		verified        bool
		expectedChecks  int
	}{
		{name: "settlement missing", remaining: terminal, expectedChecks: 1},
		{name: "no terminal", verified: true},
		{name: "duplicate terminal", remaining: terminal + terminal, verified: true},
		{name: "wrong event type", remaining: "event: message_stop\ndata: {\"type\":\"content_block_delta\"}\n\n", verified: true},
		{name: "terminal-looking text", remaining: "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":\"event: message_stop\\n\"}\n\n", verified: true},
		{name: "extra event after terminal", remaining: terminal + delta, verified: true},
		{name: "unframed suffix", remaining: terminal + "garbage", verified: true},
		{name: "cancelled", remaining: terminal, cancel: true, verified: true},
		{name: "premature done", remaining: "data: [DONE]\n\n" + terminal, verified: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(r)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s := newWorkbenchProvisionalStream(c.Writer, ctx, "test-hold", "message_stop")
			require.NoError(t, s.consume([]byte(delta)))
			if tc.cancel {
				cancel()
			}
			_ = s.consume([]byte(tc.remaining))
			checks := 0
			require.False(t, s.finish(func() bool { checks++; return tc.verified }))
			require.Equal(t, tc.expectedChecks, checks)
			require.NotContains(t, r.Body.String(), "\nevent: message_stop\n")
			require.NotContains(t, r.Body.String(), "data: [DONE]")
		})
	}
}
