package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"goru/internal/llm"
	"goru/internal/store"
)

const (
	compactionToolResultMaxChars = 2000
	compactionClipHalfChars      = 1000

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

// ErrNothingToCompact indicates there are no messages eligible to compact.
var ErrNothingToCompact = errors.New("nothing to compact")

// CompactionState holds the active compaction checkpoint summary and cumulative file lists.
type CompactionState struct {
	Summary       string
	ReadFiles     []string
	ModifiedFiles []string
}

// CompactionRunConfig configures automatic and overflow compaction inside RunWithOptions.
type CompactionRunConfig struct {
	Enabled          bool
	ReserveTokens    int
	KeepRecentTokens int
	Provider         llm.Provider
	Model            string
}

// CompactionResult describes a completed compaction checkpoint.
type CompactionResult struct {
	ID             string    `json:"id"`
	Trigger        string    `json:"trigger"` // "auto" | "manual" | "overflow"
	FirstKeptIndex int       `json:"first_kept_index"`
	CutOffset      int       `json:"-"` // offset into the input raw Messages slice
	AtMessageIndex int       `json:"at_message_index"`
	TokensBefore   int       `json:"tokens_before"`
	Summary        string    `json:"summary"`
	ReadFiles      []string  `json:"read_files,omitempty"`
	ModifiedFiles  []string  `json:"modified_files,omitempty"`
	Timestamp      time.Time `json:"ts"`
}

// CompactRequest contains inputs for running a compaction summarization pass.
type CompactRequest struct {
	Provider             llm.Provider
	Model                string
	Messages             []llm.Message // raw messages starting at BaseMessageIndex (no synthetic checkpoint)
	BaseMessageIndex     int
	TotalSessionMessages int
	PreviousSummary      string
	PrevReadFiles        []string
	PrevModifiedFiles    []string
	KeepRecentTokens     int
	Trigger              string
	CustomInstructions   string
	TokensBefore         int
}

// CutResult represents the boundary chosen by FindCutPoint.
type CutResult struct {
	CutIndex       int
	IsSplitTurn    bool
	TurnStartIndex int
}

// EstimateMessageTokens returns a conservative ceil(chars/4) token estimate for a message.
func EstimateMessageTokens(m llm.Message) int {
	chars := len(m.Content)
	for _, tc := range m.ToolCalls {
		chars += len(tc.Name) + len(tc.Arguments)
	}
	if chars == 0 {
		return 0
	}
	return (chars + 3) / 4
}

// EstimateContextTokens estimates total prompt context size using the latest provider usage
// plus character-based estimates for any messages appended after that usage anchor.
func EstimateContextTokens(systemPrompt string, activeMsgs []llm.Message, lastUsage *llm.Usage, lastUsageIdx int) int {
	if lastUsage != nil && lastUsageIdx >= 0 && lastUsageIdx < len(activeMsgs) {
		if base := lastUsage.EffectiveTotal(); base > 0 {
			total := base
			for i := lastUsageIdx + 1; i < len(activeMsgs); i++ {
				total += EstimateMessageTokens(activeMsgs[i])
			}
			return total
		}
	}
	total := 0
	if systemPrompt != "" {
		total += (len(systemPrompt) + 3) / 4
	}
	for _, m := range activeMsgs {
		total += EstimateMessageTokens(m)
	}
	return total
}

func isValidCutPoint(role llm.Role) bool {
	return role == llm.RoleUser || role == llm.RoleAssistant
}

// FindCutPoint walks backward from the end of messages to keep approximately keepRecentTokens
// verbatim without ever cutting on a tool result message (keeping tool_call/tool_result pairs intact).
func FindCutPoint(messages []llm.Message, keepRecentTokens int) CutResult {
	n := len(messages)
	if n == 0 {
		return CutResult{}
	}
	if keepRecentTokens <= 0 {
		return CutResult{}
	}

	accumulated := 0
	cutIdx := 0
	found := false

	for i := n - 1; i >= 0; i-- {
		accumulated += EstimateMessageTokens(messages[i])
		if accumulated >= keepRecentTokens {
			// Pick the first valid cut point >= i.
			picked := -1
			for j := i; j < n; j++ {
				if isValidCutPoint(messages[j].Role) {
					picked = j
					break
				}
			}
			// If trailing entries are all tool results, walk backward to keep the owning assistant call.
			if picked == -1 {
				for j := i - 1; j >= 0; j-- {
					if isValidCutPoint(messages[j].Role) {
						picked = j
						break
					}
				}
			}
			if picked > 0 {
				cutIdx = picked
			}
			found = true
			break
		}
	}

	if !found || cutIdx <= 0 {
		return CutResult{}
	}

	res := CutResult{CutIndex: cutIdx}
	if messages[cutIdx].Role == llm.RoleAssistant {
		for j := cutIdx - 1; j >= 0; j-- {
			if messages[j].Role == llm.RoleUser {
				res.IsSplitTurn = true
				res.TurnStartIndex = j
				break
			}
		}
	}
	return res
}

// SerializeConversation renders messages into plain text suitable for summarization,
// omitting reasoning blocks and clipping oversized tool outputs.
func SerializeConversation(messages []llm.Message) string {
	var parts []string
	for _, m := range messages {
		switch m.Role {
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
					args := strings.TrimSpace(tc.Arguments)
					if len(args) > compactionToolResultMaxChars {
						args = clipText(args, compactionClipHalfChars)
					}
					calls = append(calls, fmt.Sprintf("%s(%s)", tc.Name, args))
				}
				parts = append(parts, "[Assistant tool calls]: "+strings.Join(calls, "; "))
			}
		case llm.RoleTool:
			label := "Tool result"
			if m.ToolName != "" {
				label = "Tool result (" + m.ToolName + ")"
			}
			content := m.Content
			if len(content) > compactionToolResultMaxChars {
				content = clipText(content, compactionClipHalfChars)
			}
			parts = append(parts, fmt.Sprintf("[%s]: %s", label, content))
		}
	}
	return strings.Join(parts, "\n\n")
}

func clipText(s string, half int) string {
	if len(s) <= half*2 {
		return s
	}
	return s[:half] + "\n... [truncated] ...\n" + s[len(s)-half:]
}

// ExtractFileOps collects read and modified file paths from read/write/edit tool calls,
// merges them with previous cumulative lists, and returns sorted deduplicated slices.
// Any file present in modifiedFiles is excluded from readFiles.
func ExtractFileOps(messages []llm.Message, prevRead, prevModified []string) (readFiles, modifiedFiles []string) {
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
	for _, m := range messages {
		if m.Role != llm.RoleAssistant {
			continue
		}
		for _, tc := range m.ToolCalls {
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
	sort.Strings(modifiedFiles)

	readFiles = make([]string, 0, len(readSet))
	for p := range readSet {
		if _, modified := modSet[p]; !modified {
			readFiles = append(readFiles, p)
		}
	}
	sort.Strings(readFiles)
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

// Compact summarizes older messages in req.Messages, keeping recent context verbatim
// and preserving tool_call/tool_result pairs.
func Compact(ctx context.Context, req CompactRequest) (CompactionResult, error) {
	if req.Provider == nil {
		return CompactionResult{}, fmt.Errorf("compaction: provider is required")
	}
	if len(req.Messages) == 0 {
		return CompactionResult{}, ErrNothingToCompact
	}

	trigger := strings.TrimSpace(req.Trigger)
	if trigger == "" {
		trigger = "manual"
	}
	keepRecent := req.KeepRecentTokens
	if keepRecent <= 0 {
		keepRecent = store.DefaultCompactionKeepRecentToks
	}

	cut := FindCutPoint(req.Messages, keepRecent)
	if cut.CutIndex == 0 {
		if trigger == "auto" {
			return CompactionResult{}, ErrNothingToCompact
		}
		if trigger == "manual" {
			// Summarize the entire conversation rather than splitting the final completed turn.
			cut = CutResult{CutIndex: len(req.Messages)}
		} else {
			// For overflow compaction, fall back to summarizing everything except
			// the trailing valid turn boundary (or all messages if only one exists).
			fallbackCut := 0
			for j := len(req.Messages) - 1; j > 0; j-- {
				if isValidCutPoint(req.Messages[j].Role) {
					fallbackCut = j
					break
				}
			}
			if fallbackCut == 0 {
				fallbackCut = len(req.Messages)
			}
			cut = CutResult{CutIndex: fallbackCut}
			if fallbackCut < len(req.Messages) && req.Messages[fallbackCut].Role == llm.RoleAssistant {
				for j := fallbackCut - 1; j >= 0; j-- {
					if req.Messages[j].Role == llm.RoleUser {
						cut.IsSplitTurn = true
						cut.TurnStartIndex = j
						break
					}
				}
			}
		}
	}

	var historyMsgs, turnPrefixMsgs []llm.Message
	if cut.IsSplitTurn {
		historyMsgs = req.Messages[:cut.TurnStartIndex]
		turnPrefixMsgs = req.Messages[cut.TurnStartIndex:cut.CutIndex]
	} else {
		historyMsgs = req.Messages[:cut.CutIndex]
	}

	if len(historyMsgs) == 0 && len(turnPrefixMsgs) == 0 {
		return CompactionResult{}, ErrNothingToCompact
	}

	var summaryParts []string
	if len(historyMsgs) > 0 {
		text, err := runSummarizationCall(ctx, req.Provider, req.Model, buildHistoryPrompt(historyMsgs, req.PreviousSummary, req.CustomInstructions))
		if err != nil {
			return CompactionResult{}, fmt.Errorf("compaction history summary: %w", err)
		}
		summaryParts = append(summaryParts, text)
	} else if prev := strings.TrimSpace(req.PreviousSummary); prev != "" {
		summaryParts = append(summaryParts, prev)
	} else if cut.IsSplitTurn {
		summaryParts = append(summaryParts, "No prior history.")
	}

	if cut.IsSplitTurn && len(turnPrefixMsgs) > 0 {
		turnText, err := runSummarizationCall(ctx, req.Provider, req.Model, buildTurnPrefixPrompt(turnPrefixMsgs, req.CustomInstructions))
		if err != nil {
			return CompactionResult{}, fmt.Errorf("compaction turn-prefix summary: %w", err)
		}
		summaryParts = append(summaryParts, "---\n\n**Turn Context (split turn):**\n\n"+turnText)
	}

	summarizedAll := make([]llm.Message, 0, len(historyMsgs)+len(turnPrefixMsgs))
	summarizedAll = append(summarizedAll, historyMsgs...)
	summarizedAll = append(summarizedAll, turnPrefixMsgs...)
	readFiles, modifiedFiles := ExtractFileOps(summarizedAll, req.PrevReadFiles, req.PrevModifiedFiles)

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
			tokensBefore += EstimateMessageTokens(m)
		}
	}

	totalMsgs := req.TotalSessionMessages
	if totalMsgs < req.BaseMessageIndex+len(req.Messages) {
		totalMsgs = req.BaseMessageIndex + len(req.Messages)
	}

	return CompactionResult{
		ID:             newCompactionID(),
		Trigger:        trigger,
		FirstKeptIndex: req.BaseMessageIndex + cut.CutIndex,
		CutOffset:      cut.CutIndex,
		AtMessageIndex: totalMsgs,
		TokensBefore:   tokensBefore,
		Summary:        summary,
		ReadFiles:      readFiles,
		ModifiedFiles:  modifiedFiles,
		Timestamp:      time.Now().UTC(),
	}, nil
}

func buildHistoryPrompt(messages []llm.Message, prevSummary, customInstructions string) string {
	var b strings.Builder
	if prev := strings.TrimSpace(prevSummary); prev != "" {
		b.WriteString(updateSummarizationPromptTemplate)
		b.WriteString("\n\n<previous-summary>\n")
		b.WriteString(prev)
		b.WriteString("\n</previous-summary>")
	} else {
		b.WriteString(summarizationPromptTemplate)
	}
	b.WriteString("\n\n<conversation>\n")
	b.WriteString(SerializeConversation(messages))
	b.WriteString("\n</conversation>")
	if focus := strings.TrimSpace(customInstructions); focus != "" {
		b.WriteString("\n\nAdditional focus: ")
		b.WriteString(focus)
	}
	return b.String()
}

func buildTurnPrefixPrompt(messages []llm.Message, customInstructions string) string {
	var b strings.Builder
	b.WriteString(turnPrefixPromptTemplate)
	b.WriteString("\n\n<conversation>\n")
	b.WriteString(SerializeConversation(messages))
	b.WriteString("\n</conversation>")
	if focus := strings.TrimSpace(customInstructions); focus != "" {
		b.WriteString("\n\nAdditional focus: ")
		b.WriteString(focus)
	}
	return b.String()
}

func runSummarizationCall(ctx context.Context, provider llm.Provider, model, userPrompt string) (string, error) {
	resp, err := provider.Chat(ctx, llm.ChatRequest{
		Model: model,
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
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("cmp_%x", time.Now().UnixNano())
	}
	return "cmp_" + hex.EncodeToString(b[:])
}
