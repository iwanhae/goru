package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"goru/internal/llm"
)

const (
	TriggerAuto     = "auto"
	TriggerManual   = "manual"
	TriggerOverflow = "overflow"
)

const (
	estimatedTokenChars        = 4
	compactionToolTextMaxChars = 2000

	summarizationSystemPrompt = `You are a context compaction assistant. Your only task is to produce a structured summary of the conversation history so a coding agent can continue seamlessly. Do NOT continue the conversation, do NOT answer user questions, and do NOT call tools. Output ONLY the summary.`

	summarizationPromptTemplate = `Summarize the conversation inside <conversation> into the following exact Markdown structure. Preserve exact file paths, function/symbol names, commands, errors, and concrete facts.

## Goal
## Constraints & Preferences
## Progress
### Done
### In Progress
### Blocked
## Key Decisions
## Next Steps
## Critical Context`

	updateSummarizationPromptTemplate = `You are updating an existing conversation summary. Merge the new conversation inside <conversation> into <previous-summary>. Preserve important prior facts, move completed items from In Progress to Done, and update Next Steps. Use the exact Markdown structure below.

## Goal
## Constraints & Preferences
## Progress
### Done
### In Progress
### Blocked
## Key Decisions
## Next Steps
## Critical Context`

	turnPrefixPromptTemplate = `Summarize the earlier portion of a split in-progress turn inside <conversation>. Keep it concise and focused on what the agent needs to finish the turn.

## Original Request
## Progress So Far
## Context Needed to Continue`
)

var ErrNothingToCompact = errors.New("nothing to compact")

type CompactionState struct {
	Summary       string
	ReadFiles     []string
	ModifiedFiles []string
}

type CompactionRunConfig struct {
	Enabled          bool
	ReserveTokens    int
	KeepRecentTokens int
	Provider         llm.Provider
	Model            string
}

type CompactionResult struct {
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

type CompactRequest struct {
	Provider           llm.Provider
	Model              string
	SessionID          string
	Messages           []HistoryEntry
	BaseMessageIndex   int
	PreviousCompaction *CompactionState
	KeepRecentTokens   int
	Trigger            string
	CustomInstructions string
	TokensBefore       int
}

type cutResult struct {
	CutIndex       int
	IsSplitTurn    bool
	TurnStartIndex int
}

func autoCompactionEnabled(cfg *CompactionRunConfig) bool {
	return cfg != nil && cfg.Enabled
}

func formatCompactionCheckpoint(summary string) string {
	return "The conversation history before this point was compacted into the following summary:\n\n<summary>\n" + summary + "\n</summary>"
}

func FirstActiveIndex(latest *CompactionResult, messageCount int) int {
	if latest == nil {
		return 0
	}
	start := latest.FirstKeptIndex
	if start < 0 {
		start = 0
	}
	if start > messageCount {
		start = messageCount
	}
	return start
}

func estimateTokens(chars int) int {
	return (chars + estimatedTokenChars - 1) / estimatedTokenChars
}

func estimateMessageTokens(e HistoryEntry) int {
	m := projectHistoryEntry(e)
	chars := len(m.Content)
	for _, tc := range m.ToolCalls {
		chars += len(tc.Name) + len(tc.Arguments)
	}
	return estimateTokens(chars)
}

func estimateContextTokens(systemPrompt string, activeMsgs []HistoryEntry, lastUsage *llm.Usage, lastUsageIdx int) int {
	if lastUsage != nil && lastUsageIdx >= 0 && lastUsageIdx < len(activeMsgs) {
		if base := lastUsage.EffectiveTotal(); base > 0 {
			total := base
			for i := lastUsageIdx + 1; i < len(activeMsgs); i++ {
				total += estimateMessageTokens(activeMsgs[i])
			}
			return total
		}
	}
	total := 0
	if systemPrompt != "" {
		total += estimateTokens(len(systemPrompt))
	}
	for _, m := range activeMsgs {
		total += estimateMessageTokens(m)
	}
	return total
}

func isCutPoint(e HistoryEntry) bool {
	return e.SubagentResult != nil || e.Message.Role == llm.RoleUser || e.Message.Role == llm.RoleAssistant
}

func isTurnStart(e HistoryEntry) bool {
	return e.SubagentResult != nil || e.Message.Role == llm.RoleUser
}

func lastMatch[E any](s []E, match func(E) bool) int {
	for i, v := range slices.Backward(s) {
		if match(v) {
			return i
		}
	}
	return -1
}

func cutResultAt(messages []HistoryEntry, cutIndex int) cutResult {
	res := cutResult{CutIndex: cutIndex}
	if cutIndex < len(messages) && messages[cutIndex].SubagentResult == nil && messages[cutIndex].Message.Role == llm.RoleAssistant {
		if turnStart := lastMatch(messages[:cutIndex], isTurnStart); turnStart >= 0 {
			res.IsSplitTurn = true
			res.TurnStartIndex = turnStart
		}
	}
	return res
}

func findCutPoint(messages []HistoryEntry, keepRecentTokens int) cutResult {
	n := len(messages)
	if n == 0 || keepRecentTokens <= 0 {
		return cutResult{}
	}

	accumulated := 0
	for i := n - 1; i >= 0; i-- {
		accumulated += estimateMessageTokens(messages[i])
		if accumulated < keepRecentTokens {
			continue
		}
		picked := slices.IndexFunc(messages[i:], isCutPoint)
		if picked >= 0 {
			picked += i
		} else {
			picked = lastMatch(messages[:i], isCutPoint)
		}
		if picked <= 0 {
			return cutResult{}
		}
		return cutResultAt(messages, picked)
	}
	return cutResult{}
}

func lastCutPointOrEnd(messages []HistoryEntry) cutResult {
	cutIndex := lastMatch(messages, isCutPoint)
	if cutIndex <= 0 {
		cutIndex = len(messages)
	}
	return cutResultAt(messages, cutIndex)
}

func serializeConversation(messages []HistoryEntry) string {
	var parts []string
	for _, entry := range messages {
		if entry.SubagentResult != nil {
			res := entry.SubagentResult
			var header strings.Builder
			fmt.Fprintf(&header, "[Subagent result task_id=%s", res.TaskID)
			if res.Agent != "" {
				fmt.Fprintf(&header, " agent=%s", res.Agent)
			}
			if res.Status != "" {
				fmt.Fprintf(&header, " status=%s", res.Status)
			}
			if res.Title != "" {
				fmt.Fprintf(&header, " title=%q", res.Title)
			}
			if res.IsError {
				header.WriteString(" error=true")
			}
			header.WriteString("]: ")
			parts = append(parts, header.String()+clipToolText(res.Content))
			continue
		}
		m := entry.Message
		switch m.Role {
		case llm.RoleSystem:
		case llm.RoleUser:
			if strings.TrimSpace(m.Content) != "" {
				parts = append(parts, "[User]: "+m.Content)
			}
		case llm.RoleAssistant:
			if strings.TrimSpace(m.Content) != "" {
				parts = append(parts, "[Assistant]: "+m.Content)
			}
			if len(m.ToolCalls) > 0 {
				calls := make([]string, 0, len(m.ToolCalls))
				for _, tc := range m.ToolCalls {
					calls = append(calls, fmt.Sprintf("%s(%s)", tc.Name, clipToolText(strings.TrimSpace(tc.Arguments))))
				}
				parts = append(parts, "[Assistant tool calls]: "+strings.Join(calls, "; "))
			}
		case llm.RoleTool:
			label := "Tool result"
			if m.ToolName != "" {
				label = "Tool result (" + m.ToolName + ")"
			}
			parts = append(parts, fmt.Sprintf("[%s]: %s", label, clipToolText(m.Content)))
		}
	}
	return strings.Join(parts, "\n\n")
}

func trimPrefixUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func trimSuffixUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func clipToolText(s string) string {
	half := compactionToolTextMaxChars / 2
	if len(s) <= compactionToolTextMaxChars {
		return s
	}
	return trimPrefixUTF8(s, half) + "\n... [truncated] ...\n" + trimSuffixUTF8(s, half)
}

func extractFileOps(messages []HistoryEntry, prevRead, prevModified []string) (readFiles, modifiedFiles []string) {
	readSet := make(map[string]struct{}, len(prevRead))
	modSet := make(map[string]struct{}, len(prevModified))

	for _, p := range prevRead {
		if p = strings.TrimSpace(p); p != "" {
			readSet[p] = struct{}{}
		}
	}
	for _, p := range prevModified {
		if p = strings.TrimSpace(p); p != "" {
			modSet[p] = struct{}{}
		}
	}

	var pathArg struct {
		Path string `json:"path"`
	}
	for _, entry := range messages {
		if entry.SubagentResult != nil || entry.Message.Role != llm.RoleAssistant {
			continue
		}
		for _, tc := range entry.Message.ToolCalls {
			switch tc.Name {
			case "read", "write", "edit":
				pathArg.Path = ""
				if err := json.Unmarshal([]byte(tc.Arguments), &pathArg); err != nil {
					continue
				}
				p := strings.TrimSpace(pathArg.Path)
				if p == "" {
					continue
				}
				if tc.Name == "read" {
					readSet[p] = struct{}{}
				} else {
					modSet[p] = struct{}{}
				}
			}
		}
	}

	modifiedFiles = make([]string, 0, len(modSet))
	for p := range modSet {
		modifiedFiles = append(modifiedFiles, p)
	}
	slices.Sort(modifiedFiles)

	readFiles = make([]string, 0, len(readSet))
	for p := range readSet {
		if _, modified := modSet[p]; !modified {
			readFiles = append(readFiles, p)
		}
	}
	slices.Sort(readFiles)
	return readFiles, modifiedFiles
}

func formatFileOperations(readFiles, modifiedFiles []string) string {
	var parts []string
	if len(readFiles) > 0 {
		parts = append(parts, "<read-files>\n"+strings.Join(readFiles, "\n")+"\n</read-files>")
	}
	if len(modifiedFiles) > 0 {
		parts = append(parts, "<modified-files>\n"+strings.Join(modifiedFiles, "\n")+"\n</modified-files>")
	}
	return strings.Join(parts, "\n\n")
}

func Compact(ctx context.Context, req CompactRequest) (CompactionResult, error) {
	if req.Provider == nil {
		return CompactionResult{}, fmt.Errorf("compaction: provider is required")
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		return CompactionResult{}, fmt.Errorf("compaction: model is required")
	}
	if req.KeepRecentTokens <= 0 {
		return CompactionResult{}, fmt.Errorf("compaction: keep_recent_tokens must be positive")
	}
	if req.BaseMessageIndex < 0 {
		return CompactionResult{}, fmt.Errorf("compaction: base_message_index must be non-negative")
	}
	trigger := strings.TrimSpace(req.Trigger)
	switch trigger {
	case TriggerAuto, TriggerManual, TriggerOverflow:
	default:
		return CompactionResult{}, fmt.Errorf("compaction: invalid trigger %q", req.Trigger)
	}
	if len(req.Messages) == 0 {
		return CompactionResult{}, ErrNothingToCompact
	}

	cut := findCutPoint(req.Messages, req.KeepRecentTokens)
	if cut.CutIndex == 0 {
		switch trigger {
		case TriggerAuto:
			return CompactionResult{}, ErrNothingToCompact
		case TriggerManual:
			cut = cutResult{CutIndex: len(req.Messages)}
		case TriggerOverflow:
			cut = lastCutPointOrEnd(req.Messages)
		}
	}

	if trigger == TriggerManual && cut.IsSplitTurn {
		if cut.TurnStartIndex > 0 {
			cut = cutResult{CutIndex: cut.TurnStartIndex}
		} else {
			cut = cutResult{CutIndex: len(req.Messages)}
		}
	}

	var historyMsgs, turnPrefixMsgs []HistoryEntry
	if cut.IsSplitTurn {
		historyMsgs = req.Messages[:cut.TurnStartIndex]
		turnPrefixMsgs = req.Messages[cut.TurnStartIndex:cut.CutIndex]
	} else {
		historyMsgs = req.Messages[:cut.CutIndex]
	}

	if len(historyMsgs) == 0 && len(turnPrefixMsgs) == 0 {
		return CompactionResult{}, ErrNothingToCompact
	}

	previous := req.PreviousCompaction
	if previous == nil {
		previous = &CompactionState{}
	}

	var summaryParts []string
	switch {
	case len(historyMsgs) > 0:
		text, err := runSummarizationCall(ctx, req.Provider, model, req.SessionID, buildHistoryPrompt(historyMsgs, previous.Summary, req.CustomInstructions))
		if err != nil {
			return CompactionResult{}, fmt.Errorf("compaction history summary: %w", err)
		}
		summaryParts = append(summaryParts, text)
	case strings.TrimSpace(previous.Summary) != "":
		summaryParts = append(summaryParts, strings.TrimSpace(previous.Summary))
	case cut.IsSplitTurn:
		summaryParts = append(summaryParts, "No prior history.")
	}

	if cut.IsSplitTurn && len(turnPrefixMsgs) > 0 {
		turnText, err := runSummarizationCall(ctx, req.Provider, model, req.SessionID, buildTurnPrefixPrompt(turnPrefixMsgs, req.CustomInstructions))
		if err != nil {
			return CompactionResult{}, fmt.Errorf("compaction turn-prefix summary: %w", err)
		}
		summaryParts = append(summaryParts, "---\n\n**Turn Context (split turn):**\n\n"+turnText)
	}

	summarizedAll := make([]HistoryEntry, 0, len(historyMsgs)+len(turnPrefixMsgs))
	summarizedAll = append(summarizedAll, historyMsgs...)
	summarizedAll = append(summarizedAll, turnPrefixMsgs...)
	readFiles, modifiedFiles := extractFileOps(summarizedAll, previous.ReadFiles, previous.ModifiedFiles)

	summary := strings.TrimSpace(strings.Join(summaryParts, "\n\n"))
	if fileBlock := formatFileOperations(readFiles, modifiedFiles); fileBlock != "" {
		if summary != "" {
			summary += "\n\n" + fileBlock
		} else {
			summary = fileBlock
		}
	}

	tokensBefore := req.TokensBefore
	if tokensBefore <= 0 {
		for _, m := range req.Messages {
			tokensBefore += estimateMessageTokens(m)
		}
	}

	return CompactionResult{
		ID:             newCompactionID(),
		Trigger:        trigger,
		FirstKeptIndex: req.BaseMessageIndex + cut.CutIndex,
		AtMessageIndex: req.BaseMessageIndex + len(req.Messages),
		TokensBefore:   tokensBefore,
		Summary:        summary,
		ReadFiles:      readFiles,
		ModifiedFiles:  modifiedFiles,
		Timestamp:      time.Now().UTC(),
	}, nil
}

func buildHistoryPrompt(messages []HistoryEntry, previousSummary, customInstructions string) string {
	var b strings.Builder
	if prev := strings.TrimSpace(previousSummary); prev != "" {
		b.WriteString(updateSummarizationPromptTemplate)
		b.WriteString("\n\n<previous-summary>\n")
		b.WriteString(prev)
		b.WriteString("\n</previous-summary>")
	} else {
		b.WriteString(summarizationPromptTemplate)
	}
	return b.String() + conversationBlock(messages, customInstructions)
}

func buildTurnPrefixPrompt(messages []HistoryEntry, customInstructions string) string {
	return turnPrefixPromptTemplate + conversationBlock(messages, customInstructions)
}

func conversationBlock(messages []HistoryEntry, customInstructions string) string {
	var b strings.Builder
	b.WriteString("\n\n<conversation>\n")
	b.WriteString(serializeConversation(messages))
	b.WriteString("\n</conversation>")
	if focus := strings.TrimSpace(customInstructions); focus != "" {
		b.WriteString("\n\nAdditional focus: ")
		b.WriteString(focus)
	}
	return b.String()
}

func runSummarizationCall(ctx context.Context, provider llm.Provider, model, sessionID, userPrompt string) (string, error) {
	resp, err := provider.Chat(ctx, llm.ChatRequest{
		Model:     model,
		SessionID: sessionID,
		Messages: []llm.Message{
			{Role: llm.RoleSystem, Content: summarizationSystemPrompt},
			{Role: llm.RoleUser, Content: userPrompt},
		},
		Tools: nil,
	}, nil)
	if err != nil {
		return "", err
	}
	if len(resp.Message.ToolCalls) > 0 {
		return "", fmt.Errorf("summarization model attempted to call tools")
	}
	text := strings.TrimSpace(resp.Message.Content)
	if text == "" {
		return "", fmt.Errorf("summarization model returned empty summary")
	}
	return text, nil
}

func newCompactionID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "cmp_" + hex.EncodeToString(b[:])
}
