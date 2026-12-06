import { useCallback, useEffect, useState, type ReactNode } from "react";
import { Activity, Bell, BellRing, ChevronDown, Cpu, LogOut, Plug, Radio, ScrollText, Send, Server, Siren, Tag, Users as UsersIcon, UserCog, ShieldAlert } from "lucide-react";
import { api, api2, setUnauthorizedHandler, type Me } from "./api";
import { live, useLive } from "./live";
import { FeedbackProvider, EmptyState, useFeedback } from "./ui";
import { Login } from "./pages/Login";
import { Devices } from "./pages/Devices";
import { DeviceView } from "./pages/DeviceView";
import { TopicView } from "./pages/TopicView";
import { Clients } from "./pages/Clients";
import { Topics } from "./pages/Topics";
import { Users } from "./pages/Users";
import { Publish } from "./pages/Publish";
import { Broker } from "./pages/Broker";
import { Connect } from "./pages/Connect";
import { Configure } from "./pages/Configure";
import { Monitor } from "./pages/Monitor";
import { Events } from "./pages/Events";
import { Rules } from "./pages/Rules";

export type Route =
  | { page: "dashboard" }
  | { page: "device"; name: string }
  | { page: "topic"; topic: string }
  | { page: "clients" }
  | { page: "topics" }
  | { page: "broker" }
  | { page: "users" }
  | { page: "publish" }
  | { page: "connect"; preset?: string }
  | { page: "configure"; id: string }
  | { page: "monitor" }
  | { page: "events" }
  | { page: "rules" };

function parseHash(): Route {
  const h = decodeURIComponent(location.hash.replace(/^#\/?/, ""));
  if (h.startsWith("topic/")) return { page: "topic", topic: h.slice(6) };
  if (h.startsWith("device/")) return { page: "device", name: h.slice(7) };
  if (h.startsWith("configure/")) return { page: "configure", id: h.slice(10) };
  if (h.startsWith("connect/")) return { page: "connect", preset: h.slice(8) };
  switch (h) {
    case "clients":
    case "topics":
    case "broker":
    case "users":
    case "publish":
    case "connect":
    case "monitor":
    case "events":
    case "rules":
      return { page: h };
  }
  return { page: "dashboard" };
}

export function href(r: Route): string {
  if (r.page === "topic") return `#/topic/${encodeURIComponent(r.topic)}`;
  if (r.page === "device") return `#/device/${encodeURIComponent(r.name)}`;
  if (r.page === "configure") return `#/configure/${encodeURIComponent(r.id)}`;
  if (r.page === "connect" && r.preset) return `#/connect/${r.preset}`;
  return `#/${r.page === "dashboard" ? "" : r.page}`;
}

type NavPage = Route["page"];

interface NavItem {
  page: NavPage;
  label: string;
  icon: ReactNode;
}

const ICON = { size: 18, strokeWidth: 1.75 };

function navGroups(isAdmin: boolean): { title: string; items: NavItem[] }[] {
  const groups: { title: string; items: NavItem[] }[] = [
    {
      title: "Мониторинг",
      items: [
        { page: "dashboard", label: "Устройства", icon: <Cpu {...ICON} /> },
        { page: "monitor", label: "Монитор", icon: <Radio {...ICON} /> },
        { page: "events", label: "События", icon: <ScrollText {...ICON} /> },
      ],
    },
  ];
  if (isAdmin)
    groups.push({
      title: "Управление",
      items: [
        { page: "connect", label: "Подключить устройство", icon: <Plug {...ICON} /> },
        { page: "rules", label: "Правила", icon: <Siren {...ICON} /> },
        { page: "publish", label: "Публикация", icon: <Send {...ICON} /> },
        { page: "users", label: "Пользователи", icon: <UserCog {...ICON} /> },
      ],
    });
  groups.push({
    title: "Система",
    items: [
      { page: "clients", label: "Клиенты", icon: <UsersIcon {...ICON} /> },
      { page: "topics", label: "Топики", icon: <Tag {...ICON} /> },
      { page: "broker", label: "Брокер", icon: <Server {...ICON} /> },
    ],
  });
  return groups;
}

function activeNav(r: Route): NavPage {
  if (r.page === "device" || r.page === "configure") return "dashboard";
  if (r.page === "topic") return r.topic.startsWith("sensors/") ? "dashboard" : "topics";
  return r.page;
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
  if (me === null)
    return (
      <FeedbackProvider>
        <Login onLogin={() => api.me().then(setMe)} />
      </FeedbackProvider>
    );

  const isAdmin = me.role === "admin";
  const adminOnly = (node: ReactNode) => (isAdmin ? node : <Forbidden />);
  let page: ReactNode;
  switch (route.page) {
    case "topic":
      page = <TopicView key={route.topic} topic={route.topic} isAdmin={isAdmin} />;
      break;
    case "device":
      page = <DeviceView key={route.name} name={route.name} isAdmin={isAdmin} />;
      break;
    case "clients":
      page = <Clients isAdmin={isAdmin} />;
      break;
    case "topics":
      page = <Topics isAdmin={isAdmin} />;
      break;
    case "broker":
      page = <Broker isAdmin={isAdmin} />;
      break;
    case "users":
      page = adminOnly(<Users self={me.username} />);
      break;
    case "publish":
      page = adminOnly(<Publish />);
      break;
    case "connect":
      page = adminOnly(<Connect key={route.preset ?? ""} preset={route.preset} />);
      break;
    case "configure":
      page = adminOnly(<Configure key={route.id} id={route.id} />);
      break;
    case "monitor":
      page = <Monitor />;
      break;
    case "events":
      page = <Events />;
      break;
    case "rules":
      page = adminOnly(<Rules />);
      break;
    default:
      page = <Devices isAdmin={isAdmin} />;
  }

  return (
    <FeedbackProvider>
      <div className="app">
        <Sidebar isAdmin={isAdmin} active={activeNav(route)} />
        <div className="workspace">
          <TopBar me={me} onLogout={() => api.logout().finally(loggedOut)} />
          <main className="content">{page}</main>
        </div>
      </div>
    </FeedbackProvider>
  );
}

function Forbidden() {
  return (
    <EmptyState icon={<ShieldAlert size={28} strokeWidth={1.5} />} title="Нет доступа">
      Этот раздел доступен только администратору.
    </EmptyState>
  );
}

function Sidebar({ isAdmin, active }: { isAdmin: boolean; active: NavPage }) {
  return (
    <aside className="sidebar">
      <a className="brand" href="#/" style={{ textDecoration: "none" }}>
        <Activity size={20} strokeWidth={2} />
        <span>MQTT Monitor</span>
      </a>
      <nav aria-label="Разделы">
        {navGroups(isAdmin).map((g) => (
          <div className="nav-group" key={g.title}>
            <div className="nav-title">{g.title}</div>
            {g.items.map((it) => (
              <a key={it.page} href={href({ page: it.page } as Route)} className={`nav-link ${active === it.page ? "active" : ""}`} aria-current={active === it.page ? "page" : undefined} title={it.label}>
                {it.icon}
                <span>{it.label}</span>
              </a>
            ))}
          </div>
        ))}
      </nav>
    </aside>
  );
}

function TopBar({ me, onLogout }: { me: Me; onLogout: () => void }) {
  const lv = useLive();
  const [open, setOpen] = useState(false);

  useEffect(() => {
    if (!open) return;
    const close = () => setOpen(false);
    const key = (e: KeyboardEvent) => e.key === "Escape" && close();
    window.addEventListener("click", close);
    window.addEventListener("keydown", key);
    return () => {
      window.removeEventListener("click", close);
      window.removeEventListener("keydown", key);
    };
  }, [open]);

  return (
    <header className="topbar">
      <span className="conn" role="status">
        <span className={`dot ${lv.connected ? "ok" : "bad"}`} aria-hidden="true" />
        {lv.connected ? "Онлайн-обновление активно" : "Нет связи с брокером"}
      </span>
      <div className="topbar-right">
        <AlertBell />
        <div className="menu-wrap">
          <button
            className="user-btn"
            aria-haspopup="menu"
            aria-expanded={open}
            onClick={(e) => {
              e.stopPropagation();
              setOpen((v) => !v);
            }}
          >
            {me.username}
            <span className="muted small">{me.role === "admin" ? "администратор" : me.role === "viewer" ? "наблюдатель" : me.role}</span>
            <ChevronDown size={14} />
          </button>
          {open && (
            <div className="menu" role="menu">
              <div className="menu-head">
                <div>{me.username}</div>
                <div className="muted small">mqttmon {me.version}</div>
              </div>
              <button role="menuitem" onClick={onLogout}>
                <LogOut size={16} /> Выйти
              </button>
            </div>
          )}
        </div>
      </div>
    </header>
  );
}

const SEEN_KEY = "mqttmon.events.seen";

function AlertBell() {
  const lv = useLive();
  const { toast } = useFeedback();
  const [unseen, setUnseen] = useState(0);
  const [active, setActive] = useState(0);
  const [seenId, setSeenId] = useState(() => Number(localStorage.getItem(SEEN_KEY) || 0));

  const refresh = useCallback(async () => {
    try {
      const [news, all] = await Promise.all([api2.events({ level: "alert", since_id: seenId, limit: 1 }), api2.events({ limit: 1 })]);
      setUnseen(news.total);
      setActive(all.active_alerts);
      if (!seenId && all.items.length) {
        localStorage.setItem(SEEN_KEY, String(all.items[0].id));
        setSeenId(all.items[0].id);
      }
    } catch {
      return;
    }
  }, [seenId]);

  useEffect(() => {
    refresh();
    const t = window.setInterval(refresh, 30_000);
    return () => window.clearInterval(t);
  }, [refresh]);

  useEffect(
    () =>
      lv.onEvent((e) => {
        if (e.kind === "rule_fired") {
          toast(e.message, "bad");
          setUnseen((n) => n + 1);
          setActive((n) => n + 1);
        } else if (e.kind === "rule_cleared") {
          toast(e.message, "ok");
          setActive((n) => Math.max(0, n - 1));
        }
      }),
    [lv, toast],
  );

  useEffect(() => {
    const onHash = () => {
      if (location.hash.startsWith("#/events")) {
        api2.events({ limit: 1 }).then((p) => {
          if (p.items.length) {
            localStorage.setItem(SEEN_KEY, String(p.items[0].id));
            setSeenId(p.items[0].id);
          }
          setUnseen(0);
        }, () => undefined);
      }
    };
    onHash();
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  const title = `${active ? `Активных оповещений: ${active}. ` : ""}${unseen ? `Новых: ${unseen}` : "Новых оповещений нет"}`;
  return (
    <a className={`bell ${active ? "alarm" : ""}`} href={href({ page: "events" })} title={title} aria-label={title}>
      {active || unseen ? <BellRing size={18} /> : <Bell size={18} />}
      {unseen > 0 && <span className="badge">{unseen > 99 ? "99+" : unseen}</span>}
      {active > 0 && <span className="bell-text">{active} акт.</span>}
    </a>
  );
}
