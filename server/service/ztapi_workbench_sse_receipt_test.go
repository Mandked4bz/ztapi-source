package service

import (
	"bufio"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const workbenchResponsesCompleted = "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_fixture\",\"status\":\"completed\"}}\n\n"
const workbenchResponsesPrelude = "data: {\"type\":\"response.queued\",\"response\":{\"id\":\"resp_fixture\",\"status\":\"queued\"}}\n\n" +
	"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_fixture\"}}\n\n" +
	"data: {\"type\":\"response.metadata\",\"response\":{\"id\":\"resp_fixture\"},\"metadata\":{\"fixture\":true}}\n\n"

type workbenchTailSignal struct {
	io.ReadCloser
	once sync.Once
	seen chan struct{}
}

func (r *workbenchTailSignal) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if n > 0 {
		r.once.Do(func() { close(r.seen) })
	}
	return n, err
}

func TestZTAPIWorkbenchHTTP2ReceiptSurvivesLocalCloseInPartialTail(t *testing.T) {
	for _, tail := range []string{": partial keepalive", "data: [DO", "data: [DONE]\n: partial keepalive"} {
		t.Run(tail, func(t *testing.T) {
			const prefix = workbenchResponsesPrelude + workbenchResponsesCompleted
			sendTail := make(chan struct{})
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, prefix)
				w.(http.Flusher).Flush()
				select {
				case <-sendTail:
					_, _ = io.WriteString(w, tail)
					w.(http.Flusher).Flush()
				case <-r.Context().Done():
					return
				}
				<-r.Context().Done()
			}))
			server.EnableHTTP2 = true
			server.StartTLS()
			defer server.Close()
			resp, err := server.Client().Get(server.URL)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, 2, resp.ProtoMajor)

			s := &workbenchSSEReceipt{ReadCloser: resp.Body, reader: bufio.NewReader(resp.Body), path: "/v1/responses"}
			out := make([]byte, len(prefix))
			_, err = io.ReadFull(s, out)
			require.NoError(t, err)
			require.Equal(t, prefix, string(out))

			tailReads := &workbenchTailSignal{ReadCloser: resp.Body, seen: make(chan struct{})}
			s.reader.Reset(tailReads)
			errs := make(chan error, 1)
			close(sendTail)
			go func() {
				_, err := s.Read(make([]byte, 1024))
				errs <- err
			}()
			select {
			case <-tailReads.seen:
			case <-time.After(3 * time.Second):
				t.Fatal("HTTP/2 reader did not receive partial tail")
			}
			require.NoError(t, s.Close())
			select {
			case err := <-errs:
				require.ErrorIs(t, err, io.EOF)
			case <-time.After(3 * time.Second):
				t.Fatal("local close did not unblock HTTP/2 read")
			}
			require.True(t, s.stopped)
			require.False(t, s.invalid)
			require.Equal(t, "resp_fixture", s.id)
			require.Empty(t, s.line)
			require.Empty(t, s.data)
		})
	}
}

func TestZTAPIWorkbenchReceiptRejectsTruncationAndMalformedTail(t *testing.T) {
	for _, tc := range []struct {
		name, prefix, tail string
		local              bool
		err                error
	}{
		{"close before complete", workbenchResponsesPrelude, "", true, io.ErrClosedPipe},
		{"remote close after complete", workbenchResponsesPrelude + workbenchResponsesCompleted, "", false, errors.New("http2: response body closed")},
		{"real truncation despite local close", workbenchResponsesPrelude + workbenchResponsesCompleted, "", true, io.ErrUnexpectedEOF},
		{"partial unexpected payload", workbenchResponsesPrelude + workbenchResponsesCompleted, "data: {\"type\":", true, io.ErrClosedPipe},
		{"duplicate complete", workbenchResponsesPrelude + workbenchResponsesCompleted + workbenchResponsesCompleted, "", true, io.ErrClosedPipe},
		{"metadata with conflicting ID", workbenchResponsesPrelude + "data: {\"type\":\"response.metadata\",\"response_id\":\"resp_other\"}\n\n", "", true, io.ErrClosedPipe},
		{"incomplete terminal frame", workbenchResponsesPrelude + strings.TrimSuffix(workbenchResponsesCompleted, "\n"), "", true, io.ErrClosedPipe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := io.NopCloser(strings.NewReader(tc.prefix))
			s := &workbenchSSEReceipt{ReadCloser: body, reader: bufio.NewReader(body), path: "/v1/responses"}
			_, _ = io.ReadAll(s)
			if tc.local {
				require.NoError(t, s.Close())
			}
			s.observe([]byte(tc.tail), tc.err)
			require.True(t, s.invalid)
		})
	}
}
