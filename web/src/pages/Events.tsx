import { useCallback, useEffect, useState } from "react";
import { ChevronLeft, ChevronRight, CircleAlert, Info, LogIn, Plug, Search, Siren, TriangleAlert, Unplug, Settings2 } from "lucide-react";
import { api2, type EventItem, type EventsPage } from "../api";
import { useLive } from "../live";
import { fmtAgo, fmtTime } from "../format";
import { ErrorState, PageHeader } from "../ui";

const CATS: [string, string, string][] = [
  ["all", "Все", ""],
  ["alerts", "Оповещения", "rule_fired,rule_cleared"],
  ["clients", "Подключения", "client_connected,client_disconnected"],
  ["logins", "Входы в панель", "login,login_failed"],
  ["admin", "Устройства и настройки", "device_created,device_deleted,settings"],
];

const PAGE = 50;

function icon(e: EventItem) {
  const p = { size: 16 };
  switch (e.kind) {
    case "rule_fired":
      return <Siren {...p} />;
    case "rule_cleared":
      return <Info {...p} />;
    case "client_connected":
      return <Plug {...p} />;
    case "client_disconnected":
      return <Unplug {...p} />;
    case "login":
    case "login_failed":
      return <LogIn {...p} />;
    default:
      return e.level === "warn" ? <TriangleAlert {...p} /> : e.level === "alert" ? <CircleAlert {...p} /> : <Settings2 {...p} />;
  }
}

const KIND_RU: Record<string, string> = {
  rule_fired: "правило сработало",
  rule_cleared: "норма",
  client_connected: "подключение",
  client_disconnected: "отключение",
  login: "вход",
  login_failed: "неудачный вход",
  device_created: "устройство",
  device_deleted: "устройство",
  settings: "настройки",
};

export function Events() {
  const lv = useLive();
  const [cat, setCat] = useState("all");
  const [level, setLevel] = useState("");
  const [q, setQ] = useState("");
  const [page, setPage] = useState(0);
  const [data, setData] = useState<EventsPage | null>(null);
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    try {
      const kind = CATS.find((c) => c[0] === cat)?.[2] ?? "";
      setData(await api2.events({ kind, level, q: q.trim(), limit: PAGE, offset: page * PAGE }));
      setError("");
    } catch (e: any) {
      setError(e.message ?? String(e));
    }
  }, [cat, level, q, page]);

  useEffect(() => {
    const t = window.setTimeout(load, q ? 250 : 0);
    return () => window.clearTimeout(t);
  }, [load, q]);

  useEffect(() => {
    if (page === 0 && lv.eventsVersion > 0) load();
  }, [lv.eventsVersion]);

  const pages = data ? Math.max(1, Math.ceil(data.total / PAGE)) : 1;

  return (
    <div className="page">
      <PageHeader
        title="События"
        subtitle="Журнал брокера: подключения и отключения устройств, Last Will, срабатывания правил, входы в панель."
        actions={data && data.active_alerts > 0 ? <span className="pill bad">активных оповещений: {data.active_alerts}</span> : undefined}
      />
      <div className="toolbar">
        <div className="seg" role="group" aria-label="Категория">
          {CATS.map(([k, l]) => (
            <button key={k} className={cat === k ? "on" : ""} aria-pressed={cat === k} onClick={() => (setCat(k), setPage(0))}>
              {l}
            </button>
          ))}
        </div>
        <select value={level} onChange={(e) => (setLevel(e.target.value), setPage(0))} aria-label="Важность">
          <option value="">любая важность</option>
          <option value="alert">оповещения</option>
          <option value="warn">предупреждения</option>
          <option value="info">информация</option>
        </select>
        <label className="search">
          <Search size={16} />
          <input type="search" placeholder="Поиск по тексту или источнику" value={q} onChange={(e) => (setQ(e.target.value), setPage(0))} aria-label="Поиск событий" />
        </label>
      </div>
      {error && <ErrorState message={error} onRetry={load} />}
      <div className="panel">
        <ul className="events">
          {data?.items.map((e) => (
            <li key={e.id} className={`ev ${e.level}`}>
              <span className="ev-ico">{icon(e)}</span>
              <span className="ev-msg">
                {e.message}
                <span className="ev-meta">
                  {KIND_RU[e.kind] ?? e.kind}
                  {e.source && (
                    <>
                      {" · "}
                      <code>{e.source}</code>
                    </>
                  )}
                </span>
              </span>
              <span className="ev-time" title={new Date(e.ts).toLocaleString("ru-RU")}>
                {fmtTime(e.ts, true)}
                <span className="muted small">{fmtAgo(e.ts)}</span>
              </span>
            </li>
          ))}
          {data && data.items.length === 0 && <li className="ev muted">Событий не найдено.</li>}
          {!data && !error && <li className="ev muted">Загрузка…</li>}
        </ul>
        {data && data.total > PAGE && (
          <div className="pager">
            <button className="btn sm" disabled={page === 0} onClick={() => setPage(page - 1)}>
              <ChevronLeft size={14} /> Новее
            </button>
            <span className="muted small">
              страница {page + 1} из {pages} · всего {data.total}
            </span>
            <button className="btn sm" disabled={page + 1 >= pages} onClick={() => setPage(page + 1)}>
              Старше <ChevronRight size={14} />
            </button>
          </div>
        )}
      </div>
    </div>
  );
}
