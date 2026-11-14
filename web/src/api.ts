// Typed client for the mqttmon REST API.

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
  if (method !== "GET") headers["X-Requested-With"] = "mqttmon"; // CSRF guard expected by the server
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
    /* empty body */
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
