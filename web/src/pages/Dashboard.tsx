import { useEffect, useMemo, useState } from "react";
import { api, type TopicInfo } from "../api";
import { live, useLive, type Series } from "../live";
import { Sparkline } from "../charts";
import { binaryLabel, fmtAgo, fmtBytes, fmtDuration, fmtInt, fmtNumber, leaf, metricLabel, parent } from "../format";
import { href } from "../App";

const STALE_MS = 5 * 60 * 1000;

export function Dashboard() {
  const lv = useLive();
  const [initial, setInitial] = useState<TopicInfo[] | null>(null);
  const [filter, setFilter] = useState("");
  const [error, setError] = useState("");
  const [, tick] = useState(0);

  useEffect(() => {
    const t = window.setInterval(() => tick((n) => n + 1), 5000); // refresh "x s ago" labels
    return () => window.clearInterval(t);
  }, []);

  useEffect(() => {
    let cancelled = false;
    api
      .topics()
      .then(async (list) => {
        if (cancelled) return;
        setInitial(list);
        // Seed sparklines of numeric topics with the last 30 minutes of history.
        const now = Date.now();
        const numeric = list.filter((t) => t.last_value !== null && now - t.last_ts < 3600_000).slice(0, 60);
        await Promise.all(
          numeric.map(async (t) => {
            try {
              const h = await api.history(t.topic, now - 30 * 60_000, now, 120);
              if (cancelled) return;
              live.seed(
                t.topic,
                { topic: t.topic, payload: t.last_payload, value: t.last_value, unit: t.unit, t: t.last_ts, qos: 0, retain: t.retained, client_id: t.last_client ?? "", count: 0 },
                h.points.map((p) => ({ t: p.t, v: p.avg })),
              );
            } catch {
              /* ignore */
            }
          }),
        );
      })
      .catch((e) => setError(String(e.message ?? e)));
    return () => {
      cancelled = true;
    };
  }, []);

  // Merge stored topics with live updates.
  const groups = useMemo(() => {
    const map = new Map<string, Series>();
    for (const t of initial ?? []) {
      map.set(t.topic, {
        last: { topic: t.topic, payload: t.last_payload, value: t.last_value, unit: t.unit, t: t.last_ts, qos: 0, retain: t.retained, client_id: t.last_client ?? "", count: 0 },
        points: [],
        rate: 0,
        arrivals: [],
      });
    }
    for (const [topic, s] of lv.topics) map.set(topic, s);
    const f = filter.trim().toLowerCase();
    const byGroup = new Map<string, Series[]>();
    for (const s of map.values()) {
      if (f && !s.last.topic.toLowerCase().includes(f)) continue;
      const g = parent(s.last.topic) || "(корень)";
      if (!byGroup.has(g)) byGroup.set(g, []);
      byGroup.get(g)!.push(s);
    }
    return [...byGroup.entries()]
      .map(([g, list]) => [g, list.sort((a, b) => a.last.topic.localeCompare(b.last.topic))] as const)
      .sort((a, b) => a[0].localeCompare(b[0]));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [initial, lv.version, filter]);

  const st = lv.stats;
  return (
    <div className="page">
      <div className="kpis">
        <Kpi label="Клиенты онлайн" value={st ? fmtInt(st.broker.clients_connected) : "—"} hint={st ? `пик ${fmtInt(st.broker.clients_peak)}` : ""} />
        <Kpi label="Входящие, сообщ/с" value={st ? fmtNumber(st.broker.rate_in, 1) : "—"} hint={st ? `всего ${fmtInt(st.broker.messages_received)}` : ""} />
        <Kpi label="Исходящие, сообщ/с" value={st ? fmtNumber(st.broker.rate_out, 1) : "—"} hint={st ? `всего ${fmtInt(st.broker.messages_sent)}` : ""} />
        <Kpi label="Подписки" value={st ? fmtInt(st.broker.subscriptions) : "—"} hint={st ? `retain: ${fmtInt(st.broker.retained)}` : ""} />
        <Kpi label="История" value={st ? fmtBytes(st.storage.size_bytes) : "—"} hint={st ? `${fmtInt(st.storage.messages)} записей` : ""} />
        <Kpi label="Время работы" value={st ? fmtDuration(st.broker.uptime_seconds) : "—"} hint={st ? `память ${fmtBytes(st.broker.heap_alloc)}` : ""} />
      </div>

      <div className="toolbar">
        <h1>Датчики</h1>
        <input className="search" placeholder="Фильтр по топику…" value={filter} onChange={(e) => setFilter(e.target.value)} aria-label="Фильтр по топику" />
      </div>
      {error && <div className="alert">{error}</div>}
      {initial === null && !error && <div className="empty">Загрузка…</div>}
      {initial !== null && groups.length === 0 && (
        <div className="empty">
          Данных пока нет. Подключите датчики к брокеру (порт 1883) или запустите эмулятор: <code>docker compose --profile demo up</code>
        </div>
      )}
      <div className="cards">
        {groups.map(([group, list]) => (
          <DeviceCard key={group} group={group} list={list} />
        ))}
      </div>
    </div>
  );
}

function Kpi({ label, value, hint }: { label: string; value: string; hint?: string }) {
  return (
    <div className="kpi card">
      <div className="kpi-label">{label}</div>
      <div className="kpi-value">{value}</div>
      {hint && <div className="kpi-hint">{hint}</div>}
    </div>
  );
}

function MetricValue({ s }: { s: Series }) {
  const bin = s.last.value !== null ? binaryLabel(leaf(s.last.topic), s.last.value) : null;
  if (bin) return <span className={`badge ${bin.alarm ? "bad" : "ok"}`}>{bin.text}</span>;
  return (
    <span className="metric-value">
      {s.last.value !== null ? fmtNumber(s.last.value) : <span className="payload">{s.last.payload.slice(0, 40)}</span>}
      {s.last.unit && <span className="unit"> {s.last.unit}</span>}
    </span>
  );
}

function DeviceCard({ group, list }: { group: string; list: Series[] }) {
  const status = list.find((s) => leaf(s.last.topic) === "status");
  const metrics = list.filter((s) => s !== status);
  const newest = Math.max(...list.map((s) => s.last.t));
  const stale = Date.now() - newest > STALE_MS;
  const statusText = status?.last.payload.toLowerCase();
  return (
    <section className={`card device ${stale ? "stale" : ""}`}>
      <header className="device-head">
        <h2 title={group}>{group}</h2>
        {status ? (
          <span className={`badge ${statusText === "online" ? "ok" : "bad"}`}>{statusText === "online" ? "в сети" : statusText === "offline" ? "не в сети" : status.last.payload}</span>
        ) : stale ? (
          <span className="badge warn">нет данных</span>
        ) : null}
      </header>
      <ul className="metrics">
        {metrics.map((s) => (
          <li key={s.last.topic}>
            <a className="metric" href={href({ page: "topic", topic: s.last.topic })}>
              <div className="metric-top">
                <span className="metric-name">{metricLabel(leaf(s.last.topic))}</span>
                <MetricValue s={s} />
              </div>
              {s.last.value !== null && binaryLabel(leaf(s.last.topic), s.last.value) === null && <Sparkline points={s.points} />}
              <div className="metric-foot">
                <span>{fmtAgo(s.last.t)}</span>
                {s.rate > 0 && <span>{fmtNumber(s.rate, 1)} сообщ/с</span>}
              </div>
            </a>
          </li>
        ))}
        {metrics.length === 0 && <li className="muted small">только статус</li>}
      </ul>
    </section>
  );
}
