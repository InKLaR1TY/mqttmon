import { useSyncExternalStore } from "react";
import type { EventItem, LiveMessage, Stats } from "./api";

export interface Series {
  last: LiveMessage;
  points: { t: number; v: number }[];
  rate: number;
  arrivals: { t: number; n: number }[];
}

const RATE_WINDOW_MS = 10_000;

const MAX_POINTS = 240;

type Listener = () => void;

class LiveStore {
  topics = new Map<string, Series>();
  stats: Stats | null = null;
  connected = false;
  version = 0;
  clientsVersion = 0;
  events: EventItem[] = [];
  eventsVersion = 0;
  private eventListeners = new Set<(e: EventItem) => void>();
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

  onEvent(fn: (e: EventItem) => void) {
    this.eventListeners.add(fn);
    return () => {
      this.eventListeners.delete(fn);
    };
  }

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
    this.events = [];
    this.stats = null;
    this.connected = false;
    this.emit();
  }

  forget(prefix: string) {
    for (const k of [...this.topics.keys()]) if (k === prefix || k.startsWith(prefix + "/") || k.startsWith(prefix + "#")) this.topics.delete(k);
    this.emit();
  }

  forgetWhere(fn: (topic: string) => boolean) {
    for (const k of [...this.topics.keys()]) if (fn(k)) this.topics.delete(k);
    this.emit();
  }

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
      else if (msg.type === "event") {
        const e = msg.data as EventItem;
        this.events = [e, ...this.events].slice(0, 100);
        this.eventsVersion++;
        this.eventListeners.forEach((l) => l(e));
      }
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
      const total = arrivals.reduce((acc, a) => acc + a.n, 0);
      const rate =
        arrivals.length >= 2 ? ((total - arrivals[0].n) * 1000) / Math.max(1, now - arrivals[0].t) : (total * 1000) / span;
      this.topics.set(m.topic, { last: m, points, rate, arrivals });
    }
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
