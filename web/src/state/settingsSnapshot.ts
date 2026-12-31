import type { SettingsChangeKind, SettingsSnapshot } from './types.ts';

export interface SnapshotApplyEffects {
  setSnapshot: (snapshot: SettingsSnapshot) => void;
  clearStale: () => void;
  onChanged: (kind: SettingsChangeKind) => void;
}

export function acceptSnapshotRevision(currentRevision: number | null, nextRevision: number): boolean {
  return currentRevision === null || nextRevision >= currentRevision;
}

export class SnapshotGate {
  private revision: number | null = null;

  accept(
    next: SettingsSnapshot,
    kind: SettingsChangeKind | undefined,
    effects: SnapshotApplyEffects,
  ): boolean {
    if (!acceptSnapshotRevision(this.revision, next.revision)) return false;
    this.revision = next.revision;
    effects.setSnapshot(next);
    effects.clearStale();
    if (kind) effects.onChanged(kind);
    return true;
  }
}
