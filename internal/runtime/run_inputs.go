package runtime

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"goru/internal/record"
)

func userRecord(text string, ts time.Time) record.Record {
	return record.Record{Kind: record.KindUser, TS: ts, User: &record.User{Text: text}}
}

func compactRequestRecord(instructions string, ts time.Time) record.Record {
	return record.Record{
		Kind:   record.KindSystem,
		TS:     ts,
		System: &record.System{Variant: record.SystemCompactRequest, Instructions: instructions},
	}
}

func systemMessageRecord(variant record.SystemVariant, message string, ts time.Time) record.Record {
	return record.Record{
		Kind:   record.KindSystem,
		TS:     ts,
		System: &record.System{Variant: variant, Message: message},
	}
}

func (r *Runtime) StartChat(id, message string) (AcceptedInput, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return AcceptedInput{}, subagentsUnavailableError()
	}
	sess, err := r.lookupLocked(id)
	if err != nil {
		return AcceptedInput{}, err
	}
	if sess.deleting {
		return AcceptedInput{}, sessionNotFound(id)
	}
	if strings.TrimSpace(message) == "" {
		return AcceptedInput{}, fmt.Errorf("%w: message is required", ErrInvalidInput)
	}
	if sess.meta.ParentID != "" || sess.meta.Agent != "" {
		return AcceptedInput{}, fmt.Errorf("%w: subagent session %q is read-only; use send from the parent session", ErrInvalidInput, id)
	}
	if _, err := r.shells.Resolve(sess.meta.Shell); err != nil {
		return AcceptedInput{}, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	cfg, _ := r.config.CurrentWithGeneration()
	item := mailboxItem{
		kind:       mailboxUser,
		id:         newInputID(),
		text:       message,
		arrivalSeq: r.nextArrivalSeqLocked(),
	}
	text := r.redactRunText(cfg, "", message)
	if sess.active != nil || len(sess.mailbox) > 0 {
		sess.mailbox = append(sess.mailbox, item)
		r.publishMailboxLocked(sess)
		return AcceptedInput{ID: item.id, Kind: InputKindChat, Text: text, Seq: item.arrivalSeq, State: InputStateQueued}, nil
	}
	if _, _, err := r.appendRecordLocked(sess, userRecord(message, time.Now().UTC())); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return AcceptedInput{}, sessionNotFound(id)
		}
		return AcceptedInput{}, fmt.Errorf("persist input: %w", r.redactRunError(cfg, "", err))
	}
	if err := r.startAgentRunLocked(sess, RunKindChat, ""); err != nil {
		return AcceptedInput{}, err
	}
	return AcceptedInput{ID: item.id, Kind: InputKindChat, Text: text, Seq: item.arrivalSeq, State: InputStateRunning}, nil
}

func (r *Runtime) StartCompact(id, instructions string) (AcceptedInput, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return AcceptedInput{}, subagentsUnavailableError()
	}
	sess, err := r.lookupLocked(id)
	if err != nil {
		return AcceptedInput{}, err
	}
	if sess.deleting {
		return AcceptedInput{}, sessionNotFound(id)
	}
	if sess.meta.ParentID != "" || sess.meta.Agent != "" {
		return AcceptedInput{}, fmt.Errorf("%w: subagent session %q is read-only; use send from the parent session", ErrInvalidInput, id)
	}
	cfg, _ := r.config.CurrentWithGeneration()
	instructions = strings.TrimSpace(instructions)
	item := mailboxItem{
		kind:       mailboxCompact,
		id:         newInputID(),
		text:       instructions,
		arrivalSeq: r.nextArrivalSeqLocked(),
	}
	text := r.redactRunText(cfg, "", instructions)
	if sess.active != nil || len(sess.mailbox) > 0 {
		sess.mailbox = append(sess.mailbox, item)
		r.publishMailboxLocked(sess)
		return AcceptedInput{ID: item.id, Kind: InputKindCompact, Text: text, Seq: item.arrivalSeq, State: InputStateQueued}, nil
	}
	if _, _, err := r.appendRecordLocked(sess, compactRequestRecord(instructions, time.Now().UTC())); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return AcceptedInput{}, sessionNotFound(id)
		}
		return AcceptedInput{}, fmt.Errorf("persist input: %w", r.redactRunError(cfg, "", err))
	}
	if err := r.startCompactRunLocked(sess, instructions); err != nil {
		return AcceptedInput{}, err
	}
	return AcceptedInput{ID: item.id, Kind: InputKindCompact, Text: text, Seq: item.arrivalSeq, State: InputStateRunning}, nil
}
