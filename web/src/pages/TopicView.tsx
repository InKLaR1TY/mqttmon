import { useCallback, useEffect, useMemo, useState } from "react";
import { api, type History, type StoredMessage } from "../api";
import { useLive } from "../live";
import { HistoryChart } from "../charts";
import { fmtNumber, fmtTime, leaf, metricLabel } from "../format";

const ranges: [string, number][] = [
  ["15 мин", 15 * 60_000],
  ["1 ч", 3600_000],
  ["6 ч", 6 * 3600_000],
  ["24 ч", 24 * 3600_000],
  ["7 дн", 7 * 24 * 3600_000],
  ["30 дн", 30 * 24 * 3600_000],
];

export function TopicView({ topic, isAdmin }: { topic: string; isAdmin: boolean }) {
  const lv = useLive();
  const [range, setRange] = useState(3600_000);
  const [hist, setHist] = useState<History | null>(null);
  const [msgs, setMsgs] = useState<StoredMessage[]>([]);
  const [error, setError] = useState("");
  const [now, setNow] = useState(Date.now());

  const load = useCallback(async () => {
    const to = Date.now();
    setNow(to);
    try {
      const [h, m] = await Promise.all([api.history(topic, to - range, to, 400), api.messages(topic, 50)]);
      setHist(h);
      setMsgs(m);
      setError("");
    } catch (e: any) {
      setError(e.message ?? String(e));
    }
  }, [topic, range]);

  useEffect(() => {
    load();
    // Short ranges refresh often; long ones rarely.
    const every = range <= 3600_000 ? 5000 : 60_000;
    const t = window.setInterval(load, every);
    return () => window.clearInterval(t);
  }, [load, range]);

  const series = lv.topics.get(topic);
  const unit = series?.last.unit ?? undefined;
  const data = useMemo(() => {
    const pts = hist?.points ?? [];
    return {
      avg: pts.map((p) => ({ x: p.t + (hist!.bucket_ms > 1 ? hist!.bucket_ms / 2 : 0), y: p.avg })),
      min: hist && hist.bucket_ms > 1000 ? pts.map((p) => ({ x: p.t + hist.bucket_ms / 2, y: p.min })) : undefined,
      max: hist && hist.bucket_ms > 1000 ? pts.map((p) => ({ x: p.t + hist.bucket_ms / 2, y: p.max })) : undefined,
    };
  }, [hist]);

  const stats = useMemo(() => {
    const pts = hist?.points ?? [];
    if (!pts.length) return null;
    let min = Infinity, max = -Infinity, sum = 0, n = 0;
    for (const p of pts) {
      min = Math.min(min, p.min);
      max = Math.max(max, p.max);
      sum += p.avg * p.count;
      n += p.count;
    }
    return { min, max, avg: sum / n, n };
  }, [hist]);

  async function clearRetained() {
    if (!confirm(`Удалить retained-сообщение топика ${topic}?`)) return;
    try {
      await api.clearRetained(topic);
    } catch (e: any) {
      alert(e.message);
    }
  }

  async function deleteHistory() {
    if (!confirm(`Удалить всю историю топика ${topic}? Действие необратимо.`)) return;
    try {
      await api.deleteTopic(topic);
      load();
    } catch (e: any) {
      alert(e.message);
    }
  }

  const last = series?.last ?? (msgs[0] ? { value: msgs[0].value, payload: msgs[0].payload, t: msgs[0].t } : null);

  return (
    <div className="page">
      <a className="back" href="#/">
        ← к датчикам
      </a>
      <div className="toolbar">
        <div>
          <h1>{metricLabel(leaf(topic))}</h1>
          <code className="topic-name">{topic}</code>
        </div>
        <div className="current">
          {last ? (
            <>
              <span className="current-value">{last.value !== null ? fmtNumber(last.value) : last.payload.slice(0, 60)}</span>
              {unit && <span className="unit"> {unit}</span>}
              <div className="muted small">обновлено {fmtTime(last.t, true)}</div>
            </>
          ) : (
            <span className="muted">нет данных</span>
          )}
        </div>
      </div>

      <div className="card">
        <div className="chart-head">
          <div className="seg" role="group" aria-label="Интервал">
            {ranges.map(([label, ms]) => (
              <button key={ms} className={range === ms ? "on" : ""} onClick={() => setRange(ms)}>
                {label}
              </button>
            ))}
          </div>
          {stats && (
            <div className="chart-stats">
              <span>мин {fmtNumber(stats.min)}</span>
              <span>сред {fmtNumber(stats.avg)}</span>
              <span>макс {fmtNumber(stats.max)}</span>
              <span>{stats.n.toLocaleString("ru-RU")} изм.</span>
              {hist && hist.bucket_ms > 1000 && <span className="muted">шаг {Math.round(hist.bucket_ms / 1000)} с</span>}
            </div>
          )}
        </div>
        {error && <div className="alert">{error}</div>}
        {hist && hist.points.length === 0 ? (
          <div className="empty">За выбранный интервал нет числовых значений.</div>
        ) : (
          <HistoryChart data={data} unit={unit} from={now - range} to={now} />
        )}
      </div>

      <div className="card">
        <div className="card-head">
          <h2>Последние сообщения</h2>
          {isAdmin && (
            <div className="actions">
              <button className="btn small" onClick={clearRetained}>
                Сбросить retain
              </button>
              <button className="btn small danger" onClick={deleteHistory}>
                Удалить историю
              </button>
            </div>
          )}
        </div>
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th>Время</th>
                <th>Данные</th>
                <th className="num">Значение</th>
                <th>QoS</th>
                <th>Клиент</th>
              </tr>
            </thead>
            <tbody>
              {msgs.map((m, i) => (
                <tr key={i}>
                  <td className="nowrap">{fmtTime(m.t, true)}</td>
                  <td>
                    <code className="payload">{m.payload}</code>
                    {m.retain && <span className="badge small">retain</span>}
                  </td>
                  <td className="num">{m.value !== null ? fmtNumber(m.value) : "—"}</td>
                  <td>{m.qos}</td>
                  <td className="mono">{m.client_id}</td>
                </tr>
              ))}
              {msgs.length === 0 && (
                <tr>
                  <td colSpan={5} className="muted">
                    Нет сообщений
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}
