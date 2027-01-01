package runtime

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"goru/internal/record"
)

func (r *Runtime) recoverSessions() error {
	r.mu.Lock()
	defer r.mu.Unlock()

	ids := make([]string, 0, len(r.sessions))
	for id := range r.sessions {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	for _, id := range ids {
		sess := r.sessions[id]
		content := record.NotRunToolContent("interrupted by restart")
		for _, call := range unansweredToolCalls(sess.records) {
			rec := record.Record{
				Kind: record.KindTool,
				TS:   time.Now().UTC(),
				Tool: &record.Tool{
					CallID:  call.ID,
					Name:    call.Name,
					Content: content,
					IsError: true,
				},
			}
			if _, _, err := r.appendRecordLocked(sess, rec); err != nil {
				return err
			}
		}
	}

	for _, id := range ids {
		sess := r.sessions[id]
		open, _ := analyzeRuns(sess.records)
		if open == "" {
			continue
		}
		rec := systemMessageRecord(record.SystemInterrupted, "run interrupted by restart", time.Now().UTC())
		if _, _, err := r.appendRecordLocked(sess, rec); err != nil {
			return err
		}
	}

	enqueueOrder := slices.Clone(ids)
	slices.SortFunc(enqueueOrder, func(a, b string) int {
		sa, sb := r.sessions[a], r.sessions[b]
		return cmp.Or(
			cmp.Compare(sb.meta.Depth, sa.meta.Depth),
			strings.Compare(a, b),
		)
	})
	for _, id := range enqueueOrder {
		sess := r.sessions[id]
		if sess.deleting {
			continue
		}
		r.enqueueUndeliveredChildResultsLocked(sess)
	}

	for _, id := range ids {
		sess := r.sessions[id]
		if sess.deleting {
			continue
		}
		if err := r.startNextLocked(sess); err != nil {
			return err
		}
	}
	return nil
}
