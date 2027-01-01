package record

import "fmt"

type SequenceValidator struct {
	pending map[string]string
}

func NewSequenceValidator() *SequenceValidator {
	return &SequenceValidator{pending: map[string]string{}}
}

func (v SequenceValidator) Clone() SequenceValidator {
	if len(v.pending) == 0 {
		return SequenceValidator{}
	}
	pending := make(map[string]string, len(v.pending))
	for id, name := range v.pending {
		pending[id] = name
	}
	return SequenceValidator{pending: pending}
}

func (v *SequenceValidator) Apply(rec Record) error {
	if err := rec.Validate(); err != nil {
		return err
	}
	if rec.Kind == KindMeta {
		return nil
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
	}
	return nil
}
