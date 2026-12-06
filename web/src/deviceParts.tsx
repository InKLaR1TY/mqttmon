import { binaryLabel, fmtAgo, fmtNumber } from "./format";
import type { Device, MetricView } from "./devices";
import { Sparkline } from "./charts";
import { Status } from "./ui";
import { href } from "./App";
import { metricName } from "./topics";

export function DeviceStatus({ d }: { d: Device }) {
  if (d.online) return <Status kind="ok">в сети</Status>;
  if (d.offline) return <Status kind="bad">не в сети</Status>;
  if (d.active) return <Status kind="ok">получает данные</Status>;
  if (d.lastTs === 0) return <Status kind="idle">ожидает данных</Status>;
  return <Status kind="warn">нет данных</Status>;
}

export function fmtMetric(v: number, digits?: number): string {
  if (digits === undefined) return fmtNumber(v);
  return v.toLocaleString("ru-RU", { minimumFractionDigits: digits, maximumFractionDigits: digits });
}

export function binaryText(m: MetricView, v: number): { text: string; alarm: boolean } {
  const on = v !== 0;
  if (m.onLabel || m.offLabel) return { text: on ? m.onLabel || "вкл" : m.offLabel || "выкл", alarm: false };
  return binaryLabel(metricName(m.series.last.topic).toLowerCase(), v) ?? { text: on ? "вкл" : "выкл", alarm: false };
}

export function MetricValue({ m }: { m: MetricView }) {
  const s = m.series;
  const v = s.last.value;
  if (m.empty) return <span className="text muted">нет данных</span>;
  if (v !== null && m.kind === "binary") {
    const b = binaryText(m, v);
    return (
      <span className={`pill ${v !== 0 ? (b.alarm ? "bad" : "on") : ""}`}>{b.text}</span>
    );
  }
  if (v !== null && m.kind !== "text")
    return (
      <>
        {fmtMetric(v, m.digits)}
        {m.unit && <span className="unit">{m.unit}</span>}
      </>
    );
  return <span className="text">{s.last.payload.slice(0, 40) || "—"}</span>;
}

export function MetricRow({ m }: { m: MetricView }) {
  const s = m.series;
  const v = s.last.value;
  const showSpark = v !== null && m.kind === "number" && !m.empty;
  const pct = showSpark && m.min !== undefined && m.max !== undefined && m.max > m.min ? Math.max(0, Math.min(1, (v! - m.min) / (m.max - m.min))) : null;
  const body = (
    <>
      <span className="metric-name">{m.label}</span>
      <span className="metric-val">
        <MetricValue m={m} />
      </span>
      <span className="metric-foot">
        {m.empty ? <code className="trunc">{m.series.last.topic}</code> : `обновлено ${fmtAgo(s.last.t)}`}
        {pct !== null && (
          <span className="gauge" aria-hidden="true">
            <span style={{ width: `${pct * 100}%` }} />
          </span>
        )}
      </span>
      {showSpark ? <Sparkline points={s.points} height={40} /> : <span className="spark-empty" />}
    </>
  );
  if (m.empty) return <div className="metric">{body}</div>;
  return (
    <a className="metric" href={href({ page: "topic", topic: s.last.topic })}>
      {body}
    </a>
  );
}
