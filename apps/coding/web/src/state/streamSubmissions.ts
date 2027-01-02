import type { SendChatContext } from './streamTypes.ts';

export interface Submission {
  sessionId: string | null;
  ctx: SendChatContext;
  posted: boolean;
  accepted: boolean;
  canceled: boolean;
  settled: boolean;
  cancelAfterPost: boolean;
  baseRunVersion: number;
  baseSnapshotVersion: number;
  done: Promise<void>;
  resolve: () => void;
}

export interface SubmissionStore {
  add(sessionId: string | null, ctx: SendChatContext): Submission;
  all(): Submission[];
  size(): number;
  settle(submission: Submission, complete?: boolean): void;
  settleOthers(keepSessionId: string): void;
  settleAll(complete?: boolean): void;
  settleUnposted(target: string | null): void;
  hasPendingPost(target: string): boolean;
  markCancelAfterPost(target: string): void;
  settleIdleWaiters(
    sessionId: string | null,
    idle: boolean,
    runVersion: number,
    snapshotVersion: number,
  ): void;
}

export function createSubmissionStore(): SubmissionStore {
  const submissions = new Set<Submission>();

  const settle = (submission: Submission, complete = true) => {
    if (submission.settled) return;
    submission.settled = true;
    submissions.delete(submission);
    submission.resolve();
    if (complete) void submission.ctx.onComplete().catch(() => undefined);
  };

  return {
    add(sessionId, ctx) {
      let resolveDone: () => void = () => undefined;
      const done = new Promise<void>((resolve) => {
        resolveDone = resolve;
      });
      const submission: Submission = {
        sessionId,
        ctx,
        posted: false,
        accepted: false,
        canceled: false,
        settled: false,
        cancelAfterPost: false,
        baseRunVersion: 0,
        baseSnapshotVersion: 0,
        done,
        resolve: resolveDone,
      };
      submissions.add(submission);
      return submission;
    },
    all: () => [...submissions],
    size: () => submissions.size,
    settle,
    settleOthers(keepSessionId) {
      for (const submission of [...submissions]) {
        if (submission.sessionId !== keepSessionId) settle(submission);
      }
    },
    settleAll(complete = true) {
      for (const submission of [...submissions]) settle(submission, complete);
    },
    settleUnposted(target) {
      for (const submission of [...submissions]) {
        if (submission.posted || submission.accepted) continue;
        if (target === null || submission.sessionId === null || submission.sessionId === target) {
          submission.canceled = true;
          settle(submission);
        }
      }
    },
    hasPendingPost(target) {
      return [...submissions].some(
        (submission) =>
          submission.posted &&
          !submission.accepted &&
          !submission.settled &&
          submission.sessionId === target,
      );
    },
    markCancelAfterPost(target) {
      for (const submission of submissions) {
        if (submission.posted && !submission.accepted && submission.sessionId === target) {
          submission.cancelAfterPost = true;
        }
      }
    },
    settleIdleWaiters(currentSessionId, idle, runVersion, snapshotVersion) {
      if (!idle) return;
      for (const submission of [...submissions]) {
        if (submission.settled || !submission.accepted || submission.sessionId !== currentSessionId) {
          continue;
        }
        if (
          runVersion > submission.baseRunVersion ||
          snapshotVersion > submission.baseSnapshotVersion
        ) {
          settle(submission);
        }
      }
    },
  };
}
