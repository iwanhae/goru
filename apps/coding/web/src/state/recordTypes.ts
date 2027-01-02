export type SessionStatus = 'running' | 'idle';

export interface SessionSummary {
  id: string;
  title: string;
  workdir?: string;
  model?: string;
  shell: string;
  created_at: string;
  updated_at: string;
  parent_id?: string;
  agent?: string;
  status?: SessionStatus;
}

export type SessionListRefresh =
  | { ok: true; sessions: SessionSummary[] }
  | { ok: false; reason: string };

export interface StoredToolCall {
  id: string;
  name: string;
  arguments: string;
}

export interface Usage {
  prompt_tokens?: number;
  completion_tokens?: number;
  total_tokens?: number;
}

export type SubagentResultStatus = 'completed' | 'failed' | 'canceled' | 'interrupted';

interface RecordBase {
  ts: string;
}

export interface MetaRecord extends RecordBase {
  kind: 'meta';
  schema?: number;
  id: string;
  title: string;
  workdir?: string;
  model?: string;
  shell?: string;
  parent?: string;
  depth?: number;
  agent?: string;
  created_at: string;
}

export interface UserRecord extends RecordBase {
  kind: 'user';
  text: string;
}

export interface ModelRecord extends RecordBase {
  kind: 'model';
  text?: string;
  reasoning?: string;
  tool_calls?: StoredToolCall[];
  usage?: Usage;
}

export interface ToolRecord extends RecordBase {
  kind: 'tool';
  call_id: string;
  name: string;
  content?: string;
  is_error?: boolean;
  duration_ms?: number;
}

export interface CompactionRecord extends RecordBase {
  kind: 'compaction';
  id: string;
  trigger: string;
  summary: string;
  first_kept: number;
  tokens_before: number;
  read_files?: string[];
  modified_files?: string[];
}

export interface CompactRequestRecord extends RecordBase {
  kind: 'system';
  variant: 'compact_request';
  instructions?: string;
}

export interface SubagentResultRecord extends RecordBase {
  kind: 'system';
  variant: 'subagent_result';
  child: string;
  result_seq: number;
  agent?: string;
  title?: string;
  status: SubagentResultStatus;
  content?: string;
  bytes?: number;
}

export interface SystemMessageRecord extends RecordBase {
  kind: 'system';
  variant: 'note' | 'error' | 'interrupted' | 'canceled';
  message?: string;
}

export type Record =
  | MetaRecord
  | UserRecord
  | ModelRecord
  | ToolRecord
  | CompactionRecord
  | CompactRequestRecord
  | SubagentResultRecord
  | SystemMessageRecord;

export interface RunToolInFlight {
  tool?: string;
  arguments?: string;
  started_at?: string;
}

export type RunKind = 'chat' | 'compact' | 'child' | 'wake';

export interface RunView {
  id: string;
  kind: RunKind;
  step?: number;
  max_steps?: number;
  activity?: string;
  latest?: string;
  in_flight?: RunToolInFlight;
  trace?: unknown[];
  started_at?: string;
}

export interface QueuedInput {
  id: string;
  kind: 'chat' | 'compact';
  text: string;
  seq: number;
}

export interface AcceptedInput {
  id: string;
  kind: 'chat' | 'compact';
  text: string;
  seq: number;
  state: 'running' | 'queued';
}

export interface SessionDetail {
  id: string;
  title: string;
  workdir?: string;
  model?: string;
  shell: string;
  context_window: number;
  context_window_default?: boolean;
  created_at: string;
  updated_at: string;
  parent_id?: string;
  agent?: string;
  status: SessionStatus;
  records: Record[];
  active_run?: RunView;
  queued_inputs: QueuedInput[];
}

export interface StepFields {
  step?: number;
  max_steps?: number;
}

export interface ToolCallFields {
  tool_call_id?: string;
  tool_name?: string;
}

export interface ContextUsageFields {
  usage?: Usage;
  context_tokens?: number;
  context_window?: number;
  context_window_default?: boolean;
}

export type AgentEvent =
  | ({ type: 'step_start' } & StepFields)
  | ({ type: 'reasoning_delta' | 'assistant_delta'; text?: string })
  | ({ type: 'tool_call'; arguments?: string } & ToolCallFields)
  | ({ type: 'tool_output_delta'; output?: string } & ToolCallFields)
  | ({
      type: 'tool_result';
      output?: string;
      is_error?: boolean;
      duration_ms?: number;
    } & ToolCallFields)
  | ({ type: 'usage' } & ContextUsageFields)
  | { type: 'compaction_start' }
  | { type: 'compaction_end' }
  | { type: 'done' }
  | { type: 'error'; error?: string };

export type SessionEvent =
  | { type: 'snapshot'; session: SessionDetail }
  | { type: 'record'; record: Record }
  | { type: 'run'; run?: RunView }
  | { type: 'mailbox'; queued_inputs: QueuedInput[] }
  | { type: 'agent'; run?: RunView; event: AgentEvent };
