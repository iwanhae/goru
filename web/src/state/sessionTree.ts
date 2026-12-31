import type { SessionStatus, SessionSummary } from './types.ts';

export interface SessionTreeNode {
  session: SessionSummary;
  parentId?: string;
  depth: number;
  status: SessionStatus;
  children: SessionTreeNode[];
}

export interface SessionTree {
  roots: SessionTreeNode[];
  flattened: SessionTreeNode[];
  byId: Map<string, SessionTreeNode>;
}

const STATUS_RANK: Record<SessionStatus, number> = {
  idle: 0,
  queued: 1,
  running: 2,
};

export function sessionStatus(session: Pick<SessionSummary, 'status'>): SessionStatus {
  return session.status ?? 'idle';
}

function timestampOf(value: string): number {
  const parsed = Date.parse(value);
  return Number.isFinite(parsed) ? parsed : 0;
}

function compareSummaries(a: SessionSummary, b: SessionSummary): number {
  const updated = timestampOf(b.updated_at) - timestampOf(a.updated_at);
  if (updated !== 0) return updated;
  const created = timestampOf(b.created_at) - timestampOf(a.created_at);
  if (created !== 0) return created;
  return a.id.localeCompare(b.id);
}

function worstStatus(statuses: SessionStatus[]): SessionStatus {
  let result: SessionStatus = 'idle';
  for (const status of statuses) {
    if (STATUS_RANK[status] > STATUS_RANK[result]) result = status;
  }
  return result;
}

export function buildSessionTree(sessions: SessionSummary[]): SessionTree {
  const sorted = [...sessions].sort(compareSummaries);
  const ids = new Set(sorted.map((session) => session.id));
  const childrenOf = new Map<string, SessionSummary[]>();
  const roots: SessionSummary[] = [];

  for (const session of sorted) {
    const parentId = session.parent_id;
    const attached = Boolean(parentId && parentId !== session.id && ids.has(parentId));
    if (!attached || !parentId) {
      roots.push(session);
      continue;
    }
    const siblings = childrenOf.get(parentId);
    if (siblings) siblings.push(session);
    else childrenOf.set(parentId, [session]);
  }

  const byId = new Map<string, SessionTreeNode>();
  const flattened: SessionTreeNode[] = [];

  const buildNode = (
    session: SessionSummary,
    depth: number,
    attachedParentId: string | undefined,
    visited: Set<string>,
  ): SessionTreeNode => {
    visited.add(session.id);
    const children = (childrenOf.get(session.id) ?? [])
      .filter((child) => !visited.has(child.id))
      .map((child) => buildNode(child, depth + 1, session.id, visited));
    const status = worstStatus([sessionStatus(session), ...children.map((child) => child.status)]);
    const node: SessionTreeNode = {
      session,
      parentId: attachedParentId,
      depth,
      status,
      children,
    };
    byId.set(session.id, node);
    return node;
  };

  const visited = new Set<string>();
  const rootNodes: SessionTreeNode[] = [];
  for (const session of roots) {
    if (visited.has(session.id)) continue;
    rootNodes.push(buildNode(session, 0, undefined, visited));
  }
  for (const session of sorted) {
    if (visited.has(session.id)) continue;
    rootNodes.push(buildNode(session, 0, undefined, visited));
  }

  const collect = (node: SessionTreeNode): void => {
    flattened.push(node);
    for (const child of node.children) collect(child);
  };
  for (const root of rootNodes) collect(root);

  return { roots: rootNodes, flattened, byId };
}

export function ancestorIds(tree: SessionTree, sessionId: string): string[] {
  const ancestors: string[] = [];
  const seen = new Set<string>();
  let current = tree.byId.get(sessionId)?.parentId;
  while (current && !seen.has(current)) {
    ancestors.push(current);
    seen.add(current);
    current = tree.byId.get(current)?.parentId;
  }
  return ancestors;
}

export function visibleSessionNodes(
  tree: SessionTree,
  collapsed: ReadonlySet<string>,
): SessionTreeNode[] {
  if (collapsed.size === 0) return tree.flattened;
  return tree.flattened.filter(
    (node) => !ancestorIds(tree, node.session.id).some((id) => collapsed.has(id)),
  );
}
