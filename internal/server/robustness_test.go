package server

import (
	"testing"
	"time"

	"github.com/khademdev/yarkar/internal/provider"
)

func TestRunCompletedReportsLengthFinishReason(t *testing.T) {
	opts := baseOptions(t)
	opts.Token = "tok"
	opts.Heartbeat = time.Hour
	opts.Provider = provider.NewMock(provider.MockResponse{Events: []provider.Event{
		{Type: provider.EventTextDelta, Text: "partial"},
		{Type: provider.EventFinish, FinishReason: provider.FinishLength},
	}})
	srv := startServer(t, opts)
	client := testClient(true)
	sess := createSession(t, client, srv, "{}")
	stream := openSSE(t, srv.URL()+"/v1/sessions/"+sess.ID+"/events", eventsHeader("tok"))
	waitForSubscribers(t, srv, sess.ID, 1)

	runID, _ := startRun(t, client, srv, sess.ID, "write a lot")
	frames := readRunFrames(t, stream, runID)
	found := false
	for _, f := range frames {
		if f.event != "run.completed" {
			continue
		}
		found = true
		var data struct {
			FinishReason string `json:"finish_reason"`
		}
		unmarshalEnvelopeData(t, f, &data)
		if data.FinishReason != provider.FinishLength {
			t.Errorf("run.completed finish_reason = %q, want %q", data.FinishReason, provider.FinishLength)
		}
	}
	if !found {
		t.Fatal("no run.completed event")
	}
}
