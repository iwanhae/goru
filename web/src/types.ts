export interface Config {
  model: string;
  base_url: string;
  workdir: string;
  tools: string[];
  max_steps: number;
}

export interface AgentEvent {
  type:
    | 'step_start'
    | 'reasoning_delta'
    | 'assistant_delta'
    | 'tool_call'
    | 'tool_output_delta'
    | 'tool_result'
    | 'done'
    | 'error';
  step?: number;
  max_steps?: number;
  text?: string;
  tool_call_id?: string;
  tool_name?: string;
  arguments?: string;
  output?: string;
  is_error?: boolean;
  duration_ms?: number;
  error?: string;
}

export interface UserItem {
  id: string;
  kind: 'user';
  text: string;
}

export interface ThinkingItem {
  id: string;
  kind: 'thinking';
  text: string;
  active: boolean;
  startedAt: number;
  endedAt?: number;
}

export interface AssistantItem {
  id: string;
  kind: 'assistant';
  text: string;
  streaming: boolean;
}

export interface ToolItem {
  id: string;
  kind: 'tool';
  toolCallId: string;
  toolName: string;
  arguments: string;
  output: string;
  status: 'running' | 'ok' | 'error';
  durationMs?: number;
  startedAt: number;
}

export interface ErrorItem {
  id: string;
  kind: 'error';
  text: string;
}

export type TimelineItem =
  | UserItem
  | ThinkingItem
  | AssistantItem
  | ToolItem
  | ErrorItem;

export interface RunStatus {
  step: number;
  maxSteps: number;
  phase: 'model' | 'tool';
  toolName?: string;
  startedAt: number;
}
