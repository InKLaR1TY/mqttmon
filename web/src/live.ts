// Live data store fed by the /api/ws WebSocket. Components subscribe with
// useSyncExternalStore; updates are already batched by the server (2/s).
import { useSyncExternalStore } from "react";
import type { LiveMessage, Stats } from "./api";

export interface Series {
  last: LiveMessage;
  points: { t: number; v: number }[]; // recent numeric values for sparklines
  rate: number; // messages per second over the last RATE_WINDOW_MS
  arrivals: { t: number; n: number }[]; // batch arrival counts inside the window
}

const RATE_WINDOW_MS = 10_000;

const MAX_POINTS = 240;

type Listener = () => void;

class LiveStore {
  topics = new Map<string, Series>();
  stats: Stats | null = null;
  connected = false;
  version = 0; // bumps on every change; used as the snapshot
  clientsVersion = 0;
  private listeners = new Set<Listener>();
  private ws: WebSocket | null = null;
  private retry = 0;
  private stopped = true;
  private timer: number | undefined;
  private firstBatch = 0;

  subscribe = (l: Listener) => {
    this.listeners.add(l);
    return () => this.listeners.delete(l);
  };

  getVersion = () => this.version;

  private emit() {
    this.version++;
    this.listeners.forEach((l) => l());
  }

  start() {
    if (!this.stopped) return;
    this.stopped = false;
    this.connect();
  }

  stop() {
    this.stopped = true;
    window.clearTimeout(this.timer);
    this.ws?.close();
    this.ws = null;
    this.topics.clear();
    this.stats = null;
    this.connected = false;
    this.emit();
  }

  /** Seed a sparkline from stored history so cards are not empty at start. */
  seed(topic: string, last: LiveMessage, points: { t: number; v: number }[]) {
    const existing = this.topics.get(topic);
    if (existing && existing.points.length > points.length) return;
    const merged = existing ? [...points.filter((p) => p.t < (existing.points[0]?.t ?? Infinity)), ...existing.points] : points;
    this.topics.set(topic, { last: existing?.last ?? last, points: merged.slice(-MAX_POINTS), rate: existing?.rate ?? 0, arrivals: existing?.arrivals ?? [] });
    this.emit();
  }

  private connect() {
    const proto = location.protocol === "https:" ? "wss" : "ws";
    const ws = new WebSocket(`${proto}://${location.host}/api/ws`);
    this.ws = ws;
    ws.onopen = () => {
      this.retry = 0;
      this.connected = true;
      this.emit();
    };
    ws.onmessage = (ev) => {
      let msg: any;
      try {
        msg = JSON.parse(ev.data);
      } catch {
        return;
      }
      if (msg.type === "messages") this.applyBatch(msg.data as LiveMessage[]);
      else if (msg.type === "stats") this.stats = msg.data as Stats;
      else if (msg.type === "clients_changed") this.clientsVersion++;
      this.emit();
    };
    ws.onclose = () => {
      this.connected = false;
      this.ws = null;
      this.emit();
      if (this.stopped) return;
      const delay = Math.min(30000, 1000 * 2 ** this.retry++);
      this.timer = window.setTimeout(() => this.connect(), delay);
    };
  }

  private applyBatch(list: LiveMessage[]) {
    const now = Date.now();
    if (!this.firstBatch) this.firstBatch = now;
    // Rate = messages counted over a sliding 10 s window (or since the live
    // connection started, if that is shorter), so a sensor reporting every
    // 2 s shows 0.5 msg/s rather than "1 message in this 0.5 s batch".
    const span = Math.max(1000, Math.min(RATE_WINDOW_MS, now - this.firstBatch + 500));
    for (const m of list) {
      const s = this.topics.get(m.topic);
      const points = s ? s.points : [];
      if (m.value !== null) {
        points.push({ t: m.t, v: m.value });
        if (points.length > MAX_POINTS) points.splice(0, points.length - MAX_POINTS);
      }
      const arrivals = (s?.arrivals ?? []).filter((a) => now - a.t < RATE_WINDOW_MS);
      arrivals.push({ t: now, n: m.count });
      // With two or more arrivals: messages after the first one divided by
      // the time between the first and the last arrival (exact for periodic
      // sensors). With one arrival: its count over the elapsed window.
      const total = arrivals.reduce((acc, a) => acc + a.n, 0);
      const rate =
        arrivals.length >= 2 ? ((total - arrivals[0].n) * 1000) / Math.max(1, now - arrivals[0].t) : (total * 1000) / span;
      this.topics.set(m.topic, { last: m, points, rate, arrivals });
    }
    // Topics that went quiet decay to zero.
    for (const [topic, s] of this.topics) {
      if (s.arrivals.length && now - s.arrivals[s.arrivals.length - 1].t >= RATE_WINDOW_MS) {
        this.topics.set(topic, { ...s, rate: 0, arrivals: [] });
      }
    }
  }
}

export const live = new LiveStore();

export function useLive() {
  useSyncExternalStore(live.subscribe, live.getVersion);
  return live;
}
