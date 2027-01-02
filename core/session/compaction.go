package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"goru/core/llm"
	"goru/core/record"
)

const (
	TriggerAuto     = "auto"
	TriggerManual   = "manual"
	TriggerOverflow = "overflow"

	estimatedTokenChars        = 4
	compactionToolTextMaxChars = 2000

	summarizationSystemPrompt = `You are a context compaction assistant. Your only task is to produce a structured summary of the conversation history so an agent can continue seamlessly. Do NOT continue the conversation, do NOT answer user questions, and do NOT call tools. Output ONLY the summary.`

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

type cutResult struct {
	CutIndex       int
	IsSplitTurn    bool
	TurnStartIndex int
}

type compactRequest struct {
	Provider           llm.Provider
	Model              string
	SessionID          string
	Records            []record.Record
	BaseSeq            int
	PreviousCompaction *record.CompactionEntry
	KeepRecentTokens   int
	Trigger            string
	CustomInstructions string
	TokensBefore       int
	Redact             func(string) string
}

func autoCompactionEnabled(cfg *CompactionConfig) bool {
	return cfg != nil && cfg.Enabled
}

func effectiveCompactionReserve(reserve, contextWindow int) int {
	if contextWindow <= 1 {
		return reserve
	}
	reserve = min(reserve, contextWindow/2)
	if reserve < 1 {
		return 1
	}
	return reserve
}

func formatCompactionCheckpoint(summary string) string {
	return "The conversation history before this point was compacted into the following summary:\n\n<summary>\n" + summary + "\n</summary>"
}

func estimateTokens(chars int) int {
	return (chars + estimatedTokenChars - 1) / estimatedTokenChars
}

func estimateMessageTokens(item historyItem) int {
	m := item.Message
	chars := len(m.Content)
	for _, tc := range m.ToolCalls {
		chars += len(tc.Name) + len(tc.Arguments)
	}
	return estimateTokens(chars)
}

func estimateContextTokens(systemPrompt string, activeItems []historyItem, lastUsage *llm.Usage, lastUsageSeq int) int {
	if lastUsage != nil && lastUsageSeq >= 0 {
		base := lastUsage.EffectiveTotal()
		if base > 0 {
			for i, item := range activeItems {
				if item.Seq != lastUsageSeq {
					continue
				}
				total := base
				for j := i + 1; j < len(activeItems); j++ {
					total += estimateMessageTokens(activeItems[j])
				}
				return total
			}
		}
	}
	total := 0
	if systemPrompt != "" {
		total += estimateTokens(len(systemPrompt))
	}
	for _, item := range activeItems {
		total += estimateMessageTokens(item)
	}
	return total
}

func isCutPoint(item historyItem) bool {
	return item.Message.Role == llm.RoleUser || item.Message.Role == llm.RoleAssistant
}

func isTurnStart(item historyItem) bool {
	return item.Message.Role == llm.RoleUser
}

func lastMatch[E any](s []E, match func(E) bool) int {
	for i, v := range slices.Backward(s) {
		if match(v) {
			return i
		}
	}
	return -1
}

func cutResultAt(items []historyItem, cutIndex int) cutResult {
	res := cutResult{CutIndex: cutIndex}
	if cutIndex < len(items) && items[cutIndex].Message.Role == llm.RoleAssistant {
		if turnStart := lastMatch(items[:cutIndex], isTurnStart); turnStart >= 0 {
			res.IsSplitTurn = true
			res.TurnStartIndex = turnStart
		}
	}
	return res
}

func findCutPoint(items []historyItem, keepRecentTokens int) cutResult {
	n := len(items)
	if n == 0 || keepRecentTokens <= 0 {
		return cutResult{}
	}
	accumulated := 0
	for i := n - 1; i >= 0; i-- {
		accumulated += estimateMessageTokens(items[i])
		if accumulated < keepRecentTokens {
			continue
		}
		picked := slices.IndexFunc(items[i:], isCutPoint)
		if picked >= 0 {
			picked += i
		} else {
			picked = lastMatch(items[:i], isCutPoint)
		}
		if picked <= 0 {
			return cutResult{}
		}
		return cutResultAt(items, picked)
	}
	return cutResult{}
}

func lastCutPointOrEnd(items []historyItem) cutResult {
	cutIndex := lastMatch(items, isCutPoint)
	if cutIndex <= 0 {
		cutIndex = len(items)
	}
	return cutResultAt(items, cutIndex)
}

func serializeConversation(items []historyItem) string {
	var parts []string
	for _, item := range items {
		m := item.Message
		switch m.Role {
		case llm.RoleSystem:
		case llm.RoleUser:
			if strings.TrimSpace(m.Content) != "" {
				if item.IsNote {
					parts = append(parts, "[System note]: "+clipToolText(m.Content))
				} else {
					parts = append(parts, "[User]: "+m.Content)
				}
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

func clipToolText(s string) string {
	half := compactionToolTextMaxChars / 2
	if len(s) <= compactionToolTextMaxChars {
		return s
	}
	return trimHeadUTF8(s, half) + "\n... [truncated] ...\n" + trimTailUTF8(s, half)
}

func extractFileOps(items []historyItem, prevRead, prevModified []string) (readFiles, modifiedFiles []string) {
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
	for _, item := range items {
		if item.IsNote || item.Message.Role != llm.RoleAssistant {
			continue
		}
		for _, tc := range item.Message.ToolCalls {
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

func runCompact(ctx context.Context, req compactRequest) (record.CompactionEntry, error) {
	if req.Provider == nil {
		return record.CompactionEntry{}, fmt.Errorf("compaction: provider is required")
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		return record.CompactionEntry{}, fmt.Errorf("compaction: model is required")
	}
	if req.KeepRecentTokens <= 0 {
		return record.CompactionEntry{}, fmt.Errorf("compaction: keep_recent_tokens must be positive")
	}
	trigger := strings.TrimSpace(req.Trigger)
	switch trigger {
	case TriggerAuto, TriggerManual, TriggerOverflow:
	default:
		return record.CompactionEntry{}, fmt.Errorf("compaction: invalid trigger %q", req.Trigger)
	}

	records := make([]record.Record, len(req.Records))
	for i, rec := range req.Records {
		records[i] = redactRecord(req.Redact, rec)
	}
	var previous *record.CompactionEntry
	if req.PreviousCompaction != nil {
		cp := redactCompaction(req.Redact, *req.PreviousCompaction)
		previous = &cp
	}

	items, err := projectItems(records, req.BaseSeq, nil, true)
	if err != nil {
		return record.CompactionEntry{}, err
	}
	if len(items) == 0 {
		return record.CompactionEntry{}, ErrNothingCompact
	}

	cut := findCutPoint(items, req.KeepRecentTokens)
	if cut.CutIndex == 0 {
		switch trigger {
		case TriggerAuto:
			return record.CompactionEntry{}, ErrNothingCompact
		case TriggerManual:
			cut = cutResult{CutIndex: len(items)}
		case TriggerOverflow:
			cut = lastCutPointOrEnd(items)
		}
	}
	if trigger == TriggerManual && cut.IsSplitTurn {
		if cut.TurnStartIndex > 0 {
			cut = cutResult{CutIndex: cut.TurnStartIndex}
		} else {
			cut = cutResult{CutIndex: len(items)}
		}
	}

	var historyItems, turnPrefixItems []historyItem
	if cut.IsSplitTurn {
		historyItems = items[:cut.TurnStartIndex]
		turnPrefixItems = items[cut.TurnStartIndex:cut.CutIndex]
	} else {
		historyItems = items[:cut.CutIndex]
	}
	if len(historyItems) == 0 && len(turnPrefixItems) == 0 {
		return record.CompactionEntry{}, ErrNothingCompact
	}

	prevSummary := ""
	var prevRead, prevModified []string
	if previous != nil {
		prevSummary = previous.Summary
		prevRead = previous.ReadFiles
		prevModified = previous.ModifiedFiles
	}

	var summaryParts []string
	switch {
	case len(historyItems) > 0:
		text, err := runSummarizationCall(ctx, req.Provider, model, req.SessionID, buildHistoryPrompt(historyItems, prevSummary, req.CustomInstructions))
		if err != nil {
			return record.CompactionEntry{}, fmt.Errorf("compaction history summary: %w", err)
		}
		summaryParts = append(summaryParts, text)
	case strings.TrimSpace(prevSummary) != "":
		summaryParts = append(summaryParts, strings.TrimSpace(prevSummary))
	case cut.IsSplitTurn:
		summaryParts = append(summaryParts, "No prior history.")
	}

	if cut.IsSplitTurn && len(turnPrefixItems) > 0 {
		turnText, err := runSummarizationCall(ctx, req.Provider, model, req.SessionID, buildTurnPrefixPrompt(turnPrefixItems, req.CustomInstructions))
		if err != nil {
			return record.CompactionEntry{}, fmt.Errorf("compaction turn-prefix summary: %w", err)
		}
		summaryParts = append(summaryParts, "---\n\n**Turn Context (split turn):**\n\n"+turnText)
	}

	summarizedAll := make([]historyItem, 0, len(historyItems)+len(turnPrefixItems))
	summarizedAll = append(summarizedAll, historyItems...)
	summarizedAll = append(summarizedAll, turnPrefixItems...)
	readFiles, modifiedFiles := extractFileOps(summarizedAll, prevRead, prevModified)

	summary := applyRedactor(req.Redact, strings.TrimSpace(strings.Join(summaryParts, "\n\n")))
	if fileBlock := formatFileOperations(readFiles, modifiedFiles); fileBlock != "" {
		if summary != "" {
			summary += "\n\n" + fileBlock
		} else {
			summary = fileBlock
		}
	}

	tokensBefore := req.TokensBefore
	if tokensBefore <= 0 {
		for _, item := range items {
			tokensBefore += estimateMessageTokens(item)
		}
	}

	firstKept := req.BaseSeq + len(req.Records)
	if cut.CutIndex < len(items) {
		firstKept = items[cut.CutIndex].Seq
	}

	return record.CompactionEntry{
		ID:            newID("cmp_"),
		Trigger:       trigger,
		Summary:       summary,
		FirstKept:     firstKept,
		TokensBefore:  tokensBefore,
		ReadFiles:     readFiles,
		ModifiedFiles: modifiedFiles,
	}, nil
}

func buildHistoryPrompt(items []historyItem, previousSummary, customInstructions string) string {
	var b strings.Builder
	if prev := strings.TrimSpace(previousSummary); prev != "" {
		b.WriteString(updateSummarizationPromptTemplate)
		b.WriteString("\n\n<previous-summary>\n")
		b.WriteString(prev)
		b.WriteString("\n</previous-summary>")
	} else {
		b.WriteString(summarizationPromptTemplate)
	}
	return b.String() + conversationBlock(items, customInstructions)
}

func buildTurnPrefixPrompt(items []historyItem, customInstructions string) string {
	return turnPrefixPromptTemplate + conversationBlock(items, customInstructions)
}

func conversationBlock(items []historyItem, customInstructions string) string {
	var b strings.Builder
	b.WriteString("\n\n<conversation>\n")
	b.WriteString(serializeConversation(items))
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

func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}
