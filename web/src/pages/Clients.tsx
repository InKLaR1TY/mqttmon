import { Fragment, useCallback, useEffect, useState } from "react";
import { api, type ClientInfo } from "../api";
import { useLive } from "../live";
import { fmtAgo, fmtInt } from "../format";

export function Clients({ isAdmin }: { isAdmin: boolean }) {
  const lv = useLive();
  const [list, setList] = useState<ClientInfo[] | null>(null);
  const [filter, setFilter] = useState("");
  const [showOffline, setShowOffline] = useState(true);
  const [open, setOpen] = useState<string | null>(null);
  const [error, setError] = useState("");

  const load = useCallback(() => {
    api.clients().then(
      (l) => {
        setList(l);
        setError("");
      },
      (e) => setError(e.message),
    );
  }, []);

  useEffect(() => {
    load();
    const t = window.setInterval(load, 5000);
    return () => window.clearInterval(t);
  }, [load]);

  // A client connected or disconnected: refresh right away.
  useEffect(() => {
    if (lv.clientsVersion) load();
  }, [lv.clientsVersion, load]);

  async function kick(id: string) {
    if (!confirm(`Отключить клиента ${id}? Будет опубликовано его «последнее желание» (Last Will), если оно задано.`)) return;
    try {
      await api.kick(id);
      load();
    } catch (e: any) {
      alert(e.message);
    }
  }

  async function dropSession(id: string) {
    if (!confirm(`Удалить сохранённую сессию ${id} вместе с подписками и очередью сообщений?`)) return;
    try {
      await api.deleteSession(id);
      load();
    } catch (e: any) {
      alert(e.message);
    }
  }

  const f = filter.trim().toLowerCase();
  const shown = (list ?? []).filter(
    (c) => (showOffline || c.connected) && (!f || c.client_id.toLowerCase().includes(f) || c.username.toLowerCase().includes(f) || (c.remote_addr ?? "").includes(f)),
  );
  const online = (list ?? []).filter((c) => c.connected).length;

  return (
    <div className="page">
      <div className="toolbar">
        <h1>
          Клиенты <span className="muted">{list ? `${online} онлайн из ${list.length}` : ""}</span>
        </h1>
        <div className="toolbar-right">
          <label className="check">
            <input type="checkbox" checked={showOffline} onChange={(e) => setShowOffline(e.target.checked)} /> офлайн-сессии
          </label>
          <input className="search" placeholder="ID, пользователь, адрес…" value={filter} onChange={(e) => setFilter(e.target.value)} aria-label="Фильтр клиентов" />
        </div>
      </div>
      {error && <div className="alert">{error}</div>}
      <div className="card table-wrap">
        <table>
          <thead>
            <tr>
              <th>Статус</th>
              <th>Client ID</th>
              <th>Пользователь</th>
              <th>Адрес</th>
              <th>Протокол</th>
              <th className="num">Keep alive</th>
              <th className="num">Подписки</th>
              <th className="num">Вход / выход</th>
              <th className="num">Очередь</th>
              <th>С момента</th>
              {isAdmin && <th />}
            </tr>
          </thead>
          <tbody>
            {shown.map((c) => (
              <Fragment key={c.client_id}>
                <tr className={open === c.client_id ? "open" : ""}>
                  <td>
                    <span className={`badge ${c.connected ? "ok" : ""}`}>{c.connected ? "онлайн" : "офлайн"}</span>
                  </td>
                  <td className="mono">
                    <button className="link" onClick={() => setOpen(open === c.client_id ? null : c.client_id)} aria-expanded={open === c.client_id}>
                      {c.client_id}
                    </button>
                  </td>
                  <td>{c.username || <span className="muted">аноним</span>}</td>
                  <td className="mono">
                    {c.remote_addr ?? "—"} {c.tls && <span className="badge small ok">TLS</span>}
                  </td>
                  <td>{c.protocol ?? "—"}</td>
                  <td className="num">{c.connected ? `${c.keep_alive} с` : "—"}</td>
                  <td className="num">{c.subscriptions.length}</td>
                  <td className="num">
                    {fmtInt(c.messages_in)} / {fmtInt(c.messages_out)}
                  </td>
                  <td className="num">{c.inflight + c.queued}</td>
                  <td className="nowrap">
                    {c.connected && c.connected_at ? fmtAgo(Date.parse(c.connected_at)) : c.disconnected_at ? `офлайн ${fmtAgo(Date.parse(c.disconnected_at))}` : "—"}
                  </td>
                  {isAdmin && (
                    <td className="nowrap">
                      {c.connected ? (
                        <button className="btn small danger" onClick={() => kick(c.client_id)}>
                          Отключить
                        </button>
                      ) : (
                        <button className="btn small" onClick={() => dropSession(c.client_id)}>
                          Удалить сессию
                        </button>
                      )}
                    </td>
                  )}
                </tr>
                {open === c.client_id && (
                  <tr className="details">
                    <td colSpan={isAdmin ? 11 : 10}>
                      <div className="detail-grid">
                        <div>
                          <b>Чистая сессия:</b> {c.clean_session ? "да" : "нет (сохраняется)"}
                        </div>
                        <div>
                          <b>Last Will:</b> {c.has_will ? "задано" : "нет"}
                        </div>
                        <div>
                          <b>Неподтверждённых QoS 1:</b> {c.inflight}, <b>в очереди:</b> {c.queued}
                        </div>
                      </div>
                      <div className="subs">
                        {c.subscriptions.length === 0 ? (
                          <span className="muted">Нет подписок</span>
                        ) : (
                          c.subscriptions.map((s) => (
                            <code key={s.filter} className="chip">
                              {s.filter} <span className="muted">QoS {s.qos}</span>
                            </code>
                          ))
                        )}
                      </div>
                    </td>
                  </tr>
                )}
              </Fragment>
            ))}
            {list && shown.length === 0 && (
              <tr>
                <td colSpan={11} className="muted">
                  Клиентов нет
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
}
