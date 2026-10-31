// Shapes of the control API (docs/api.md).

export type Headers = Record<string, string[]>;

export interface Message {
  method?: string;
  url?: string;
  status?: number;
  headers: Headers;
  body: string;
  body_base64?: string;
  body_size: number;
  truncated: boolean;
  content_type: string;
}

export interface FlowSummary {
  id: string;
  seq: number;
  start: string;
  duration_ms: number;
  method: string;
  url: string;
  host: string;
  path: string;
  status: number;
  actions: string[];
  rules: string[];
  error: string;
  state: 'active' | 'held' | 'done';
  content_type: string;
}

export interface FlowDetail extends FlowSummary {
  request: Message | null;
  response: Message | null;
  original_request: Message | null;
  original_response: Message | null;
}

export type Phase = 'request' | 'response';

export interface Held {
  id: string;
  flow_id: string;
  phase: Phase;
  rule: string;
  since: string;
  deadline: string;
  method: string;
  url: string;
  status: number;
  edited: boolean;
}

export interface HeldDetail extends Held {
  message: Message;
  request?: Message;
}

export type MockKind = 'response' | 'request' | 'pause';
export type PausePhase = 'request' | 'response' | 'both';

export interface Mock {
  id: string;
  enabled: boolean;
  kind: MockKind;
  label: string;
  method: string;
  host: string;
  path: string;
  status?: number;
  headers?: Record<string, string>;
  remove_headers?: string[];
  body: string | null;
  phase?: PausePhase;
  hits: number;
}

export type MockInput = Partial<Omit<Mock, 'id' | 'hits'>>;

export interface Status {
  version: string;
  started_at: string;
  mode: string;
  proxy_addr: string;
  upstream: string;
  pending: number;
  flows: number;
  watching: string[];
  mocks_total: number;
  mocks_enabled: number;
  ports_held_by?: string;
  /** Hosts whose clients refused mock's certificate (pinned apps, VPN clients). */
  refused?: { host: string; count: number; reason: string; passed_through: boolean }[];
}

export interface Settings {
  mode: string;
  watch: string[];
  watch_charles: boolean;
  /** Keep cookie and authorization values in the traffic log (hidden by default). */
  keep_credentials: boolean;
  charles_hosts: string[];
}

export interface Edit {
  method?: string;
  url?: string;
  status?: number;
  set_headers?: Record<string, string>;
  remove_headers?: string[];
  body?: string;
}
