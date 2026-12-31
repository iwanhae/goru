package runtime

import (
	"context"
	"errors"
	"fmt"

	"goru/internal/agent"
	"goru/internal/store"
)

func (r *Runtime) appendStepMessages(sess *session, records []agent.MessageRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range records {
		entry := store.MessageEntry{Message: rec.Message, IsError: rec.IsError, DurationMs: rec.DurationMs, Usage: rec.Usage, Timestamp: rec.Timestamp}
		if err := r.appendCommitLocked(sess, store.Commit{Messages: []store.MessageEntry{entry}}); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runtime) turnRunError(sessionID, turnID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	sess, ok := r.sessions[sessionID]
	if !ok {
		return nil
	}
	if t := findTurn(sess, turnID); t != nil {
		return t.err
	}
	return nil
}

func waitTurn(state string) bool {
	switch store.TurnState(state) {
	case store.TurnCompleted, store.TurnFailed, store.TurnCanceled, store.TurnInterrupted:
		return true
	default:
		return false
	}
}

func (r *Runtime) Chat(ctx context.Context, id, message string, onStart func(), onEvent func(Event)) error {
	sub, err := r.SubscribeSession(id)
	if err != nil {
		return err
	}
	defer sub.Close()
	turn, err := r.StartChat(id, message)
	if err != nil {
		return err
	}
	if onStart != nil {
		onStart()
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev, ok := <-sub.Events():
			if !ok {
				r.mu.Lock()
				_, exists := r.sessions[id]
				r.mu.Unlock()
				if !exists {
					return sessionNotFound(id)
				}
				return errors.New("session stream closed")
			}
			if ev.Type == "agent" && ev.Event != nil && onEvent != nil {
				onEvent(*ev.Event)
			}
			if ev.Type == "turn" && ev.Turn != nil && ev.Turn.ID == turn.ID && waitTurn(ev.Turn.State) {
				switch store.TurnState(ev.Turn.State) {
				case store.TurnCompleted:
					return nil
				case store.TurnCanceled:
					if runErr := r.turnRunError(id, ev.Turn.ID); runErr != nil {
						return runErr
					}
					return fmt.Errorf("run agent: %w", context.Canceled)
				default:
					if runErr := r.turnRunError(id, ev.Turn.ID); runErr != nil {
						return runErr
					}
					return errors.New(ev.Turn.Error)
				}
			}
		}
	}
}

func (r *Runtime) CompactSession(ctx context.Context, id, instructions string) (Compaction, error) {
	sub, err := r.SubscribeSession(id)
	if err != nil {
		return Compaction{}, err
	}
	defer sub.Close()
	turn, err := r.StartCompact(id, instructions)
	if err != nil {
		return Compaction{}, err
	}
	var result Compaction
	for {
		select {
		case <-ctx.Done():
			return Compaction{}, ctx.Err()
		case ev, ok := <-sub.Events():
			if !ok {
				r.mu.Lock()
				_, exists := r.sessions[id]
				r.mu.Unlock()
				if !exists {
					return Compaction{}, sessionNotFound(id)
				}
				return Compaction{}, errors.New("session stream closed")
			}
			if ev.Type == "agent" && ev.Event != nil && ev.Event.Type == "compaction_end" && ev.Event.Compaction != nil {
				result = Compaction(*ev.Event.Compaction)
			}
			if ev.Type == "turn" && ev.Turn != nil && ev.Turn.ID == turn.ID && waitTurn(ev.Turn.State) {
				switch store.TurnState(ev.Turn.State) {
				case store.TurnCompleted:
					return result, nil
				case store.TurnCanceled:
					if runErr := r.turnRunError(id, ev.Turn.ID); runErr != nil {
						return Compaction{}, runErr
					}
					return Compaction{}, fmt.Errorf("run agent: %w", context.Canceled)
				default:
					if runErr := r.turnRunError(id, ev.Turn.ID); runErr != nil {
						return Compaction{}, runErr
					}
					return Compaction{}, errors.New(ev.Turn.Error)
				}
			}
		}
	}
}
