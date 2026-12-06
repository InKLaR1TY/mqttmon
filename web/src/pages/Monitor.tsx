import { Fragment, useEffect, useRef, useState, type FormEvent } from "react";
import { ChevronDown, ChevronRight, Eraser, Pause, Play, Search } from "lucide-react";
import { fmtNumber } from "../format";
import { validFilter } from "../topics";
import { CopyButton, PageHeader, Status } from "../ui";

interface StreamMsg {
  topic: string;
  payload: string;
  size: number;
  value: number | null;
  unit?: string;
  fields?: number;
  t: number;
  qos: number;
  retain: boolean;
  client_id: string;
}

interface Row extends StreamMsg {
  seq: number;
}

const MAX_ROWS = 1000;

function pretty(p: string): string | null {
  const s = p.trim();
  if (!s.startsWith("{") && !s.startsWith("[")) return null;
  try {
    return JSON.stringify(JSON.parse(s), null, 2);
  } catch {
    return null;
  }
}

function fmtClock(ms: number): string {
  const d = new Date(ms);
  return d.toLocaleTimeString("ru-RU", { hour: "2-digit", minute: "2-digit", second: "2-digit" }) + "." + String(d.getMilliseconds()).padStart(3, "0");
}

export function Monitor() {
  const [filterInput, setFilterInput] = useState("#");
  const [filter, setFilter] = useState("#");
  const [rows, setRows] = useState<Row[]>([]);
  const [paused, setPaused] = useState(false);
  const [state, setState] = useState<"connecting" | "open" | "closed">("connecting");
  const [search, setSearch] = useState("");
  const [open, setOpen] = useState<Set<number>>(new Set());
  const [dropped, setDropped] = useState(0);
  const [skipped, setSkipped] = useState(0);
  const [rate, setRate] = useState(0);
  const pausedRef = useRef(paused);
  const seq = useRef(0);
  const arrivals = useRef<number[]>([]);
  pausedRef.current = paused;

  useEffect(() => {
    let ws: WebSocket | null = null;
    let timer: number | undefined;
    let stopped = false;
    const connect = () => {
      setState("connecting");
      const proto = location.protocol === "https:" ? "wss" : "ws";
      ws = new WebSocket(`${proto}://${location.host}/api/ws?stream=${encodeURIComponent(filter)}`);
      ws.onopen = () => setState("open");
      ws.onmessage = (ev) => {
        let msg: any;
        try {
          msg = JSON.parse(ev.data);
        } catch {
          return;
        }
        if (msg.type !== "stream") return;
        const list = msg.data as StreamMsg[];
        const now = Date.now();
        for (let i = 0; i < list.length; i++) arrivals.current.push(now);
        if (msg.dropped) setDropped((d) => d + msg.dropped);
        if (pausedRef.current) {
          setSkipped((n) => n + list.length);
          return;
        }
        setRows((cur) => {
          const add = list.map((m) => ({ ...m, seq: ++seq.current })).reverse();
          return [...add, ...cur].slice(0, MAX_ROWS);
        });
      };
      ws.onclose = () => {
        setState("closed");
        if (!stopped) timer = window.setTimeout(connect, 2000);
      };
    };
    connect();
    const rt = window.setInterval(() => {
      const now = Date.now();
      arrivals.current = arrivals.current.filter((t) => now - t < 5000);
      setRate(arrivals.current.length / 5);
    }, 1000);
    return () => {
      stopped = true;
      window.clearTimeout(timer);
      window.clearInterval(rt);
      ws?.close();
    };
  }, [filter]);

  function apply(e: FormEvent) {
    e.preventDefault();
    if (!validFilter(filterInput)) return;
    setRows([]);
    setOpen(new Set());
    setFilter(filterInput);
  }

  function toggle(n: number) {
    setOpen((s) => {
      const x = new Set(s);
      if (x.has(n)) x.delete(n);
      else x.add(n);
      return x;
    });
  }

  const q = search.trim().toLowerCase();
  const shown = q ? rows.filter((r) => r.topic.toLowerCase().includes(q) || r.payload.toLowerCase().includes(q) || r.client_id.toLowerCase().includes(q)) : rows;

  return (
    <div className="page">
      <PageHeader
        title="Монитор сообщений"
        subtitle="Все сообщения, проходящие через брокер, в реальном времени. Удобно для отладки датчиков и демонстрации."
        actions={
          <Status kind={state === "open" ? (paused ? "warn" : "ok") : state === "connecting" ? "idle" : "bad"}>
            {state === "open" ? (paused ? "пауза" : "поток идёт") : state === "connecting" ? "подключение…" : "нет связи"}
          </Status>
        }
      />
      <div className="toolbar">
        <form onSubmit={apply} className="toolbar" style={{ gap: 8 }}>
          <input className="mono" value={filterInput} onChange={(e) => setFilterInput(e.target.value.trim())} aria-label="Шаблон топика" aria-invalid={!validFilter(filterInput)} style={{ width: 260 }} placeholder="sensors/#" />
          <button className="btn" disabled={!validFilter(filterInput) || filterInput === filter}>
            Применить шаблон
          </button>
        </form>
        <label className="search">
          <Search size={16} />
          <input type="search" placeholder="Поиск по топику, данным, клиенту" value={search} onChange={(e) => setSearch(e.target.value)} aria-label="Поиск" />
        </label>
        <span className="grow" />
        <span className="muted small">
          {fmtNumber(rate, 1)} сообщ/с · показано {shown.length} из {rows.length}
          {skipped > 0 && ` · на паузе пропущено ${skipped}`}
          {dropped > 0 && ` · не показано из-за нагрузки ${dropped}`}
        </span>
        <button className="btn" onClick={() => (setPaused((p) => !p), setSkipped(0))}>
          {paused ? <Play size={16} /> : <Pause size={16} />} {paused ? "Продолжить" : "Пауза"}
        </button>
        <button className="btn" onClick={() => (setRows([]), setOpen(new Set()), setDropped(0), setSkipped(0))}>
          <Eraser size={16} /> Очистить
        </button>
      </div>
      <div className="panel">
        <div className="table-wrap monitor-wrap">
          <table className="data monitor">
            <thead>
              <tr>
                <th style={{ width: 28 }} />
                <th style={{ width: 110 }}>Время</th>
                <th>Топик</th>
                <th>Данные</th>
                <th className="num">Значение</th>
                <th>Клиент</th>
                <th className="num">QoS</th>
              </tr>
            </thead>
            <tbody>
              {shown.map((r) => {
                const isOpen = open.has(r.seq);
                const pj = isOpen ? pretty(r.payload) : null;
                return (
                  <Fragment key={r.seq}>
                    <tr className="click" onClick={() => toggle(r.seq)}>
                      <td className="muted">{isOpen ? <ChevronDown size={14} /> : <ChevronRight size={14} />}</td>
                      <td className="nowrap mono small">{fmtClock(r.t)}</td>
                      <td>
                        <code>{r.topic}</code>
                        {r.retain && <span className="tag">retain</span>}
                      </td>
                      <td>
                        <code className="trunc" style={{ maxWidth: 420 }}>
                          {r.payload}
                        </code>
                        {!!r.fields && <span className="tag">полей: {r.fields}</span>}
                      </td>
                      <td className="num nowrap">{r.value !== null ? `${fmtNumber(r.value)}${r.unit ? " " + r.unit : ""}` : "—"}</td>
                      <td className="nowrap">
                        <code className="muted">{r.client_id}</code>
                      </td>
                      <td className="num">{r.qos}</td>
                    </tr>
                    {isOpen && (
                      <tr className="expanded">
                        <td />
                        <td colSpan={6}>
                          <div className="codeblock">
                            <pre>{pj ?? r.payload}</pre>
                            <span className="copy">
                              <CopyButton text={r.payload} />
                            </span>
                          </div>
                          <div className="muted small" style={{ marginTop: 6 }}>
                            {r.size} байт · {new Date(r.t).toLocaleString("ru-RU")} · клиент {r.client_id || "—"}
                          </div>
                        </td>
                      </tr>
                    )}
                  </Fragment>
                );
              })}
              {shown.length === 0 && (
                <tr>
                  <td colSpan={7} className="muted">
                    {rows.length ? "Ничего не найдено." : `Ожидание сообщений в ${filter}…`}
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
