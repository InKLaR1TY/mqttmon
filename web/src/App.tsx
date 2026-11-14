import { useCallback, useEffect, useState } from "react";
import { api, setUnauthorizedHandler, type Me } from "./api";
import { live, useLive } from "./live";
import { fmtNumber } from "./format";
import { Login } from "./pages/Login";
import { Dashboard } from "./pages/Dashboard";
import { TopicView } from "./pages/TopicView";
import { Clients } from "./pages/Clients";
import { Topics } from "./pages/Topics";
import { Users } from "./pages/Users";
import { Publish } from "./pages/Publish";
import { Broker } from "./pages/Broker";

export type Route =
  | { page: "dashboard" }
  | { page: "topic"; topic: string }
  | { page: "clients" }
  | { page: "topics" }
  | { page: "broker" }
  | { page: "users" }
  | { page: "publish" };

function parseHash(): Route {
  const h = decodeURIComponent(location.hash.replace(/^#\/?/, ""));
  if (h.startsWith("topic/")) return { page: "topic", topic: h.slice(6) };
  switch (h) {
    case "clients":
    case "topics":
    case "broker":
    case "users":
    case "publish":
      return { page: h };
  }
  return { page: "dashboard" };
}

export function href(r: Route): string {
  return r.page === "topic" ? `#/topic/${encodeURIComponent(r.topic)}` : `#/${r.page === "dashboard" ? "" : r.page}`;
}

export function App() {
  const [me, setMe] = useState<Me | null | undefined>(undefined);
  const [route, setRoute] = useState<Route>(parseHash);

  useEffect(() => {
    const onHash = () => setRoute(parseHash());
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  const loggedOut = useCallback(() => {
    live.stop();
    setMe(null);
  }, []);

  useEffect(() => {
    setUnauthorizedHandler(loggedOut);
    api.me().then(setMe, () => setMe(null));
  }, [loggedOut]);

  useEffect(() => {
    if (me) live.start();
  }, [me]);

  if (me === undefined) return <div className="boot">Загрузка…</div>;
  if (me === null) return <Login onLogin={() => api.me().then(setMe)} />;

  const isAdmin = me.role === "admin";
  let page;
  switch (route.page) {
    case "topic":
      page = <TopicView topic={route.topic} isAdmin={isAdmin} />;
      break;
    case "clients":
      page = <Clients isAdmin={isAdmin} />;
      break;
    case "topics":
      page = <Topics isAdmin={isAdmin} />;
      break;
    case "broker":
      page = <Broker />;
      break;
    case "users":
      page = isAdmin ? <Users self={me.username} /> : <Forbidden />;
      break;
    case "publish":
      page = isAdmin ? <Publish /> : <Forbidden />;
      break;
    default:
      page = <Dashboard />;
  }

  return (
    <div className="layout">
      <Header me={me} route={route} onLogout={() => api.logout().finally(loggedOut)} />
      <main className="main">{page}</main>
    </div>
  );
}

function Forbidden() {
  return <div className="empty">Раздел доступен только администратору.</div>;
}

function Header({ me, route, onLogout }: { me: Me; route: Route; onLogout: () => void }) {
  const lv = useLive();
  const st = lv.stats?.broker;
  const items: [Route["page"], string][] = [
    ["dashboard", "Датчики"],
    ["topics", "Топики"],
    ["clients", "Клиенты"],
    ["broker", "Брокер"],
  ];
  if (me.role === "admin") items.push(["publish", "Публикация"], ["users", "Пользователи"]);
  const active = route.page === "topic" ? "dashboard" : route.page;
  return (
    <header className="header">
      <div className="brand">
        <img src="/favicon.svg" alt="" width={26} height={26} />
        <span>MQTT Monitor</span>
      </div>
      <nav className="nav" aria-label="Разделы">
        {items.map(([p, label]) => (
          <a key={p} href={href({ page: p } as Route)} className={active === p ? "active" : ""} aria-current={active === p ? "page" : undefined}>
            {label}
          </a>
        ))}
      </nav>
      <div className="header-right">
        <span className={`dot ${lv.connected ? "ok" : "bad"}`} title={lv.connected ? "Онлайн-обновление активно" : "Нет связи с брокером"} />
        {st && (
          <span className="hdr-stat" title="Сообщений в секунду: входящие / исходящие">
            {fmtNumber(st.rate_in, 1)} ↓ / {fmtNumber(st.rate_out, 1)} ↑ сообщ/с
          </span>
        )}
        <span className="user" title={`Роль: ${me.role}`}>
          {me.username}
        </span>
        <button className="btn ghost small" onClick={onLogout}>
          Выйти
        </button>
      </div>
    </header>
  );
}
