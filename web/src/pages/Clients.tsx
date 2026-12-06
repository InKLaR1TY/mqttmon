import { useCallback, useEffect, useState } from "react";
import { Search } from "lucide-react";
import { api, type ClientInfo } from "../api";
import { useLive } from "../live";
import { fmtAgo, fmtInt } from "../format";
import { EmptyState, ErrorState, Inspector, KV, PageHeader, Status, useFeedback } from "../ui";

export function Clients({ isAdmin }: { isAdmin: boolean }) {
  const lv = useLive();
  const { confirm, toast } = useFeedback();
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

  useEffect(() => {
    if (lv.clientsVersion) load();
  }, [lv.clientsVersion, load]);

  async function kick(id: string) {
    const ok = await confirm({
      title: `Отключить клиента ${id}?`,
      body: "Соединение будет разорвано. Если у клиента задан Last Will, брокер опубликует его.",
      confirmLabel: "Отключить",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.kick(id);
      toast(`Клиент ${id} отключён`);
      load();
    } catch (e: any) {
      toast(e.message, "bad");
    }
  }

  async function dropSession(id: string) {
    const ok = await confirm({
      title: `Удалить сессию ${id}?`,
      body: "Сохранённая сессия будет удалена вместе с подписками и очередью недоставленных сообщений.",
      confirmLabel: "Удалить сессию",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.deleteSession(id);
      toast("Сессия удалена");
      if (open === id) setOpen(null);
      load();
    } catch (e: any) {
      toast(e.message, "bad");
    }
  }

  const f = filter.trim().toLowerCase();
  const shown = (list ?? []).filter(
    (c) => (showOffline || c.connected) && (!f || c.client_id.toLowerCase().includes(f) || c.username.toLowerCase().includes(f) || (c.remote_addr ?? "").includes(f)),
  );
  const online = (list ?? []).filter((c) => c.connected).length;
  const sel = (list ?? []).find((c) => c.client_id === open) ?? null;

  return (
    <div className="page">
      <PageHeader title="Клиенты" subtitle={list ? `${online} онлайн из ${list.length} сессий` : "Подключённые MQTT-клиенты и сохранённые сессии"} />
      <div className="toolbar">
        <label className="search">
          <Search size={16} />
          <input type="search" placeholder="ID, пользователь, адрес" value={filter} onChange={(e) => setFilter(e.target.value)} aria-label="Поиск клиентов" />
        </label>
        <label className="check">
          <input type="checkbox" checked={showOffline} onChange={(e) => setShowOffline(e.target.checked)} /> Показывать офлайн-сессии
        </label>
      </div>
      {error && <ErrorState message={error} onRetry={load} />}
      <div className={`split ${sel ? "open" : ""}`}>
        <div className="panel table-wrap">
          <table className="data">
            <thead>
              <tr>
                <th>Статус</th>
                <th>Client ID</th>
                <th>Пользователь</th>
                <th>Адрес</th>
                <th className="num">Подписки</th>
                <th className="num">Вход / выход</th>
                <th>С момента</th>
              </tr>
            </thead>
            <tbody>
              {shown.map((c) => (
                <tr key={c.client_id} className={`click ${open === c.client_id ? "sel" : ""}`} onClick={() => setOpen(open === c.client_id ? null : c.client_id)}>
                  <td>
                    <Status kind={c.connected ? "ok" : "idle"}>{c.connected ? "онлайн" : "офлайн"}</Status>
                  </td>
                  <td>
                    <button className="cell-link mono" aria-expanded={open === c.client_id}>
                      {c.client_id}
                    </button>
                  </td>
                  <td>{c.username || <span className="muted">аноним</span>}</td>
                  <td>
                    <code>{c.remote_addr ?? "—"}</code>
                    {c.tls && <span className="tag">TLS</span>}
                  </td>
                  <td className="num">{c.subscriptions.length}</td>
                  <td className="num">
                    {fmtInt(c.messages_in)} / {fmtInt(c.messages_out)}
                  </td>
                  <td className="nowrap">
                    {c.connected && c.connected_at ? fmtAgo(Date.parse(c.connected_at)) : c.disconnected_at ? `офлайн ${fmtAgo(Date.parse(c.disconnected_at))}` : "—"}
                  </td>
                </tr>
              ))}
              {list && shown.length === 0 && (
                <tr>
                  <td colSpan={7} className="muted">
                    Клиентов нет
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
        {sel && (
          <Inspector title={sel.client_id} onClose={() => setOpen(null)}>
            <KV
              rows={[
                ["Статус", <Status key="s" kind={sel.connected ? "ok" : "idle"}>{sel.connected ? "онлайн" : "офлайн"}</Status>],
                ["Пользователь", sel.username || "аноним"],
                ["Адрес", <code key="a">{sel.remote_addr ?? "—"}</code>],
                ["Протокол", sel.protocol ?? "—"],
                ["Keep alive", sel.connected ? `${sel.keep_alive} с` : "—"],
                ["Чистая сессия", sel.clean_session ? "да" : "нет, сохраняется"],
                ["Last Will", sel.has_will ? "задан" : "нет"],
                ["Сообщений вход / выход", `${fmtInt(sel.messages_in)} / ${fmtInt(sel.messages_out)}`],
                ["В полёте / в очереди", `${sel.inflight} / ${sel.queued}`],
              ]}
            />
            <div>
              <div className="section-title">Подписки</div>
              {sel.subscriptions.length === 0 ? (
                <span className="muted">Нет подписок</span>
              ) : (
                sel.subscriptions.map((s) => (
                  <code key={s.filter} className="chip">
                    {s.filter} <span className="muted">QoS {s.qos}</span>
                  </code>
                ))
              )}
            </div>
            {isAdmin && (
              <div className="inspector-actions">
                {sel.connected ? (
                  <button className="btn danger" onClick={() => kick(sel.client_id)}>
                    Отключить клиента
                  </button>
                ) : (
                  <button className="btn outline-danger" onClick={() => dropSession(sel.client_id)}>
                    Удалить сессию
                  </button>
                )}
              </div>
            )}
          </Inspector>
        )}
        {!sel && list && list.length === 0 && !error && <EmptyState title="Клиентов нет">Ни один MQTT-клиент ещё не подключался.</EmptyState>}
      </div>
    </div>
  );
}
