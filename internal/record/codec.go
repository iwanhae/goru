package record

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

func keySet(keys ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		set[key] = struct{}{}
	}
	return set
}

var (
	metaKeySet           = keySet("kind", "ts", "schema", "id", "title", "workdir", "model", "shell", "parent", "depth", "agent", "created_at")
	userKeySet           = keySet("kind", "ts", "text")
	modelKeySet          = keySet("kind", "ts", "text", "reasoning", "tool_calls", "usage")
	toolKeySet           = keySet("kind", "ts", "call_id", "name", "content", "is_error", "duration_ms")
	compactionKeySet     = keySet("kind", "ts", "id", "trigger", "summary", "first_kept", "tokens_before", "read_files", "modified_files")
	compactSystemKeySet  = keySet("kind", "ts", "variant", "instructions")
	subagentSystemKeySet = keySet("kind", "ts", "variant", "child", "result_seq", "agent", "title", "status", "content", "bytes")
	messageSystemKeySet  = keySet("kind", "ts", "variant", "message")
	toolCallKeySet       = keySet("id", "name", "arguments")
	usageKeySet          = keySet("prompt_tokens", "completion_tokens", "total_tokens")

	metaRequired           = []string{"kind", "ts", "id", "title", "workdir", "model", "shell", "parent", "depth", "agent", "created_at"}
	userRequired           = []string{"kind", "ts", "text"}
	modelRequired          = []string{"kind", "ts", "text", "reasoning", "tool_calls", "usage"}
	toolRequired           = []string{"kind", "ts", "call_id", "name", "content", "is_error", "duration_ms"}
	compactionRequired     = []string{"kind", "ts", "id", "trigger", "summary", "first_kept", "tokens_before", "read_files", "modified_files"}
	compactSystemRequired  = []string{"kind", "ts", "variant"}
	subagentSystemRequired = []string{"kind", "ts", "variant", "child", "result_seq", "agent", "title", "status", "content", "bytes"}
	messageSystemRequired  = []string{"kind", "ts", "variant", "message"}
	toolCallRequired       = []string{"id", "name", "arguments"}
)

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func checkObjectFields(fields map[string]json.RawMessage, allowed map[string]struct{}, required []string) error {
	for key, raw := range fields {
		if _, ok := allowed[key]; !ok {
			return fmt.Errorf("unknown field %q", key)
		}
		if isJSONNull(raw) {
			return fmt.Errorf("field %q must not be null", key)
		}
	}
	for _, key := range required {
		if _, ok := fields[key]; !ok {
			return fmt.Errorf("missing required field %q", key)
		}
	}
	return nil
}

func decodeStrict(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("trailing data after JSON record")
		}
		return fmt.Errorf("trailing data after JSON record: %w", err)
	}
	return nil
}

func decodeObject(raw []byte, allowed map[string]struct{}, required []string, dst any) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("expected JSON object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, errors.New("expected JSON object")
	}
	if err := checkObjectFields(fields, allowed, required); err != nil {
		return nil, err
	}
	if dst != nil {
		if err := decodeStrict(trimmed, dst); err != nil {
			return nil, err
		}
	}
	return fields, nil
}

func decodeString(raw json.RawMessage) (string, error) {
	if isJSONNull(raw) {
		return "", errors.New("must not be null")
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	return value, nil
}

type metaWire struct {
	Kind      Kind      `json:"kind"`
	TS        time.Time `json:"ts"`
	Schema    *int      `json:"schema,omitempty"`
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Workdir   string    `json:"workdir"`
	Model     string    `json:"model"`
	Shell     string    `json:"shell"`
	Parent    string    `json:"parent"`
	Depth     int       `json:"depth"`
	Agent     string    `json:"agent"`
	CreatedAt time.Time `json:"created_at"`
}

type userWire struct {
	Kind Kind      `json:"kind"`
	TS   time.Time `json:"ts"`
	Text string    `json:"text"`
}

type modelDecodeWire struct {
	Kind      Kind              `json:"kind"`
	TS        time.Time         `json:"ts"`
	Text      string            `json:"text"`
	Reasoning string            `json:"reasoning"`
	ToolCalls []json.RawMessage `json:"tool_calls"`
	Usage     json.RawMessage   `json:"usage"`
}

type modelEncodeWire struct {
	Kind      Kind       `json:"kind"`
	TS        time.Time  `json:"ts"`
	Text      string     `json:"text"`
	Reasoning string     `json:"reasoning"`
	ToolCalls []ToolCall `json:"tool_calls"`
	Usage     Usage      `json:"usage"`
}

type toolWire struct {
	Kind       Kind      `json:"kind"`
	TS         time.Time `json:"ts"`
	CallID     string    `json:"call_id"`
	Name       string    `json:"name"`
	Content    string    `json:"content"`
	IsError    bool      `json:"is_error"`
	DurationMs int64     `json:"duration_ms"`
}

type compactionWire struct {
	Kind          Kind      `json:"kind"`
	TS            time.Time `json:"ts"`
	ID            string    `json:"id"`
	Trigger       string    `json:"trigger"`
	Summary       string    `json:"summary"`
	FirstKept     int       `json:"first_kept"`
	TokensBefore  int       `json:"tokens_before"`
	ReadFiles     []string  `json:"read_files"`
	ModifiedFiles []string  `json:"modified_files"`
}

type systemDecodeWire struct {
	Kind         Kind                 `json:"kind"`
	TS           time.Time            `json:"ts"`
	Variant      SystemVariant        `json:"variant"`
	Instructions string               `json:"instructions"`
	Message      string               `json:"message"`
	Child        string               `json:"child"`
	ResultSeq    int                  `json:"result_seq"`
	Agent        string               `json:"agent"`
	Title        string               `json:"title"`
	Status       SubagentResultStatus `json:"status"`
	Content      string               `json:"content"`
	Bytes        int                  `json:"bytes"`
}

type systemCompactWire struct {
	Kind         Kind          `json:"kind"`
	TS           time.Time     `json:"ts"`
	Variant      SystemVariant `json:"variant"`
	Instructions string        `json:"instructions,omitempty"`
}

type systemSubagentWire struct {
	Kind      Kind                 `json:"kind"`
	TS        time.Time            `json:"ts"`
	Variant   SystemVariant        `json:"variant"`
	Child     string               `json:"child"`
	ResultSeq int                  `json:"result_seq"`
	Agent     string               `json:"agent"`
	Title     string               `json:"title"`
	Status    SubagentResultStatus `json:"status"`
	Content   string               `json:"content"`
	Bytes     int                  `json:"bytes"`
}

type systemMessageWire struct {
	Kind    Kind          `json:"kind"`
	TS      time.Time     `json:"ts"`
	Variant SystemVariant `json:"variant"`
	Message string        `json:"message"`
}

func Decode(line []byte) (Record, error) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return Record{}, errors.New("empty record")
	}
	var fields map[string]json.RawMessage
	if err := decodeStrict(trimmed, &fields); err != nil {
		return Record{}, fmt.Errorf("decode record: %w", err)
	}
	if fields == nil {
		return Record{}, errors.New("record must be a JSON object")
	}
	kindRaw, ok := fields["kind"]
	if !ok {
		return Record{}, errors.New("missing required field \"kind\"")
	}
	kindText, err := decodeString(kindRaw)
	if err != nil {
		return Record{}, fmt.Errorf("field \"kind\": %w", err)
	}
	kind := Kind(kindText)
	var allowed map[string]struct{}
	var required []string
	var variant SystemVariant
	switch kind {
	case KindMeta:
		allowed, required = metaKeySet, metaRequired
	case KindUser:
		allowed, required = userKeySet, userRequired
	case KindModel:
		allowed, required = modelKeySet, modelRequired
	case KindTool:
		allowed, required = toolKeySet, toolRequired
	case KindCompaction:
		allowed, required = compactionKeySet, compactionRequired
	case KindSystem:
		variantRaw, ok := fields["variant"]
		if !ok {
			return Record{}, errors.New("missing required field \"variant\"")
		}
		variantText, err := decodeString(variantRaw)
		if err != nil {
			return Record{}, fmt.Errorf("field \"variant\": %w", err)
		}
		variant = SystemVariant(variantText)
		switch variant {
		case SystemCompactRequest:
			allowed, required = compactSystemKeySet, compactSystemRequired
		case SystemSubagentResult:
			allowed, required = subagentSystemKeySet, subagentSystemRequired
		case SystemError, SystemInterrupted, SystemCanceled:
			allowed, required = messageSystemKeySet, messageSystemRequired
		default:
			return Record{}, fmt.Errorf("unknown system variant %q", variantText)
		}
	default:
		return Record{}, fmt.Errorf("unknown record kind %q", kindText)
	}
	if err := checkObjectFields(fields, allowed, required); err != nil {
		return Record{}, err
	}
	var rec Record
	switch kind {
	case KindMeta:
		var wire metaWire
		if err := decodeStrict(trimmed, &wire); err != nil {
			return Record{}, err
		}
		rec = Record{
			Kind: KindMeta,
			TS:   wire.TS,
			Meta: &Meta{
				Schema:    wire.Schema,
				ID:        wire.ID,
				Title:     wire.Title,
				Workdir:   wire.Workdir,
				Model:     wire.Model,
				Shell:     wire.Shell,
				Parent:    wire.Parent,
				Depth:     wire.Depth,
				Agent:     wire.Agent,
				CreatedAt: wire.CreatedAt,
			},
		}
	case KindUser:
		var wire userWire
		if err := decodeStrict(trimmed, &wire); err != nil {
			return Record{}, err
		}
		rec = Record{Kind: KindUser, TS: wire.TS, User: &User{Text: wire.Text}}
	case KindModel:
		var wire modelDecodeWire
		if err := decodeStrict(trimmed, &wire); err != nil {
			return Record{}, err
		}
		calls := make([]ToolCall, 0, len(wire.ToolCalls))
		for _, raw := range wire.ToolCalls {
			var call ToolCall
			if _, err := decodeObject(raw, toolCallKeySet, toolCallRequired, &call); err != nil {
				return Record{}, fmt.Errorf("tool_calls entry: %w", err)
			}
			calls = append(calls, call)
		}
		var usage Usage
		if _, err := decodeObject(wire.Usage, usageKeySet, nil, &usage); err != nil {
			return Record{}, fmt.Errorf("field \"usage\": %w", err)
		}
		rec = Record{Kind: KindModel, TS: wire.TS, Model: &Model{Text: wire.Text, Reasoning: wire.Reasoning, ToolCalls: calls, Usage: usage}}
	case KindTool:
		var wire toolWire
		if err := decodeStrict(trimmed, &wire); err != nil {
			return Record{}, err
		}
		rec = Record{Kind: KindTool, TS: wire.TS, Tool: &Tool{CallID: wire.CallID, Name: wire.Name, Content: wire.Content, IsError: wire.IsError, DurationMs: wire.DurationMs}}
	case KindCompaction:
		var wire compactionWire
		if err := decodeStrict(trimmed, &wire); err != nil {
			return Record{}, err
		}
		rec = Record{Kind: KindCompaction, TS: wire.TS, Compaction: &CompactionEntry{ID: wire.ID, Trigger: wire.Trigger, Summary: wire.Summary, FirstKept: wire.FirstKept, TokensBefore: wire.TokensBefore, ReadFiles: wire.ReadFiles, ModifiedFiles: wire.ModifiedFiles}}
	case KindSystem:
		var wire systemDecodeWire
		if err := decodeStrict(trimmed, &wire); err != nil {
			return Record{}, err
		}
		system := &System{Variant: variant}
		switch variant {
		case SystemCompactRequest:
			system.Instructions = wire.Instructions
		case SystemSubagentResult:
			system.Result = &SubagentResult{Child: wire.Child, ResultSeq: wire.ResultSeq, Agent: wire.Agent, Title: wire.Title, Status: wire.Status, Content: wire.Content, Bytes: wire.Bytes}
		case SystemError, SystemInterrupted, SystemCanceled:
			system.Message = wire.Message
		}
		rec = Record{Kind: KindSystem, TS: wire.TS, System: system}
	}
	if err := rec.Validate(); err != nil {
		return Record{}, err
	}
	return rec, nil
}

func Encode(rec Record) ([]byte, error) {
	if err := rec.Validate(); err != nil {
		return nil, err
	}
	switch rec.Kind {
	case KindMeta:
		return json.Marshal(metaWire{
			Kind:      rec.Kind,
			TS:        rec.TS,
			Schema:    rec.Meta.Schema,
			ID:        rec.Meta.ID,
			Title:     rec.Meta.Title,
			Workdir:   rec.Meta.Workdir,
			Model:     rec.Meta.Model,
			Shell:     rec.Meta.Shell,
			Parent:    rec.Meta.Parent,
			Depth:     rec.Meta.Depth,
			Agent:     rec.Meta.Agent,
			CreatedAt: rec.Meta.CreatedAt,
		})
	case KindUser:
		return json.Marshal(userWire{Kind: rec.Kind, TS: rec.TS, Text: rec.User.Text})
	case KindModel:
		calls := rec.Model.ToolCalls
		if calls == nil {
			calls = []ToolCall{}
		}
		return json.Marshal(modelEncodeWire{Kind: rec.Kind, TS: rec.TS, Text: rec.Model.Text, Reasoning: rec.Model.Reasoning, ToolCalls: calls, Usage: rec.Model.Usage})
	case KindTool:
		return json.Marshal(toolWire{
			Kind:       rec.Kind,
			TS:         rec.TS,
			CallID:     rec.Tool.CallID,
			Name:       rec.Tool.Name,
			Content:    rec.Tool.Content,
			IsError:    rec.Tool.IsError,
			DurationMs: rec.Tool.DurationMs,
		})
	case KindCompaction:
		readFiles := rec.Compaction.ReadFiles
		if readFiles == nil {
			readFiles = []string{}
		}
		modifiedFiles := rec.Compaction.ModifiedFiles
		if modifiedFiles == nil {
			modifiedFiles = []string{}
		}
		return json.Marshal(compactionWire{
			Kind:          rec.Kind,
			TS:            rec.TS,
			ID:            rec.Compaction.ID,
			Trigger:       rec.Compaction.Trigger,
			Summary:       rec.Compaction.Summary,
			FirstKept:     rec.Compaction.FirstKept,
			TokensBefore:  rec.Compaction.TokensBefore,
			ReadFiles:     readFiles,
			ModifiedFiles: modifiedFiles,
		})
	case KindSystem:
		switch rec.System.Variant {
		case SystemCompactRequest:
			return json.Marshal(systemCompactWire{Kind: rec.Kind, TS: rec.TS, Variant: rec.System.Variant, Instructions: rec.System.Instructions})
		case SystemSubagentResult:
			result := rec.System.Result
			return json.Marshal(systemSubagentWire{
				Kind:      rec.Kind,
				TS:        rec.TS,
				Variant:   rec.System.Variant,
				Child:     result.Child,
				ResultSeq: result.ResultSeq,
				Agent:     result.Agent,
				Title:     result.Title,
				Status:    result.Status,
				Content:   result.Content,
				Bytes:     result.Bytes,
			})
		case SystemError, SystemInterrupted, SystemCanceled:
			return json.Marshal(systemMessageWire{Kind: rec.Kind, TS: rec.TS, Variant: rec.System.Variant, Message: rec.System.Message})
		}
	}
	return nil, fmt.Errorf("unknown record kind %q", string(rec.Kind))
}

func (r Record) MarshalJSON() ([]byte, error) {
	return Encode(r)
}

func (r *Record) UnmarshalJSON(data []byte) error {
	decoded, err := Decode(data)
	if err != nil {
		return err
	}
	*r = decoded
	return nil
}
