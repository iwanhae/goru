import { errorMessage } from './errors.ts';
import { applyIfNewest, type RequestSequence } from './workspace.ts';
import type { SessionListRefresh, SessionSummary } from './types.ts';

export interface SessionListRefreshContext {
  sequence: RequestSequence;
  appliedSessions: () => SessionSummary[];
  applySessions: (sessions: SessionSummary[]) => void;
}

export async function refreshSessionList(
  context: SessionListRefreshContext,
  load: (signal?: AbortSignal) => Promise<SessionSummary[]>,
  signal?: AbortSignal,
): Promise<SessionListRefresh> {
  const ticket = context.sequence.next();
  try {
    const list = await load(signal);
    const outcome = await applyIfNewest(context.sequence, ticket, list, (next) => {
      context.applySessions(next);
    });
    return {
      ok: true,
      sessions: outcome.status === 'applied' ? outcome.value : context.appliedSessions(),
    };
  } catch (err) {
    if (context.sequence.isCurrent(ticket)) {
      return { ok: false, reason: errorMessage(err) };
    }
    return { ok: true, sessions: context.appliedSessions() };
  }
}
