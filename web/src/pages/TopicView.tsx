import { useCallback, useEffect, useMemo, useState } from "react";
import { ChevronLeft, Download } from "lucide-react";
import { api, api2, type History, type StoredMessage } from "../api";
import { useLive } from "../live";
import { HistoryChart } from "../charts";
import { fmtNumber, fmtTime, topicLabel } from "../format";
import { splitSource } from "../topics";
import { href } from "../App";
import { parseDeviceTopic } from "../devices";
import { CopyButton, ErrorState, PageHeader, useFeedback } from "../ui";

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
  const { confirm, toast } = useFeedback();
  const [range, setRange] = useState(3600_000);
  const [hist, setHist] = useState<History | null>(null);
  const [msgs, setMsgs] = useState<StoredMessage[]>([]);
  const [error, setError] = useState("");
  const [now, setNow] = useState(Date.now());
  const base = splitSource(topic);
  const dev = parseDeviceTopic(base.topic);
  const [infoUnit, setInfoUnit] = useState<string | undefined>(undefined);

  useEffect(() => {
    api.topics().then((l) => setInfoUnit(l.find((t) => t.topic === topic)?.unit), () => undefined);
  }, [topic]);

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
    const every = range <= 3600_000 ? 5000 : 60_000;
    const t = window.setInterval(load, every);
    return () => window.clearInterval(t);
  }, [load, range]);

  const series = lv.topics.get(topic);
  const unit = series?.last.unit || infoUnit || undefined;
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
    let min = Infinity,
      max = -Infinity,
      sum = 0,
      n = 0;
    for (const p of pts) {
      min = Math.min(min, p.min);
      max = Math.max(max, p.max);
      sum += p.avg * p.count;
      n += p.count;
    }
    return { min, max, avg: sum / n, n };
  }, [hist]);

  async function clearRetained() {
    const ok = await confirm({
      title: "Сбросить retained-сообщение?",
      body: (
        <>
          Новые подписчики перестанут получать последнее сохранённое значение топика <code>{topic}</code>. История не затрагивается.
        </>
      ),
      confirmLabel: "Сбросить retain",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.clearRetained(topic);
      toast("Retained-сообщение удалено");
    } catch (e: any) {
      toast(e.message, "bad");
    }
  }

  async function deleteHistory() {
    const ok = await confirm({
      title: "Удалить историю топика?",
      body: (
        <>
          Вся сохранённая история топика <code>{topic}</code> будет удалена. Действие необратимо.
        </>
      ),
      confirmLabel: "Удалить историю",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.deleteTopic(topic);
      toast("История удалена");
      load();
    } catch (e: any) {
      toast(e.message, "bad");
    }
  }

  const last = series?.last ?? (msgs[0] ? { value: msgs[0].value, payload: msgs[0].payload, t: msgs[0].t } : null);
  const backHref = dev ? href({ page: "device", name: dev.device }) : href({ page: "topics" });
  const backLabel = dev ? dev.device : "Топики";

  return (
    <div className="page">
      <a
        className="crumb"
        href={backHref}
        onClick={(e) => {
          if (!dev && history.length > 1) {
            e.preventDefault();
            history.back();
          }
        }}
      >
        <ChevronLeft size={16} /> {dev ? backLabel : "Назад"}
      </a>
      <PageHeader
        title={topicLabel(topic)}
        subtitle={
          <span style={{ display: "inline-flex", alignItems: "center", gap: 4 }}>
            <code>{base.topic}</code>
            {base.field && <span className="field-chip">{base.field}</span>}
            <CopyButton text={topic} label="Копировать топик" />
          </span>
        }
        actions={
          last ? (
            <div style={{ textAlign: "right" }}>
              <div className="big-value">
                {last.value !== null ? fmtNumber(last.value) : last.payload.slice(0, 60)}
                {unit && <span className="muted" style={{ fontSize: 14, fontWeight: 400 }}> {unit}</span>}
              </div>
              <div className="muted small">обновлено {fmtTime(last.t, true)}</div>
            </div>
          ) : (
            <span className="muted">Нет данных</span>
          )
        }
      />

      <div className="panel">
        <div className="panel-head">
          <div className="seg" role="group" aria-label="Период">
            {ranges.map(([label, ms]) => (
              <button key={ms} className={range === ms ? "on" : ""} onClick={() => setRange(ms)} aria-pressed={range === ms}>
                {label}
              </button>
            ))}
          </div>
          <span className="page-actions">
            <a className="btn sm" href={api2.csvUrl(topic, now - range, now, false)} download title="Скачать сырые значения за выбранный период">
              <Download size={14} /> CSV
            </a>
            <a className="btn sm" href={api2.csvUrl(topic, now - range, now, true)} download title="CSV для Excel: разделитель ; и десятичная запятая">
              <Download size={14} /> Excel
            </a>
          </span>
          {stats && (
            <div className="chart-stats">
              <span>мин {fmtNumber(stats.min)}</span>
              <span>сред {fmtNumber(stats.avg)}</span>
              <span>макс {fmtNumber(stats.max)}</span>
              <span>{stats.n.toLocaleString("ru-RU")} изм.</span>
              {hist && hist.bucket_ms > 1000 && <span>шаг {Math.round(hist.bucket_ms / 1000)} с</span>}
            </div>
          )}
        </div>
        <div className="panel-body">
          {error && <ErrorState message={error} onRetry={load} />}
          {hist && hist.points.length === 0 ? (
            <div className="empty">Нет данных за выбранный период.</div>
          ) : (
            <HistoryChart data={data} unit={unit} from={now - range} to={now} />
          )}
        </div>
      </div>

      <div className="panel">
        <div className="panel-head">
          <h2>Последние сообщения</h2>
          {isAdmin && (
            <div className="page-actions">
              <button className="btn sm" onClick={clearRetained}>
                Сбросить retain
              </button>
              <button className="btn sm outline-danger" onClick={deleteHistory}>
                Удалить историю
              </button>
            </div>
          )}
        </div>
        <div className="table-wrap">
          <table className="data">
            <thead>
              <tr>
                <th>Время</th>
                <th>Данные</th>
                <th className="num">Значение</th>
                <th className="num">QoS</th>
                <th>Клиент</th>
              </tr>
            </thead>
            <tbody>
              {msgs.map((m, i) => (
                <tr key={i}>
                  <td className="nowrap">{fmtTime(m.t, true)}</td>
                  <td>
                    <code className="trunc">{m.payload}</code>
                    {m.retain && <span className="tag">retain</span>}
                  </td>
                  <td className="num">{m.value !== null ? fmtNumber(m.value) : "—"}</td>
                  <td className="num">{m.qos}</td>
                  <td>
                    <code>{m.client_id}</code>
                  </td>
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
