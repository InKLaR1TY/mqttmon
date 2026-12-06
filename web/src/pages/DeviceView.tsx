import { useState, type FormEvent } from "react";
import { ChevronLeft, Cpu, Send, SlidersHorizontal, Trash2 } from "lucide-react";
import { api } from "../api";
import { useDevices, deleteDevice, type Device } from "../devices";
import { fmtAgo, fmtTime } from "../format";
import { href } from "../App";
import { KIND_LABEL } from "../kinds";
import { DeviceStatus, MetricRow } from "../deviceParts";
import { EmptyState, KV, PageHeader, Skeletons, useFeedback } from "../ui";

export function DeviceView({ name, isAdmin }: { name: string; isAdmin: boolean }) {
  const { devices, loaded } = useDevices();
  const { confirm, toast } = useFeedback();
  const d = devices.find((x) => x.id === name);

  async function remove() {
    if (!d) return;
    let withHistory = true;
    const ok = await confirm({
      title: `Удалить устройство ${d.name}?`,
      body: (
        <div className="form" style={{ gap: 10 }}>
          <span>
            Будет удалено устройство <b>{d.name}</b>
            {d.profile ? " и его настройки" : ""}. Учётная запись MQTT останется.
          </span>
          <label className="check">
            <input type="checkbox" defaultChecked onChange={(e) => (withHistory = e.target.checked)} />
            Удалить также историю показаний ({d.topics.join(", ")})
          </label>
        </div>
      ),
      confirmLabel: "Удалить устройство",
      danger: true,
    });
    if (!ok) return;
    try {
      await deleteDevice(d, withHistory);
      toast(`Устройство ${d.name} удалено`);
      location.hash = href({ page: "dashboard" });
    } catch (e: any) {
      toast(e.message ?? String(e), "bad");
    }
  }

  return (
    <div className="page">
      <a className="crumb" href={href({ page: "dashboard" })}>
        <ChevronLeft size={16} /> Устройства
      </a>
      {!loaded && <Skeletons n={1} />}
      {loaded && !d && (
        <EmptyState icon={<Cpu size={28} strokeWidth={1.5} />} title="Устройство не найдено">
          От <code>{name}</code> пока не было показаний.
        </EmptyState>
      )}
      {d && (
        <>
          <PageHeader
            title={d.name}
            subtitle={<DeviceStatus d={d} />}
            actions={
              isAdmin && (
                <>
                  <a className="btn" href={href({ page: "configure", id: d.id })}>
                    <SlidersHorizontal size={16} /> Настроить
                  </a>
                  <button className="btn outline-danger" onClick={remove}>
                    <Trash2 size={16} /> Удалить
                  </button>
                </>
              )
            }
          />
          <div className="device-grid">
            <div className="panel">
              <ul className="metrics">
                {d.metrics.map((m) => (
                  <li key={m.key}>
                    <MetricRow m={m} />
                  </li>
                ))}
                {d.metrics.length === 0 && <li className="metric muted">Показаний пока нет.</li>}
              </ul>
            </div>
            <div style={{ display: "flex", flexDirection: "column", gap: 16, minWidth: 0 }}>
              {isAdmin && d.commandTopic && <Commands d={d} />}
              <div className="panel panel-body">
                <KV
                  rows={[
                    ["Тип", KIND_LABEL[d.kind] ?? d.kind],
                    ["Идентификатор", <code key="id">{d.id}</code>],
                    ["Последние данные", d.lastTs ? `${fmtTime(d.lastTs, true)} (${fmtAgo(d.lastTs)})` : "нет"],
                    ["Топики", <code key="t">{d.topics.join(", ")}</code>],
                    ["Топик команд", d.commandTopic ? <code key="c">{d.commandTopic}</code> : "не задан"],
                    ["Метрик", String(d.metrics.length)],
                    ["Профиль", d.profile ? "настроен" : "автоматический"],
                  ]}
                />
              </div>
            </div>
          </div>
        </>
      )}
    </div>
  );
}

interface Preset {
  label: string;
  sub: string;
  payload: string;
}

function presets(d: Device): Preset[] {
  const kind = d.kind;
  if (kind === "tasmota")
    return [
      { label: "Включить", sub: "POWER", payload: "ON" },
      { label: "Выключить", sub: "POWER", payload: "OFF" },
      { label: "Переключить", sub: "POWER", payload: "TOGGLE" },
      { label: "Запросить данные", sub: "STATUS", payload: "10" },
    ];
  if (kind === "shelly")
    return [
      { label: "Включить", sub: "", payload: "on" },
      { label: "Выключить", sub: "", payload: "off" },
      { label: "Переключить", sub: "", payload: "toggle" },
    ];
  if (d.commandTopic.startsWith("commands/"))
    return [
      { label: "Обогреватель вкл", sub: "heater", payload: "on" },
      { label: "Обогреватель выкл", sub: "heater", payload: "off" },
      { label: "Вентиляция вкл", sub: "fan", payload: "on" },
      { label: "Вентиляция выкл", sub: "fan", payload: "off" },
      { label: "Интервал 2 с", sub: "interval", payload: "2" },
      { label: "Интервал 5 с", sub: "interval", payload: "5" },
      { label: "Ping", sub: "ping", payload: "1" },
    ];
  return [
    { label: "ON", sub: "", payload: "ON" },
    { label: "OFF", sub: "", payload: "OFF" },
  ];
}

function Commands({ d }: { d: Device }) {
  const { toast } = useFeedback();
  const [sub, setSub] = useState("");
  const [payload, setPayload] = useState("");
  const [log, setLog] = useState<{ t: number; topic: string; payload: string; ok: boolean }[]>([]);

  async function send(subTopic: string, body: string) {
    const topic = subTopic ? `${d.commandTopic}/${subTopic}` : d.commandTopic;
    try {
      await api.publish(topic, body, 1, false);
      setLog((l) => [{ t: Date.now(), topic, payload: body, ok: true }, ...l].slice(0, 6));
    } catch (e: any) {
      setLog((l) => [{ t: Date.now(), topic, payload: body, ok: false }, ...l].slice(0, 6));
      toast(e.message ?? String(e), "bad");
    }
  }

  function submit(e: FormEvent) {
    e.preventDefault();
    send(sub.trim(), payload);
  }

  return (
    <section className="panel">
      <div className="panel-head">
        <h2>Отправить команду</h2>
        <code className="muted small">{d.commandTopic}/…</code>
      </div>
      <div className="panel-body form" style={{ gap: 12 }}>
        <div className="quick">
          {presets(d).map((p) => (
            <button key={p.label} type="button" className="btn sm" onClick={() => send(p.sub, p.payload)} title={`${p.sub ? d.commandTopic + "/" + p.sub : d.commandTopic} ← ${p.payload}`}>
              {p.label}
            </button>
          ))}
        </div>
        <form className="cmd-form" onSubmit={submit}>
          <input className="mono" value={sub} onChange={(e) => setSub(e.target.value)} placeholder="подтопик (heater)" aria-label="Подтопик команды" />
          <input className="mono" value={payload} onChange={(e) => setPayload(e.target.value)} placeholder="данные (on)" aria-label="Данные команды" />
          <button className="btn primary" disabled={sub.includes("+") || sub.includes("#")}>
            <Send size={14} /> Отправить
          </button>
        </form>
        {log.length > 0 && (
          <ul className="cmd-log">
            {log.map((l, i) => (
              <li key={i} className={l.ok ? "" : "bad"}>
                <span className="muted">{fmtTime(l.t)}</span> <code>{l.topic}</code> ← <code>{l.payload || "(пусто)"}</code>
              </li>
            ))}
          </ul>
        )}
      </div>
    </section>
  );
}
