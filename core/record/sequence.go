package record

import (
	"fmt"
	"slices"
)

type SequenceValidator struct {
	pendingOrder []ToolCall
	pending      map[string]string
	openRun      string
}

func NewSequenceValidator() *SequenceValidator {
	return &SequenceValidator{pending: map[string]string{}}
}

func (v SequenceValidator) Clone() SequenceValidator {
	out := SequenceValidator{
		openRun: v.openRun,
	}
	if len(v.pending) > 0 {
		out.pending = make(map[string]string, len(v.pending))
		for id, name := range v.pending {
			out.pending[id] = name
		}
		out.pendingOrder = slices.Clone(v.pendingOrder)
	}
	return out
}

func (v *SequenceValidator) PendingToolCalls() []ToolCall {
	if len(v.pending) == 0 {
		return nil
	}
	out := make([]ToolCall, 0, len(v.pending))
	for _, call := range v.pendingOrder {
		if _, ok := v.pending[call.ID]; ok {
			out = append(out, call)
		}
	}
	return out
}

func (v *SequenceValidator) HasOpenRun() bool {
	return v.openRun != ""
}

func (v *SequenceValidator) Apply(rec Record) error {
	if err := rec.Validate(); err != nil {
		return err
	}
	if rec.Kind == KindTool {
		if len(v.pending) == 0 {
			return fmt.Errorf("tool record for call_id %q has no pending tool call", rec.Tool.CallID)
		}
		name, ok := v.pending[rec.Tool.CallID]
		if !ok {
			return fmt.Errorf("tool record for call_id %q does not match a pending tool call", rec.Tool.CallID)
		}
		if rec.Tool.Name != name {
			return fmt.Errorf("tool record for call_id %q has name %q, want %q", rec.Tool.CallID, rec.Tool.Name, name)
		}
		delete(v.pending, rec.Tool.CallID)
		if len(v.pending) == 0 {
			v.pendingOrder = nil
		}
		return nil
	}
	if len(v.pending) > 0 {
		return fmt.Errorf("record kind %q is not allowed while %d tool call(s) are pending", rec.Kind, len(v.pending))
	}
	if rec.Kind == KindModel && len(rec.Model.ToolCalls) > 0 {
		pending := make(map[string]string, len(rec.Model.ToolCalls))
		for _, call := range rec.Model.ToolCalls {
			pending[call.ID] = call.Name
		}
		v.pending = pending
		v.pendingOrder = slices.Clone(rec.Model.ToolCalls)
	}
	v.advanceRunState(rec)
	return nil
}

func (v *SequenceValidator) advanceRunState(rec Record) {
	if v.openRun == "" {
		switch rec.Kind {
		case KindUser:
			v.openRun = "chat"
		case KindSystem:
			if rec.System == nil {
				return
			}
			switch rec.System.Variant {
			case SystemCompactRequest:
				v.openRun = "compact"
			case SystemNote:
				v.openRun = "chat"
			case SystemError, SystemInterrupted, SystemCanceled:
			}
		case KindModel, KindTool, KindCompaction:
		}
		return
	}
	if v.openRun == "compact" {
		switch rec.Kind {
		case KindCompaction:
			v.openRun = ""
		case KindSystem:
			if rec.System != nil {
				switch rec.System.Variant {
				case SystemError, SystemInterrupted, SystemCanceled:
					v.openRun = ""
				case SystemCompactRequest, SystemNote:
				}
			}
		case KindUser, KindModel, KindTool:
		}
		return
	}
	switch rec.Kind {
	case KindModel:
		if rec.Model != nil && len(rec.Model.ToolCalls) == 0 {
			v.openRun = ""
		}
	case KindSystem:
		if rec.System != nil {
			switch rec.System.Variant {
			case SystemError, SystemInterrupted, SystemCanceled:
				v.openRun = ""
			case SystemCompactRequest, SystemNote:
			}
		}
	case KindUser, KindTool, KindCompaction:
	}
}
