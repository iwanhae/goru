package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"goru/internal/agent"
	"goru/internal/store"
)

type chatOutcome struct {
	events []Event
	err    error
}

type chatResult struct {
	events []Event
	err    error
}

type compactionOutcome struct {
	entry Compaction
	err   error
}

func runSessionTurn(h *harness, sessionID string, start func() (TurnView, error), onStart func(), onEvent func(Event)) (TurnView, []Event, error) {
	sub, err := h.rt.SubscribeSession(sessionID)
	if err != nil {
		return TurnView{}, nil, err
	}
	defer sub.Close()
	turn, err := start()
	if err != nil {
		return TurnView{}, nil, err
	}
	if onStart != nil {
		onStart()
	}
	var events []Event
	for ev := range sub.Events() {
		if ev.Type == "agent" && ev.Event != nil {
			if onEvent != nil {
				onEvent(*ev.Event)
			}
			events = append(events, *ev.Event)
		}
		if ev.Type == "turn" && ev.Turn != nil && ev.Turn.ID == turn.ID && store.TurnState(ev.Turn.State).Terminal() {
			return *ev.Turn, events, turnTerminalError(*ev.Turn)
		}
	}
	if _, getErr := h.rt.GetSession(sessionID); errors.Is(getErr, ErrSessionNotFound) {
		return turn, events, getErr
	}
	return turn, events, errors.New("session stream closed")
}

func turnTerminalError(turn TurnView) error {
	switch store.TurnState(turn.State) {
	case store.TurnCompleted:
		return nil
	case store.TurnCanceled:
		return fmt.Errorf("run agent: %w", context.Canceled)
	default:
		if text := strings.TrimSpace(turn.Error); text != "" {
			return errors.New(text)
		}
		return fmt.Errorf("turn %s ended in state %s", turn.ID, turn.State)
	}
}

func runChat(h *harness, id, message string, onStart func(), onEvent func(Event)) (TurnView, []Event, error) {
	return runSessionTurn(h, id, func() (TurnView, error) {
		return h.rt.StartChat(id, message)
	}, onStart, onEvent)
}

func chatSession(h *harness, id, message string, onStart func(), onEvent func(Event)) error {
	_, _, err := runChat(h, id, message, onStart, onEvent)
	return err
}

func startChat(h *harness, id, message string) <-chan chatOutcome {
	done := make(chan chatOutcome, 1)
	go func() {
		_, events, err := runChat(h, id, message, nil, nil)
		done <- chatOutcome{events: events, err: err}
	}()
	return done
}

func holdUntilCanceled(h *harness, id, message string) (<-chan chatOutcome, <-chan struct{}) {
	started := make(chan struct{})
	h.providers["p"].setQueue(reply{started: started, hold: true})
	return startChat(h, id, message), started
}

func (h *harness) chatRun(t *testing.T, id, message string) chatResult {
	t.Helper()
	_, events, err := runChat(h, id, message, nil, nil)
	return chatResult{events: events, err: err}
}

func (h *harness) chat(t *testing.T, id, message string) []Event {
	t.Helper()
	res := h.chatRun(t, id, message)
	if res.err != nil {
		t.Fatalf("chat %q: %v", message, res.err)
	}
	return res.events
}

func runCompact(h *harness, id, instructions string) (Compaction, TurnView, []Event, error) {
	turn, events, err := runSessionTurn(h, id, func() (TurnView, error) {
		return h.rt.StartCompact(id, instructions)
	}, nil, nil)
	var entry Compaction
	for _, ev := range events {
		if ev.Type == agent.EventCompactionEnd && ev.Compaction != nil {
			entry = Compaction(*ev.Compaction)
		}
	}
	if err != nil {
		return Compaction{}, turn, events, err
	}
	return entry, turn, events, nil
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
