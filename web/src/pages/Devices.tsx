import { useMemo, useState } from "react";
import { Plus, Radar, Search, Trash2, Cpu, SlidersHorizontal } from "lucide-react";
import { useDevices, deleteDevice, INACTIVE_MS, type Device } from "../devices";
import { inPatterns } from "../topics";
import { useLive } from "../live";
import { fmtAgo, fmtNumber } from "../format";
import { KIND_LABEL } from "../kinds";
import { href } from "../App";
import { DeviceStatus, MetricRow } from "../deviceParts";
import { EmptyState, ErrorState, PageHeader, Skeletons, useFeedback } from "../ui";

export function Devices({ isAdmin }: { isAdmin: boolean }) {
  const lv = useLive();
  const { devices, loaded, error, reload, topics } = useDevices();
  const [filter, setFilter] = useState("");
  const [showInactive, setShowInactive] = useState(false);
  const { confirm, toast } = useFeedback();

  const f = filter.trim().toLowerCase();
  const matching = useMemo(() => devices.filter((d) => !f || (d.name.toLowerCase().includes(f) || d.id.includes(f))), [devices, f]);
  const inactiveCount = matching.filter((d) => !d.active && !d.offline).length;
  const shown = matching.filter((d) => d.active || d.offline || showInactive);
  const online = devices.filter((d) => d.active).length;
  const rate = lv.stats?.broker.rate_in;
  const unclaimed = useMemo(() => {
    const now = Date.now();
    const groups = new Set<string>();
    for (const t of topics ?? []) {
      if (t.field || now - t.last_ts > INACTIVE_MS || /^(\$|sensors\/|alerts\/|commands\/|cmnd\/)/.test(t.topic)) continue;
      if (devices.some((d) => inPatterns(d.topics, t.topic))) continue;
      const parts = t.topic.split("/");
      groups.add(parts.length > 2 ? parts.slice(0, 2).join("/") + "/…" : t.topic);
    }
    return [...groups].sort();
  }, [topics, devices]);

  async function remove(d: Device) {
    const ok = await confirm({
      title: `Удалить устройство ${d.name}?`,
      body: (
        <>
          Будет удалена вся история показаний устройства <b>{d.name}</b> (топики <code>{d.topics.join(", ")}</code>) и retained-сообщения{d.profile ? ", правила оповещений этого устройства, а также его карточка" : ""}. Учётная запись MQTT не затрагивается. Действие необратимо.
          {d.profile && <> Кнопка «Удалить только карточку» оставит историю, retained-сообщения и правила.</>}
        </>
      ),
      confirmLabel: "Удалить устройство",
      altLabel: d.profile ? "Удалить только карточку" : undefined,
      danger: true,
    });
    if (!ok) return;
    try {
      await deleteDevice(d, ok !== "alt");
      toast(`Устройство ${d.name} удалено`);
      reload();
    } catch (e: any) {
      toast(e.message ?? String(e), "bad");
    }
  }

  return (
    <div className="page">
      <PageHeader
        title="Устройства"
        subtitle="Все датчики, подключённые к брокеру. Карточки обновляются в реальном времени."
        actions={
          isAdmin && (
            <a className="btn primary" href={href({ page: "connect" })}>
              <Plus size={16} /> Подключить устройство
            </a>
          )
        }
      />
      <div className="strip" aria-label="Сводка">
        <span>
          Устройств онлайн: <b>{loaded ? online : "—"}</b> из <b>{loaded ? devices.length : "—"}</b>
        </span>
        <span>
          Сообщений в секунду: <b>{rate !== undefined ? fmtNumber(rate, 1) : "—"}</b>
        </span>
      </div>
      {isAdmin && loaded && unclaimed.length > 0 && (
        <div className="alert info">
          <Radar size={16} />
          <span style={{ flex: 1 }}>
            Брокер получает данные, не привязанные к устройствам: {unclaimed.slice(0, 4).map((g, i) => (
              <span key={g}>
                {i > 0 && ", "}
                <code>{g}</code>
              </span>
            ))}
            {unclaimed.length > 4 && ` и ещё ${unclaimed.length - 4}`}. Добавьте их как устройства, чтобы видеть карточки.
          </span>
          <a className="btn sm" href={href({ page: "connect", preset: "existing" })}>
            Добавить
          </a>
        </div>
      )}
      <div className="toolbar">
        <label className="search">
          <Search size={16} />
          <input type="search" placeholder="Поиск по имени устройства" value={filter} onChange={(e) => setFilter(e.target.value)} aria-label="Поиск устройств" />
        </label>
        {inactiveCount > 0 || showInactive ? (
          <label className="check">
            <input type="checkbox" checked={showInactive} onChange={(e) => setShowInactive(e.target.checked)} />
            Показать неактивные ({inactiveCount})
          </label>
        ) : null}
      </div>
      {error && <ErrorState message={`Не удалось загрузить устройства: ${error}`} onRetry={reload} />}
      {!loaded && !error && <Skeletons />}
      {loaded && shown.length === 0 && (
        <EmptyState
          icon={<Cpu size={28} strokeWidth={1.5} />}
          title={devices.length === 0 ? "Устройств пока нет" : f ? "Ничего не найдено" : "Нет активных устройств"}
          action={
            isAdmin && devices.length === 0 ? (
              <a className="btn primary" href={href({ page: "connect" })}>
                <Plus size={16} /> Подключить устройство
              </a>
            ) : undefined
          }
        >
          {devices.length === 0
            ? "Подключите первый датчик: панель создаст учётную запись и покажет параметры подключения."
            : f
              ? "Измените запрос поиска."
              : `Все устройства молчат дольше 10 минут. Включите «Показать неактивные (${inactiveCount})».`}
        </EmptyState>
      )}
      <div className="cards">
        {shown.map((d) => (
          <DeviceCard key={d.id} d={d} isAdmin={isAdmin} onDelete={() => remove(d)} />
        ))}
      </div>
    </div>
  );
}

function DeviceCard({ d, isAdmin, onDelete }: { d: Device; isAdmin: boolean; onDelete: () => void }) {
  return (
    <section className={`device ${d.active ? "" : "inactive"}`} aria-label={`Устройство ${d.name}`}>
      <header className="device-head">
        <div style={{ minWidth: 0 }}>
          <h2 title={d.name}>
            <a href={href({ page: "device", name: d.id })}>{d.name}</a>
          </h2>
          <div className="device-sub">
            {KIND_LABEL[d.kind] ?? d.kind}
            {d.name !== d.id && <span className="muted"> · {d.id}</span>}
          </div>
        </div>
        <span className="right">
          <DeviceStatus d={d} />
          {isAdmin && (
            <a className="btn ghost sm icon" href={href({ page: "configure", id: d.id })} title="Настроить" aria-label={`Настроить ${d.name}`}>
              <SlidersHorizontal size={14} />
            </a>
          )}
          {isAdmin && !d.active && (
            <button className="btn ghost sm icon" onClick={onDelete} title="Удалить устройство" aria-label={`Удалить устройство ${d.name}`}>
              <Trash2 size={14} />
            </button>
          )}
        </span>
      </header>
      <ul className="metrics">
        {d.metrics.map((m) => (
          <li key={m.key}>
            <MetricRow m={m} />
          </li>
        ))}
        {d.metrics.length === 0 && (
          <li className="metric muted small">{d.lastTs ? `Только статус, показаний нет. Последнее сообщение ${fmtAgo(d.lastTs)}.` : "Данных пока нет."}</li>
        )}
      </ul>
    </section>
  );
}
