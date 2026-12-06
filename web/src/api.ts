
export type Role = "admin" | "viewer" | "device";

export interface Me {
  username: string;
  role: Role;
  version: string;
}

export interface BrokerStats {
  version: string;
  started_at: string;
  uptime_seconds: number;
  clients_connected: number;
  clients_peak: number;
  sessions_total: number;
  connections_total: number;
  subscriptions: number;
  retained: number;
  messages_received: number;
  messages_sent: number;
  messages_dropped: number;
  bytes_received: number;
  bytes_sent: number;
  auth_failures: number;
  acl_denied: number;
  protocol_errors: number;
  rate_in: number;
  rate_out: number;
  heap_alloc: number;
  mem_sys: number;
  goroutines: number;
  max_connections: number;
}

export interface StorageInfo {
  path: string;
  size_bytes: number;
  messages: number;
  written: number;
  dropped: number;
  queue_len: number;
  retention_hours: number;
  store_filter: string;
}

export interface Stats {
  broker: BrokerStats;
  storage: StorageInfo;
}

export interface Subscription {
  filter: string;
  qos: number;
}

export interface ClientInfo {
  client_id: string;
  username: string;
  connected: boolean;
  remote_addr?: string;
  protocol?: string;
  tls: boolean;
  keep_alive: number;
  clean_session: boolean;
  connected_at?: string;
  disconnected_at?: string;
  subscriptions: Subscription[];
  inflight: number;
  queued: number;
  messages_in: number;
  messages_out: number;
  has_will: boolean;
}

export interface TopicInfo {
  topic: string;
  first_ts: number;
  last_ts: number;
  count: number;
  last_payload: string;
  last_value: number | null;
  unit?: string;
  last_client?: string;
  retained: boolean;
  source?: string;
  field?: string;
}

export interface HistoryPoint {
  t: number;
  avg: number;
  min: number;
  max: number;
  count: number;
}

export interface History {
  topic: string;
  from: number;
  to: number;
  bucket_ms: number;
  points: HistoryPoint[];
}

export interface StoredMessage {
  t: number;
  payload: string;
  value: number | null;
  qos: number;
  retain: boolean;
  client_id: string;
}

export interface AclRule {
  pattern: string;
  access: "read" | "write" | "readwrite";
}

export interface User {
  username: string;
  role: Role;
  acl: AclRule[];
  created_at: string;
}

export interface LiveMessage {
  topic: string;
  payload: string;
  value: number | null;
  unit?: string;
  t: number;
  qos: number;
  retain: boolean;
  client_id: string;
  count: number;
  kind?: MetricKind;
  source?: string;
  field?: string;
}

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message);
  }
}

let onUnauthorized: () => void = () => {};
export function setUnauthorizedHandler(fn: () => void) {
  onUnauthorized = fn;
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = {};
  if (method !== "GET") headers["X-Requested-With"] = "mqttmon";
  if (body !== undefined) headers["Content-Type"] = "application/json";
  const resp = await fetch(path, {
    method,
    headers,
    credentials: "same-origin",
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  let data: any = null;
  try {
    data = await resp.json();
  } catch {
    data = null;
  }
  if (!resp.ok) {
    if (resp.status === 401 && path !== "/api/auth/login") onUnauthorized();
    throw new ApiError(resp.status, data?.error ?? resp.statusText);
  }
  return data as T;
}

const q = (params: Record<string, string | number | undefined>) =>
  new URLSearchParams(
    Object.entries(params)
      .filter(([, v]) => v !== undefined && v !== "")
      .map(([k, v]) => [k, String(v)]),
  ).toString();

export const api = {
  me: () => request<Me>("GET", "/api/auth/me"),
  login: (username: string, password: string) =>
    request<{ username: string; role: Role }>("POST", "/api/auth/login", { username, password }),
  logout: () => request("POST", "/api/auth/logout"),
  stats: () => request<Stats>("GET", "/api/stats"),
  clients: () => request<ClientInfo[]>("GET", "/api/clients"),
  kick: (id: string) => request("DELETE", `/api/clients/${encodeURIComponent(id)}`),
  deleteSession: (id: string) => request("DELETE", `/api/sessions/${encodeURIComponent(id)}`),
  topics: () => request<TopicInfo[]>("GET", "/api/topics"),
  history: (topic: string, from: number, to: number, points = 400) =>
    request<History>("GET", `/api/history?${q({ topic, from, to, points })}`),
  messages: (topic: string, limit = 50) => request<StoredMessage[]>("GET", `/api/messages?${q({ topic, limit })}`),
  deleteTopic: (topic: string) => request("DELETE", `/api/topics?${q({ topic })}`),
  clearRetained: (topic: string) => request("DELETE", `/api/retained?${q({ topic })}`),
  publish: (topic: string, payload: string, qos: number, retain: boolean) =>
    request("POST", "/api/publish", { topic, payload, qos, retain }),
  users: () => request<User[]>("GET", "/api/users"),
  putUser: (name: string, data: { password?: string; role: Role; acl: AclRule[] }) =>
    request<{ disconnected: number }>("PUT", `/api/users/${encodeURIComponent(name)}`, data),
  deleteUser: (name: string) => request("DELETE", `/api/users/${encodeURIComponent(name)}`),
};

export type MetricKind = "number" | "binary" | "text";

export interface MetricDef {
  source: string;
  label?: string;
  unit?: string;
  digits?: number;
  hidden?: boolean;
  kind?: MetricKind | "";
  on_label?: string;
  off_label?: string;
  min?: number;
  max?: number;
}

export interface DeviceProfile {
  id: string;
  name: string;
  kind: string;
  topics: string[];
  metrics: MetricDef[];
  command_topic: string;
  created_at?: number;
  updated_at?: number;
}

export interface ConnectionInfo {
  lan_ips: string[];
  public_host: string;
  hostname: string;
  mqtt_port: number;
  mqtts_port: number;
  anonymous: boolean;
  in_docker: boolean;
}

export interface DiscoveredField {
  path: string;
  topic: string;
  value: number;
  unit?: string;
  kind: MetricKind;
}

export interface Discovered {
  topic: string;
  last_ts: number;
  count: number;
  payload: string;
  value: number | null;
  unit?: string;
  kind: MetricKind | "json";
  fields: DiscoveredField[];
  client?: string;
  retained: boolean;
  claimed_by?: string;
}

export type RuleOp = "gt" | "lt" | "ge" | "le" | "eq" | "ne" | "nodata";

export interface Rule {
  id: number;
  name: string;
  device: string;
  source: string;
  op: RuleOp;
  threshold: number;
  minutes: number;
  publish: boolean;
  enabled: boolean;
  created_at?: number;
}

export interface RuleKey {
  key: string;
  active: boolean;
  value?: number;
  unit?: string;
  last_ts?: number;
  since?: number;
}

export interface RuleStatus extends Rule {
  active: boolean;
  keys: RuleKey[];
}

export interface EventItem {
  id: number;
  ts: number;
  kind: string;
  level: "info" | "warn" | "alert";
  source: string;
  message: string;
  data?: any;
}

export interface EventsPage {
  items: EventItem[];
  total: number;
  active_alerts: number;
}

export interface AnonymousSettings {
  enabled: boolean;
  acl: AclRule[];
  locked: boolean;
  default_acl: AclRule[];
}

export const api2 = {
  connectionInfo: () => request<ConnectionInfo>("GET", "/api/connection-info"),
  devices: () => request<DeviceProfile[]>("GET", "/api/devices"),
  device: (id: string) => request<DeviceProfile>("GET", `/api/devices/${encodeURIComponent(id)}`),
  createDevice: (d: DeviceProfile) => request<DeviceProfile>("POST", "/api/devices", d),
  saveDevice: (d: DeviceProfile) => request<DeviceProfile>("PUT", `/api/devices/${encodeURIComponent(d.id)}`, d),
  deleteDevice: (id: string, history: boolean) =>
    request<{ topics_deleted: number }>("DELETE", `/api/devices/${encodeURIComponent(id)}${history ? "?history=1" : ""}`),
  discover: (filter: string, since: number) =>
    request<{ topics: Discovered[]; now: number }>("GET", `/api/discover?${q({ filter, since })}`),
  rules: () => request<RuleStatus[]>("GET", "/api/rules"),
  createRule: (r: Omit<Rule, "id">) => request<Rule>("POST", "/api/rules", r),
  saveRule: (r: Rule) =>
    request<Rule>("PUT", `/api/rules/${r.id}`, {
      name: r.name,
      device: r.device,
      source: r.source,
      op: r.op,
      threshold: r.threshold,
      minutes: r.minutes,
      publish: r.publish,
      enabled: r.enabled,
    }),
  deleteRule: (id: number) => request("DELETE", `/api/rules/${id}`),
  events: (p: { kind?: string; level?: string; q?: string; limit?: number; offset?: number; since_id?: number }) =>
    request<EventsPage>("GET", `/api/events?${q(p)}`),
  settings: () => request<{ anonymous: AnonymousSettings }>("GET", "/api/settings"),
  setAnonymous: (enabled: boolean, acl: AclRule[]) =>
    request<{ disconnected: number }>("PUT", "/api/settings/anonymous", { enabled, acl }),
  csvUrl: (topic: string, from: number, to: number, excel: boolean) =>
    `/api/history.csv?${q({ topic, from, to, excel: excel ? 1 : undefined })}`,
};
