package record

import (
	"context"
	"errors"
	"strings"
	"time"
)

type SubagentResultStatus string

const (
	SubagentStatusCompleted   SubagentResultStatus = "completed"
	SubagentStatusFailed      SubagentResultStatus = "failed"
	SubagentStatusCanceled    SubagentResultStatus = "canceled"
	SubagentStatusInterrupted SubagentResultStatus = "interrupted"
)

func (s SubagentResultStatus) IsError() bool {
	return s == SubagentStatusFailed || s == SubagentStatusInterrupted
}

type SubagentResult struct {
	TaskID      string               `json:"task_id"`
	Agent       string               `json:"agent,omitempty"`
	Title       string               `json:"title,omitempty"`
	Status      SubagentResultStatus `json:"status"`
	Content     string               `json:"content,omitempty"`
	OutputBytes int                  `json:"output_bytes,omitempty"`
	Truncated   bool                 `json:"truncated,omitempty"`
}

func (r SubagentResult) IsError() bool {
	return r.Status.IsError()
}

type CompactionEntry struct {
	ID             string    `json:"id"`
	Trigger        string    `json:"trigger"`
	FirstKeptIndex int       `json:"first_kept_index"`
	AtMessageIndex int       `json:"at_message_index"`
	TokensBefore   int       `json:"tokens_before"`
	Summary        string    `json:"summary"`
	ReadFiles      []string  `json:"read_files,omitempty"`
	ModifiedFiles  []string  `json:"modified_files,omitempty"`
	Timestamp      time.Time `json:"ts"`
}

type ResultRef struct {
	ChildID string `json:"child_id"`
	TurnID  string `json:"turn_id"`
}

const CancelledToolResult = "[cancelled before it ran]"

func NotRunToolContent(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "[not run]"
	}
	return "[not run: " + reason + "]"
}

func ClosedToolContent(cancelled bool, reason string) string {
	if cancelled {
		return CancelledToolResult
	}
	return NotRunToolContent(reason)
}

func UnansweredToolContent(err error) string {
	return ClosedToolContent(errors.Is(err, context.Canceled), err.Error())
}
