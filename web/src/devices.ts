import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { api, api2, type DeviceProfile, type MetricKind, type TopicInfo } from "./api";
import { live, useLive, type Series } from "./live";
import { topicLabel } from "./format";
import { inPatterns, matchSource, metricName, mqttMatch, splitSource } from "./topics";
import { useTick } from "./ui";

export const INACTIVE_MS = 10 * 60_000;

const DEVICE_TOPIC = /^sensors\/([^/+#$][^/+#]*)\/([^#]+)$/;
const STATUS_LEAVES = new Set(["status", "lwt", "online", "availability", "connected", "connection"]);

export interface MetricView {
  key: string;
  series: Series;
  label: string;
  unit?: string;
  digits?: number;
  kind: MetricKind;
  onLabel?: string;
  offLabel?: string;
  min?: number;
  max?: number;
  empty: boolean;
}

export interface Device {
  id: string;
  name: string;
  kind: string;
  profile: DeviceProfile | null;
  topics: string[];
  commandTopic: string;
  metrics: MetricView[];
  status: Series | null;
  lastTs: number;
  online: boolean;
  offline: boolean;
  active: boolean;
}

export function parseDeviceTopic(topic: string): { device: string; metric: string } | null {
  const m = DEVICE_TOPIC.exec(topic);
  return m ? { device: m[1], metric: m[2] } : null;
}

function fromInfo(t: TopicInfo): Series {
  return {
    last: {
      topic: t.topic,
      payload: t.last_payload,
      value: t.last_value,
      unit: t.unit,
      t: t.last_ts,
      qos: 0,
      retain: t.retained,
      client_id: t.last_client ?? "",
      count: 0,
      source: t.source,
      field: t.field,
    },
    points: [],
    rate: 0,
    arrivals: [],
  };
}

function emptySeries(topic: string): Series {
  return { last: { topic, payload: "", value: null, t: 0, qos: 0, retain: false, client_id: "", count: 0 }, points: [], rate: 0, arrivals: [] };
}

function isStatusTopic(topic: string): boolean {
  const { topic: base, field } = splitSource(topic);
  const leaf = base.slice(base.lastIndexOf("/") + 1).toLowerCase();
  if (!STATUS_LEAVES.has(leaf)) return false;
  return !field || field === "state";
}

function looksBinary(s: Series): boolean {
  if (s.last.kind) return s.last.kind === "binary";
  const p = s.last.payload.trim().toLowerCase();
  return ["true", "false", "on", "off", "open", "closed", "online", "offline", "yes", "no"].includes(p);
}

function guessKind(s: Series): MetricKind {
  if (s.last.value === null) return s.last.payload ? "text" : "number";
  return looksBinary(s) ? "binary" : "number";
}

function statusState(s: Series | null): { online: boolean; offline: boolean } {
  if (!s) return { online: false, offline: false };
  const p = s.last.payload.trim().toLowerCase();
  if (s.last.value !== null && looksBinary(s)) return { online: s.last.value !== 0, offline: s.last.value === 0 };
  return { online: p === "online" || p === "true" || p === "1", offline: p === "offline" || p === "false" || p === "0" };
}

function hasFields(all: Map<string, Series>, topic: string): boolean {
  for (const k of all.keys()) if (k.startsWith(topic + "#")) return true;
  return false;
}

function autoMetric(s: Series): MetricView {
  return { key: s.last.topic, series: s, label: topicLabel(s.last.topic), unit: s.last.unit, kind: guessKind(s), empty: false };
}

function build(base: Omit<Device, "metrics" | "status" | "lastTs" | "online" | "offline" | "active">, metrics: MetricView[], status: Series | null, now: number): Device {
  const times = [...metrics.map((m) => m.series.last.t), status?.last.t ?? 0];
  const lastTs = Math.max(0, ...times);
  const st = statusState(status);
  return { ...base, metrics, status, lastTs, ...st, active: !st.offline && (st.online || (lastTs > 0 && now - lastTs <= INACTIVE_MS)) };
}

export function defaultCommandTopic(kind: string, id: string, topics: string[]): string {
  if (kind === "tasmota") return `cmnd/${id}`;
  if (kind === "shelly") return `shellies/${id}/relay/0/command`;
  if (topics.some((t) => t.startsWith("sensors/"))) return `commands/${id}`;
  return "";
}

export function profileMetrics(p: DeviceProfile, all: Map<string, Series>): { metrics: MetricView[]; status: Series | null } {
  let status: Series | null = null;
  for (const [topic, s] of all) if (inPatterns(p.topics, topic) && isStatusTopic(topic) && (!status || s.last.t > status.last.t)) status = s;
  const metrics: MetricView[] = [];
  if (p.metrics.length === 0) {
    for (const [topic, s] of all) {
      if (!inPatterns(p.topics, topic) || isStatusTopic(topic) || topic.startsWith("$")) continue;
      if (!splitSource(topic).field && s.last.value === null && hasFields(all, topic)) continue;
      metrics.push(autoMetric(s));
    }
    metrics.sort((a, b) => a.key.localeCompare(b.key));
    return { metrics, status };
  }
  for (const m of p.metrics) {
    if (m.hidden) continue;
    const found: Series[] = [];
    for (const [topic, s] of all) if (matchSource(m.source, topic)) found.push(s);
    found.sort((a, b) => a.last.topic.localeCompare(b.last.topic));
    const multi = found.length > 1;
    const list = found.length ? found : [emptySeries(m.source)];
    for (const s of list) {
      const empty = found.length === 0;
      metrics.push({
        key: `${m.source}|${s.last.topic}`,
        series: s,
        label: (m.label || topicLabel(s.last.topic)) + (multi ? ` · ${metricName(s.last.topic)}` : ""),
        unit: m.unit || s.last.unit,
        digits: m.digits,
        kind: (m.kind || (empty ? "number" : guessKind(s))) as MetricKind,
        onLabel: m.on_label,
        offLabel: m.off_label,
        min: m.min,
        max: m.max,
        empty,
      });
    }
  }
  return { metrics, status };
}

export function buildDevices(initial: TopicInfo[] | null, liveTopics: Map<string, Series>, profiles: DeviceProfile[]): Device[] {
  const all = new Map<string, Series>();
  for (const t of initial ?? []) all.set(t.topic, fromInfo(t));
  for (const [topic, s] of liveTopics) all.set(topic, s);
  const now = Date.now();
  const out: Device[] = [];
  const ids = new Set<string>();
  for (const p of profiles) {
    ids.add(p.id);
    const { metrics, status } = profileMetrics(p, all);
    out.push(build({ id: p.id, name: p.name || p.id, kind: p.kind, profile: p, topics: p.topics, commandTopic: p.command_topic }, metrics, status, now));
  }
  const groups = new Map<string, Series[]>();
  for (const s of all.values()) {
    const p = parseDeviceTopic(splitSource(s.last.topic).topic);
    if (!p || ids.has(p.device)) continue;
    if (profiles.some((pr) => inPatterns(pr.topics, s.last.topic))) continue;
    if (!groups.has(p.device)) groups.set(p.device, []);
    groups.get(p.device)!.push(s);
  }
  for (const [name, list] of groups) {
    list.sort((a, b) => a.last.topic.localeCompare(b.last.topic));
    const status = list.find((s) => s.last.topic === `sensors/${name}/status`) ?? null;
    const all2 = new Map(list.map((s) => [s.last.topic, s] as const));
    const metrics = list
      .filter((s) => s !== status && !(s.last.value === null && !splitSource(s.last.topic).field && hasFields(all2, s.last.topic)))
      .map(autoMetric);
    out.push(build({ id: name, name, kind: "auto", profile: null, topics: [`sensors/${name}/#`], commandTopic: `commands/${name}` }, metrics, status, now));
  }
  return out.sort((a, b) => a.name.localeCompare(b.name, "ru"));
}

export function useDevices() {
  const lv = useLive();
  const tick = useTick(5000);
  const [initial, setInitial] = useState<TopicInfo[] | null>(null);
  const [profiles, setProfiles] = useState<DeviceProfile[] | null>(null);
  const [error, setError] = useState("");
  const seeded = useRef(new Set<string>());

  const reload = useCallback(async () => {
    try {
      const [list, profs] = await Promise.all([api.topics(), api2.devices()]);
      setInitial(list);
      setProfiles(profs);
      setError("");
      const now = Date.now();
      const relevant = (t: TopicInfo) => parseDeviceTopic(splitSource(t.topic).topic) !== null || profs.some((p) => inPatterns(p.topics, t.topic));
      const numeric = list.filter((t) => t.last_value !== null && now - t.last_ts < INACTIVE_MS && !seeded.current.has(t.topic) && relevant(t)).slice(0, 80);
      await Promise.all(
        numeric.map(async (t) => {
          seeded.current.add(t.topic);
          try {
            const h = await api.history(t.topic, now - 30 * 60_000, now, 120);
            live.seed(t.topic, fromInfo(t).last, h.points.map((p) => ({ t: p.t, v: p.avg })));
          } catch {
            seeded.current.delete(t.topic);
          }
        }),
      );
    } catch (e: any) {
      setError(e.message ?? String(e));
    }
  }, []);

  useEffect(() => {
    reload();
    const t = window.setInterval(reload, 30_000);
    return () => window.clearInterval(t);
  }, [reload]);

  const devices = useMemo(() => buildDevices(initial, lv.topics, profiles ?? []), [initial, profiles, lv.version, tick]);
  return { devices, loaded: initial !== null && profiles !== null, error, reload, topics: initial };
}

export async function deleteDevice(d: Device, history = true) {
  if (d.profile) {
    await api2.deleteDevice(d.id, history);
    if (history) live.forgetWhere((t) => inPatterns(d.topics, t));
    return;
  }
  const topics = new Set<string>();
  for (const m of d.metrics) topics.add(splitSource(m.series.last.topic).topic);
  if (d.status) topics.add(d.status.last.topic);
  await Promise.all(
    [...topics].map(async (t) => {
      await api.deleteTopic(t);
      try {
        await api.clearRetained(t);
      } catch {
        return;
      }
    }),
  );
  live.forgetWhere((t) => mqttMatch(`sensors/${d.id}/#`, splitSource(t).topic));
}
