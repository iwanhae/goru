import { errorMessage } from './errors.ts';
import { applyRecords } from './recordProjection.ts';
import { INITIAL_DETAIL_REVISION, type DetailRevision } from './detailFreshness.ts';
import { createCancelTracker } from './streamCancel.ts';
import { createSubmissionStore } from './streamSubmissions.ts';
import {
  appendErrorMessage,
  createInitialTimelineState,
  finalizeStream,
  reduceAgentEvent,
  setRunStatus,
} from './timeline.ts';
import { runStatusFromRun, timelineFromDetail } from './timelineFromDetail.ts';
import { failureText } from './timelineItems.ts';
import type {
  AcceptedInput,
  ContextWindowUpdate,
  QueuedInput,
  Record as SessionRecord,
  RunView,
  SessionDetail,
  SessionEvent,
  TimelineState,
} from './types.ts';
import type { SendChatContext, StreamController, StreamControllerDeps } from './streamTypes.ts';

export type { SendChatContext, StreamController, StreamControllerDeps } from './streamTypes.ts';

interface Subscription {
  sessionId: string;
  revision: DetailRevision;
  close: () => void;
}

interface SnapshotWaiter {
  promise: Promise<void>;
  resolve: () => void;
}

const COMPACT_COMMAND = /^\/compact(?:\s+([\s\S]+))?$/i;
const NOTHING_TO_COMPACT = 'Nothing to compact yet: send a message first.';

export function createStreamController(deps: StreamControllerDeps): StreamController {
  let timeline = createInitialTimelineState();
  let sessionId: string | null = null;
  let subscription: Subscription | null = null;
  let snapshotWaiter: SnapshotWaiter | null = null;
  let activeRun: RunView | undefined;
  let defaultMaxSteps = 0;
  let runVersion = 0;
  let snapshotVersion = 0;
  let recordVersion = 0;
  const recentUserRecords: Array<{ version: number; text: string }> = [];
  const retiredQueuedIds = new Set<string>();
  const submissions = createSubmissionStore();

  const now = (): number => deps.now?.() ?? Date.now();
  const commit = (next: TimelineState) => {
    if (next === timeline) return;
    timeline = next;
    deps.commit(next);
  };
  const update = (reduce: (prev: TimelineState) => TimelineState) => commit(reduce(timeline));
  const reportError = (error: string | undefined) => {
    update((prev) => appendErrorMessage(prev, failureText(error)));
  };
  const idle = (): boolean =>
    timeline.status === 'idle' && !activeRun && timeline.queuedInputs.length === 0;
  const activeWork = (): boolean =>
    timeline.status === 'running' || activeRun !== undefined || timeline.queuedInputs.length > 0;

  const clearQueuedInputs = (target: string) => {
    if (sessionId !== null && sessionId !== target) return;
    update((prev) => {
      for (const item of prev.queuedInputs) retiredQueuedIds.add(item.id);
      return { ...prev, queuedInputs: [] };
    });
  };

  const cancelTracker = createCancelTracker({
    cancelSession: (id) => deps.cancelSession(id),
    reportError: (text) => reportError(text),
    currentSession: () => sessionId,
    activeWork,
    activeRunId: () => activeRun?.id ?? null,
    hasPendingPost: (target) => submissions.hasPendingPost(target),
    settleUnposted: (target) => submissions.settleUnposted(target),
    clearQueuedInputs,
    markCancelAfterPost: (target) => submissions.markCancelAfterPost(target),
  });

  const settleIdleWaiters = () => {
    submissions.settleIdleWaiters(sessionId, idle(), runVersion, snapshotVersion);
  };

  const applyAcceptedInput = (
    target: string,
    accepted: AcceptedInput,
    recordVersionBeforePost: number,
  ) => {
    if (sessionId !== target) return;
    if (accepted.state === 'queued') {
      if (
        recentUserRecords.some(
          (item) => item.version > recordVersionBeforePost && item.text === accepted.text,
        )
      ) {
        retiredQueuedIds.add(accepted.id);
      }
      update((prev) => {
        if (prev.queuedInputs.some((item) => item.id === accepted.id)) return prev;
        if (retiredQueuedIds.has(accepted.id)) return prev;
        const input: QueuedInput = {
          id: accepted.id,
          kind: accepted.kind,
          text: accepted.text,
          seq: accepted.seq,
        };
        return { ...prev, queuedInputs: [...prev.queuedInputs, input] };
      });
      return;
    }
    update((prev) => {
      if (!prev.queuedInputs.some((item) => item.id === accepted.id)) return prev;
      retiredQueuedIds.add(accepted.id);
      return {
        ...prev,
        queuedInputs: prev.queuedInputs.filter((item) => item.id !== accepted.id),
      };
    });
  };

  const applyDetail = (detail: SessionDetail) => {
    cancelTracker.clear();
    activeRun = detail.active_run;
    const next = timelineFromDetail(detail, now(), defaultMaxSteps);
    const nextIds = new Set(next.queuedInputs.map((item) => item.id));
    for (const item of timeline.queuedInputs) {
      if (!nextIds.has(item.id)) retiredQueuedIds.add(item.id);
    }
    commit(next);
  };

  const closeStream = () => {
    const current = subscription;
    subscription = null;
    current?.close();
    const ready = snapshotWaiter;
    snapshotWaiter = null;
    ready?.resolve();
  };

  const handleSnapshot = (detail: SessionDetail, revision: DetailRevision) => {
    sessionId = detail.id;
    snapshotVersion += 1;
    applyDetail(detail);
    settleIdleWaiters();
    deps.onSnapshotDetail?.(detail, revision);
    const ready = snapshotWaiter;
    snapshotWaiter = null;
    ready?.resolve();
  };

  const handleRecord = (record: SessionRecord) => {
    recordVersion += 1;
    if (record.kind === 'user') {
      recentUserRecords.push({ version: recordVersion, text: record.text });
      if (recentUserRecords.length > 64) recentUserRecords.shift();
    }
    update((prev) => {
      let next = applyRecords(prev, [record], now());
      if (record.kind === 'user') {
        const index = next.queuedInputs.findIndex(
          (item) => item.kind === 'chat' && item.text === record.text,
        );
        if (index >= 0) {
          const removed = next.queuedInputs[index];
          retiredQueuedIds.add(removed.id);
          next = {
            ...next,
            queuedInputs: next.queuedInputs.filter((_, itemIndex) => itemIndex !== index),
          };
        }
      }
      return next;
    });
  };

  const handleRun = (event: SessionEvent & { type: 'run' }) => {
    activeRun = event.run;
    runVersion += 1;
    cancelTracker.onRun(activeRun?.id ?? null);
    update((prev) => {
      let next: TimelineState = { ...prev, status: activeRun ? 'running' : 'idle' };
      next = setRunStatus(next, runStatusFromRun(activeRun, now(), defaultMaxSteps));
      if (!activeRun) next = finalizeStream(next, now());
      return next;
    });
    settleIdleWaiters();
  };

  const handleMailbox = (queuedInputs: QueuedInput[]) => {
    update((prev) => {
      const nextIds = new Set(queuedInputs.map((item) => item.id));
      for (const item of prev.queuedInputs) {
        if (!nextIds.has(item.id)) retiredQueuedIds.add(item.id);
      }
      return { ...prev, queuedInputs };
    });
    settleIdleWaiters();
  };

  const handleAgent = (event: SessionEvent & { type: 'agent' }) => {
    const runId = event.run?.id ?? activeRun?.id ?? null;
    if (event.event.type === 'error') {
      const text = failureText(event.event.error);
      if (cancelTracker.swallowAgentError(text, runId)) {
        commit(finalizeStream(timeline, now()));
        return;
      }
    }
    const result = reduceAgentEvent(timeline, event.event, {
      now: now(),
      defaultMaxSteps,
    });
    commit(result.state);
    if (result.contextWindowUpdate) {
      const updatePayload: ContextWindowUpdate = result.contextWindowUpdate;
      if (sessionId) deps.onContextWindow?.(sessionId, updatePayload);
      for (const submission of submissions.all()) {
        if (submission.sessionId === sessionId) {
          submission.ctx.onContextWindow(updatePayload);
        }
      }
    }
  };

  const handleEvent = (event: SessionEvent, revision: DetailRevision) => {
    switch (event.type) {
      case 'snapshot':
        handleSnapshot(event.session, revision);
        break;
      case 'record':
        handleRecord(event.record);
        break;
      case 'run':
        handleRun(event);
        break;
      case 'mailbox':
        handleMailbox(event.queued_inputs);
        break;
      case 'agent':
        handleAgent(event);
        break;
      default:
        break;
    }
  };

  const openStream = (id: string): Promise<void> => {
    if (subscription?.sessionId === id) {
      return snapshotWaiter?.promise ?? Promise.resolve();
    }
    closeStream();
    sessionId = id;
    const revision = deps.captureDetailRevision?.(id) ?? INITIAL_DETAIL_REVISION;
    const entry: Subscription = { sessionId: id, revision, close: () => undefined };
    subscription = entry;
    let resolveReady: () => void = () => undefined;
    const promise = new Promise<void>((resolve) => {
      resolveReady = resolve;
    });
    snapshotWaiter = { promise, resolve: resolveReady };
    entry.close = deps.subscribeSession(
      id,
      (event) => {
        if (subscription !== entry) return;
        handleEvent(event, entry.revision);
      },
      () => undefined,
    );
    return promise;
  };

  const startInput = async (
    ctx: SendChatContext,
    start: (sessionId: string) => Promise<AcceptedInput>,
    onBeforeStart?: () => void,
  ): Promise<void> => {
    defaultMaxSteps = ctx.maxSteps;
    const submission = submissions.add(ctx.sessionId, ctx);
    try {
      const targetOrNull = submission.sessionId ?? await Promise.race([
        ctx.ensureSession(),
        submission.done.then(() => null),
      ]);
      if (!targetOrNull || submission.canceled || submission.settled) return;
      const target = targetOrNull;
      submission.sessionId = target;
      const opened = openStream(target);
      const ready = await Promise.race([
        opened.then(() => true),
        submission.done.then(() => false),
      ]);
      if (!ready || submission.canceled || submission.settled) return;
      onBeforeStart?.();
      submission.posted = true;
      submission.baseRunVersion = runVersion;
      const recordVersionBeforePost = recordVersion;
      const acceptedOrNull = await Promise.race([
        start(target),
        submission.done.then(() => null),
      ]);
      if (!acceptedOrNull || submission.canceled || submission.settled) return;
      submission.accepted = true;
      submission.baseSnapshotVersion = snapshotVersion;
      applyAcceptedInput(target, acceptedOrNull, recordVersionBeforePost);
      if (submission.cancelAfterPost) {
        submission.cancelAfterPost = false;
        void cancelTracker.cancel(target);
      }
      settleIdleWaiters();
    } catch (err) {
      if (submission.settled) return;
      if (submission.canceled) {
        submissions.settle(submission);
        return;
      }
      const text = errorMessage(err);
      if (cancelTracker.swallowAgentError(text, activeRun?.id ?? null)) {
        submissions.settle(submission);
        return;
      }
      reportError(text);
      submissions.settle(submission);
    }
  };

  const compact = async (instructions: string | undefined, ctx: SendChatContext): Promise<void> => {
    if (!ctx.sessionId) {
      reportError(NOTHING_TO_COMPACT);
      return;
    }
    await startInput(ctx, (target) => deps.startCompact(target, instructions));
  };

  const send = async (text: string, ctx: SendChatContext): Promise<void> => {
    const compactCommand = text.match(COMPACT_COMMAND);
    if (compactCommand) {
      await compact(compactCommand[1]?.trim() || undefined, ctx);
      return;
    }
    await startInput(
      ctx,
      (target) => deps.startChat(target, text),
      () => ctx.onBeforeSend?.(),
    );
  };

  const loadSession = (detail: SessionDetail) => {
    submissions.settleOthers(detail.id);
    cancelTracker.clear();
    retiredQueuedIds.clear();
    recentUserRecords.length = 0;
    sessionId = detail.id;
    applyDetail(detail);
    void openStream(detail.id);
  };

  const syncSession = (detail: SessionDetail) => {
    if (activeWork() || submissions.size() > 0 || detail.id !== sessionId) return;
    applyDetail(detail);
  };

  const reset = () => {
    closeStream();
    sessionId = null;
    activeRun = undefined;
    retiredQueuedIds.clear();
    recentUserRecords.length = 0;
    cancelTracker.clear();
    submissions.settleAll();
    commit(createInitialTimelineState());
  };

  const dispose = () => {
    closeStream();
    sessionId = null;
    retiredQueuedIds.clear();
    recentUserRecords.length = 0;
    cancelTracker.clear();
    submissions.settleAll(false);
  };

  return { send, compact, cancel: cancelTracker.cancel, loadSession, syncSession, reset, dispose };
}
