package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/internal/llm"
	"goru/internal/record"
)

const awaitTimeout = 10 * time.Second

func await[T any](t *testing.T, what string, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(awaitTimeout):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func awaitSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(awaitTimeout):
		t.Fatalf("timed out waiting for signal")
	}
}

type releaseGate struct {
	once sync.Once
	ch   chan struct{}
}

func newReleaseGate(t *testing.T) *releaseGate {
	t.Helper()
	g := &releaseGate{ch: make(chan struct{})}
	t.Cleanup(g.release)
	return g
}

func messageContents(req llm.ChatRequest) string {
	parts := make([]string, len(req.Messages))
	for i, m := range req.Messages {
		parts[i] = string(m.Role) + ":" + m.Content
	}
	return strings.Join(parts, "|")
}

const measuredUsage = 50

func measuredTranscript() []record.Record {
	now := time.Now().UTC()
	return []record.Record{
		{Kind: record.KindUser, TS: now, User: &record.User{Text: "turn one"}},
		{Kind: record.KindModel, TS: now.Add(time.Second), Model: &record.Model{
			Text:  "reply one",
			Usage: record.Usage{TotalTokens: measuredUsage},
		}},
		{Kind: record.KindUser, TS: now.Add(2 * time.Second), User: &record.User{Text: "turn two"}},
	}
}

const discoveringSessionID = "0123456789abcdef"

func discoveringCompactionHarness(t *testing.T) (*harness, *scriptedProvider) {
	t.Helper()
	p := &scriptedProvider{models: infos("dynamic")}
	return discoveringHarness(t, p, discoveringSessionID, measuredTranscript()...), p
}

func (g *releaseGate) wait() {
	<-g.ch
}

func (g *releaseGate) release() {
	g.once.Do(func() { close(g.ch) })
}

func hasEventType(events []Event, typ string) bool {
	for _, ev := range events {
		if ev.Type == typ {
			return true
		}
	}
	return false
}

func recordRoles(records []record.Record) string {
	roles := make([]string, 0, len(records))
	for _, rec := range records {
		switch rec.Kind {
		case record.KindMeta:
			continue
		case record.KindUser:
			roles = append(roles, "user")
		case record.KindModel:
			roles = append(roles, "assistant")
		case record.KindTool:
			roles = append(roles, "tool")
		case record.KindCompaction:
			roles = append(roles, "compaction")
		case record.KindSystem:
			if rec.System != nil && rec.System.Variant == record.SystemCompactRequest {
				continue
			}
			roles = append(roles, "system")
		}
	}
	return strings.Join(roles, ",")
}

func terminalErrorFromSession(rt *Runtime, sessionID string) error {
	detail, err := rt.GetSession(sessionID)
	if err != nil {
		return err
	}
	for i := len(detail.Records) - 1; i >= 0; i-- {
		rec := detail.Records[i]
		if rec.Kind == record.KindMeta {
			continue
		}
		switch rec.Kind {
		case record.KindModel:
			if rec.Model != nil && len(rec.Model.ToolCalls) == 0 {
				return nil
			}
			return errors.New("run ended without a terminal record")
		case record.KindCompaction:
			return nil
		case record.KindSystem:
			if rec.System == nil {
				return nil
			}
			switch rec.System.Variant {
			case record.SystemCompactRequest, record.SystemSubagentResult:
				return nil
			case record.SystemError:
				msg := rec.System.Message
				if strings.TrimSpace(msg) == ErrNothingToCompact.Error() {
					return fmt.Errorf("%w", ErrNothingToCompact)
				}
				return errors.New(msg)
			case record.SystemCanceled:
				for j := i - 1; j >= 0; j-- {
					prev := detail.Records[j]
					if prev.Kind == record.KindMeta {
						continue
					}
					if prev.Kind == record.KindModel && prev.Model != nil && len(prev.Model.ToolCalls) == 0 {
						return nil
					}
					break
				}
				return fmt.Errorf("run canceled: %w", context.Canceled)
			case record.SystemInterrupted:
				return errors.New(rec.System.Message)
			}
			return nil
		default:
			return errors.New("run ended without a terminal record")
		}
	}
	return errors.New("run ended without records")
}

type chatOutcome struct {
	accepted AcceptedInput
	events   []Event
	err      error
}

type compactionOutcome struct {
	entry Compaction
	err   error
}

func waitForRunEnd(h *harness, sessionID string, sub *SessionSubscription, events *[]Event, onEvent func(Event)) error {
	sawRun := false
	for {
		select {
		case ev, ok := <-sub.Events():
			if !ok {
				if _, err := h.rt.GetSession(sessionID); errors.Is(err, ErrSessionNotFound) {
					return err
				}
				return errors.New("session stream closed")
			}
			if ev.Type == "agent" && ev.Event != nil {
				if onEvent != nil {
					onEvent(*ev.Event)
				}
				*events = append(*events, *ev.Event)
			}
			if ev.Type == "run" {
				if ev.Run != nil {
					sawRun = true
					continue
				}
				if sawRun {
					return terminalErrorFromSession(h.rt, sessionID)
				}
			}
		case <-time.After(awaitTimeout):
			return errors.New("timed out waiting for run to finish")
		}
	}
}

func runChat(h *harness, id, message string, onStart func(), onEvent func(Event)) (AcceptedInput, []Event, error) {
	sub, err := h.rt.SubscribeSession(id)
	if err != nil {
		return AcceptedInput{}, nil, err
	}
	defer sub.Close()
	accepted, err := h.rt.StartChat(id, message)
	if err != nil {
		return AcceptedInput{}, nil, err
	}
	if onStart != nil {
		onStart()
	}
	var events []Event
	waitErr := waitForRunEnd(h, id, sub, &events, onEvent)
	return accepted, events, waitErr
}

func chatSession(h *harness, id, message string, onStart func(), onEvent func(Event)) error {
	_, _, err := runChat(h, id, message, onStart, onEvent)
	return err
}

func startChat(h *harness, id, message string) <-chan chatOutcome {
	done := make(chan chatOutcome, 1)
	go func() {
		accepted, events, err := runChat(h, id, message, nil, nil)
		done <- chatOutcome{accepted: accepted, events: events, err: err}
	}()
	return done
}

func holdUntilCanceled(h *harness, id, message string) (<-chan chatOutcome, <-chan struct{}) {
	started := make(chan struct{})
	h.providers["p"].setQueue(reply{started: started, hold: true})
	return startChat(h, id, message), started
}

func (h *harness) chatRun(t *testing.T, id, message string) chatOutcome {
	t.Helper()
	accepted, events, err := runChat(h, id, message, nil, nil)
	return chatOutcome{accepted: accepted, events: events, err: err}
}

func (h *harness) chat(t *testing.T, id, message string) []Event {
	t.Helper()
	res := h.chatRun(t, id, message)
	if res.err != nil {
		t.Fatalf("chat %q: %v", message, res.err)
	}
	return res.events
}

func runCompact(h *harness, id, instructions string) (Compaction, AcceptedInput, []Event, error) {
	sub, err := h.rt.SubscribeSession(id)
	if err != nil {
		return Compaction{}, AcceptedInput{}, nil, err
	}
	defer sub.Close()
	accepted, err := h.rt.StartCompact(id, instructions)
	if err != nil {
		return Compaction{}, AcceptedInput{}, nil, err
	}
	var events []Event
	waitErr := waitForRunEnd(h, id, sub, &events, nil)
	var entry Compaction
	if detail, getErr := h.rt.GetSession(id); getErr == nil {
		for i := len(detail.Records) - 1; i >= 0; i-- {
			if detail.Records[i].Kind == record.KindCompaction && detail.Records[i].Compaction != nil {
				entry = *detail.Records[i].Compaction
				break
			}
		}
	}
	if waitErr != nil {
		return Compaction{}, accepted, events, waitErr
	}
	for _, ev := range events {
		if ev.Type == "compaction_end" && ev.Compaction != nil {
			entry = *ev.Compaction
		}
	}
	return entry, accepted, events, nil
}

func compactSession(h *harness, id, instructions string) (Compaction, error) {
	entry, _, _, err := runCompact(h, id, instructions)
	return entry, err
}

func startCompact(h *harness, id string) <-chan compactionOutcome {
	done := make(chan compactionOutcome, 1)
	go func() {
		entry, err := compactSession(h, id, "")
		done <- compactionOutcome{entry: entry, err: err}
	}()
	return done
}
