//go:build e2e

package e2e

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestTier1_Chat_CancelInFlightStreamReleasesLock(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	started := make(chan struct{})
	mock.Enqueue(
		MockResponse{
			ContentChunks:      []string{"partial..."},
			StartedCh:          started,
			BlockUntilCanceled: true,
		},
		mockTextResp("recovered after cancel", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}),
	)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	sess, _ := ts.CreateSession(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	stream := StartChatStreamAsync(ctx, ts, sess.ID, "long running turn")

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for in-flight stream to start")
	}

	cancelResp := ts.CancelSession(t, sess.ID)
	if !cancelResp.Cancelled {
		t.Fatalf("expected cancelled=true while streaming")
	}

	res := <-stream.Done
	if res.Err != nil {
		t.Fatalf("cancelled stream returned transport error: %v", res.Err)
	}
	if res.Status != http.StatusOK || !hasEventType(res.Events, "error") {
		t.Fatalf("expected SSE error event after cancel, status=%d events=%+v", res.Status, res.Events)
	}

	followUp := ChatStreamMustSucceed(t, ts, sess.ID, "next message after cancel")
	if got := collectEventText(followUp, "assistant_delta"); got != "recovered after cancel" {
		t.Fatalf("unexpected follow-up response: %q", got)
	}
}
