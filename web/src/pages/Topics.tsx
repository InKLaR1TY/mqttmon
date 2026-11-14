import { useCallback, useEffect, useState } from "react";
import { api, type TopicInfo } from "../api";
import { useLive } from "../live";
import { fmtAgo, fmtInt, fmtNumber } from "../format";
import { href } from "../App";

export function Topics({ isAdmin }: { isAdmin: boolean }) {
  const lv = useLive();
  const [list, setList] = useState<TopicInfo[] | null>(null);
  const [filter, setFilter] = useState("");
  const [error, setError] = useState("");

  const load = useCallback(() => {
    api.topics().then(
      (l) => {
        setList(l);
        setError("");
      },
      (e) => setError(e.message),
    );
  }, []);

  useEffect(() => {
    load();
    const t = window.setInterval(load, 10000);
    return () => window.clearInterval(t);
  }, [load]);

  async function clearRetained(topic: string) {
    if (!confirm(`Удалить retained-сообщение топика ${topic}?`)) return;
    try {
      await api.clearRetained(topic);
      load();
    } catch (e: any) {
      alert(e.message);
    }
  }

  async function deleteTopic(topic: string) {
    if (!confirm(`Удалить историю топика ${topic}? Действие необратимо.`)) return;
    try {
      await api.deleteTopic(topic);
      load();
    } catch (e: any) {
      alert(e.message);
    }
  }

  const f = filter.trim().toLowerCase();
  const shown = (list ?? []).filter((t) => !f || t.topic.toLowerCase().includes(f));

  return (
    <div className="page">
      <div className="toolbar">
        <h1>
          Топики <span className="muted">{list ? list.length : ""}</span>
        </h1>
        <input className="search" placeholder="Фильтр…" value={filter} onChange={(e) => setFilter(e.target.value)} aria-label="Фильтр топиков" />
      </div>
      {error && <div className="alert">{error}</div>}
      <div className="card table-wrap">
        <table>
          <thead>
            <tr>
              <th>Топик</th>
              <th>Последнее значение</th>
              <th className="num">Сообщ/с</th>
              <th className="num">Всего</th>
              <th>Обновлено</th>
              <th>Источник</th>
              {isAdmin && <th />}
            </tr>
          </thead>
          <tbody>
            {shown.map((t) => {
              const s = lv.topics.get(t.topic);
              const lastTs = Math.max(t.last_ts, s?.last.t ?? 0);
              const value = s?.last ?? null;
              return (
                <tr key={t.topic}>
                  <td className="mono">
                    <a href={href({ page: "topic", topic: t.topic })}>{t.topic}</a>
                    {t.retained && <span className="badge small">retain</span>}
                  </td>
                  <td>
                    {(value?.value ?? t.last_value) !== null ? (
                      <b>
                        {fmtNumber((value?.value ?? t.last_value) as number)} {t.unit ?? ""}
                      </b>
                    ) : (
                      <code className="payload">{(value?.payload ?? t.last_payload).slice(0, 80)}</code>
                    )}
                  </td>
                  <td className="num">{s && s.rate > 0 ? fmtNumber(s.rate, 1) : "—"}</td>
                  <td className="num">{fmtInt(t.count)}</td>
                  <td className="nowrap">{fmtAgo(lastTs)}</td>
                  <td className="mono">{value?.client_id ?? t.last_client ?? ""}</td>
                  {isAdmin && (
                    <td className="nowrap">
                      {t.retained && (
                        <button className="btn small" onClick={() => clearRetained(t.topic)}>
                          Сбросить retain
                        </button>
                      )}{" "}
                      <button className="btn small danger" onClick={() => deleteTopic(t.topic)}>
                        Удалить
                      </button>
                    </td>
                  )}
                </tr>
              );
            })}
            {list && shown.length === 0 && (
              <tr>
                <td colSpan={7} className="muted">
                  Топиков нет
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
}
