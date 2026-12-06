import { useCallback, useEffect, useState } from "react";
import { Search } from "lucide-react";
import { api, type TopicInfo } from "../api";
import { useLive } from "../live";
import { fmtAgo, fmtInt, fmtNumber, fmtTime } from "../format";
import { href } from "../App";
import { ErrorState, Inspector, KV, PageHeader, useFeedback } from "../ui";

type Kind = "all" | "sensors" | "other" | "sys";

const kindOf = (t: string): Exclude<Kind, "all"> => (t.startsWith("$") ? "sys" : t.startsWith("sensors/") ? "sensors" : "other");

export function Topics({ isAdmin }: { isAdmin: boolean }) {
  const lv = useLive();
  const { confirm, toast } = useFeedback();
  const [list, setList] = useState<TopicInfo[] | null>(null);
  const [filter, setFilter] = useState("");
  const [kind, setKind] = useState<Kind>("all");
  const [open, setOpen] = useState<string | null>(null);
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
    const ok = await confirm({
      title: "Сбросить retained-сообщение?",
      body: (
        <>
          Топик <code>{topic}</code>: новые подписчики перестанут получать сохранённое значение.
        </>
      ),
      confirmLabel: "Сбросить retain",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.clearRetained(topic);
      toast("Retained-сообщение удалено");
      load();
    } catch (e: any) {
      toast(e.message, "bad");
    }
  }

  async function deleteTopic(topic: string) {
    const ok = await confirm({
      title: "Удалить историю топика?",
      body: (
        <>
          История топика <code>{topic}</code> будет удалена без возможности восстановления.
        </>
      ),
      confirmLabel: "Удалить историю",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.deleteTopic(topic);
      toast("История удалена");
      if (open === topic) setOpen(null);
      load();
    } catch (e: any) {
      toast(e.message, "bad");
    }
  }

  const f = filter.trim().toLowerCase();
  const shown = (list ?? []).filter((t) => (kind === "all" || kindOf(t.topic) === kind) && (!f || t.topic.toLowerCase().includes(f)));
  const sel = (list ?? []).find((t) => t.topic === open) ?? null;
  const selLive = sel ? lv.topics.get(sel.topic) : undefined;

  return (
    <div className="page">
      <PageHeader title="Топики" subtitle={list ? `${list.length} топиков с сохранённой историей` : "Все топики, по которым есть данные"} />
      <div className="toolbar">
        <label className="search">
          <Search size={16} />
          <input type="search" placeholder="Поиск по топику" value={filter} onChange={(e) => setFilter(e.target.value)} aria-label="Поиск топиков" />
        </label>
        <div className="seg" role="group" aria-label="Тип топиков">
          {(
            [
              ["all", "Все"],
              ["sensors", "Устройства"],
              ["other", "Прочие"],
              ["sys", "$SYS"],
            ] as [Kind, string][]
          ).map(([k, label]) => (
            <button key={k} className={kind === k ? "on" : ""} aria-pressed={kind === k} onClick={() => setKind(k)}>
              {label}
            </button>
          ))}
        </div>
      </div>
      {error && <ErrorState message={error} onRetry={load} />}
      <div className={`split ${sel ? "open" : ""}`}>
        <div className="panel table-wrap">
          <table className="data">
            <thead>
              <tr>
                <th>Топик</th>
                <th>Последнее значение</th>
                <th className="num">Сообщ/с</th>
                <th className="num">Всего</th>
                <th>Обновлено</th>
              </tr>
            </thead>
            <tbody>
              {shown.map((t) => {
                const s = lv.topics.get(t.topic);
                const lastTs = Math.max(t.last_ts, s?.last.t ?? 0);
                const payload = s?.last.payload ?? t.last_payload;
                const isWord = /^\s*(true|false|on|off|open|closed|online|offline|yes|no)\s*$/i.test(payload);
                const value = isWord ? null : (s?.last.value ?? t.last_value);
                return (
                  <tr key={t.topic} className={`click ${open === t.topic ? "sel" : ""}`} onClick={() => setOpen(open === t.topic ? null : t.topic)}>
                    <td>
                      <code className="trunc" title={t.topic}>
                        {t.topic}
                      </code>
                      {t.retained && <span className="tag">retain</span>}
                    </td>
                    <td>
                      {value !== null ? (
                        <b>
                          {fmtNumber(value)} {t.unit ?? ""}
                        </b>
                      ) : (
                        <code className="trunc">{payload.slice(0, 80)}</code>
                      )}
                    </td>
                    <td className="num">{s && s.rate > 0 ? fmtNumber(s.rate, 1) : "—"}</td>
                    <td className="num">{fmtInt(t.count)}</td>
                    <td className="nowrap">{fmtAgo(lastTs)}</td>
                  </tr>
                );
              })}
              {list && shown.length === 0 && (
                <tr>
                  <td colSpan={5} className="muted">
                    Топиков нет
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
        {sel && (
          <Inspector title={sel.topic} onClose={() => setOpen(null)}>
            <KV
              rows={[
                ["Обновлено", fmtTime(Math.max(sel.last_ts, selLive?.last.t ?? 0), true)],
                ["Сообщений", fmtInt(sel.count)],
                ["Первое сообщение", fmtTime(sel.first_ts, true)],
                ["Источник", <code key="c">{selLive?.last.client_id || sel.last_client || "—"}</code>],
                ["Retained", sel.retained ? "да" : "нет"],
              ]}
            />
            <div>
              <div className="section-title">Последние данные</div>
              <div className="codeblock">
                <pre>{selLive?.last.payload ?? sel.last_payload}</pre>
              </div>
            </div>
            <div className="inspector-actions">
              <a className="btn" href={href({ page: "topic", topic: sel.topic })}>
                График и сообщения
              </a>
              {isAdmin && sel.retained && (
                <button className="btn" onClick={() => clearRetained(sel.topic)}>
                  Сбросить retain
                </button>
              )}
              {isAdmin && (
                <button className="btn outline-danger" onClick={() => deleteTopic(sel.topic)}>
                  Удалить историю
                </button>
              )}
            </div>
          </Inspector>
        )}
      </div>
    </div>
  );
}
