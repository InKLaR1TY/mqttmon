import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import { Pencil, Plus, Siren, Trash2 } from "lucide-react";
import { api2, type Rule, type RuleOp, type RuleStatus } from "../api";
import { useLive } from "../live";
import { useDevices } from "../devices";
import { fmtAgo, fmtNumber } from "../format";
import { validFilter, splitSource } from "../topics";
import { Dialog, EmptyState, ErrorState, PageHeader, Status, useFeedback } from "../ui";

const OPS: [RuleOp, string][] = [
  ["gt", "больше >"],
  ["lt", "меньше <"],
  ["ge", "не меньше ≥"],
  ["le", "не больше ≤"],
  ["eq", "равно ="],
  ["ne", "не равно ≠"],
  ["nodata", "нет данных"],
];

const SYM: Record<RuleOp, string> = { gt: ">", lt: "<", ge: "≥", le: "≤", eq: "=", ne: "≠", nodata: "" };

function condition(r: Rule): string {
  return r.op === "nodata" ? `нет данных ${r.minutes} мин` : `${SYM[r.op]} ${fmtNumber(r.threshold, 3)}`;
}

const EMPTY: Rule = { id: 0, name: "", device: "", source: "", op: "gt", threshold: 30, minutes: 5, publish: false, enabled: true };

export function Rules() {
  const lv = useLive();
  const { confirm, toast } = useFeedback();
  const [list, setList] = useState<RuleStatus[] | null>(null);
  const [error, setError] = useState("");
  const [edit, setEdit] = useState<Rule | null>(null);
  const { devices } = useDevices();
  const labelOf = (r: Rule) => devices.find((d) => d.id === r.device)?.metrics.find((m) => m.series.last.topic === r.source)?.label;

  const load = useCallback(async () => {
    try {
      setList(await api2.rules());
      setError("");
    } catch (e: any) {
      setError(e.message ?? String(e));
    }
  }, []);

  useEffect(() => {
    load();
    const t = window.setInterval(load, 5000);
    return () => window.clearInterval(t);
  }, [load]);

  useEffect(() => {
    if (lv.eventsVersion) load();
  }, [lv.eventsVersion, load]);

  async function remove(r: Rule) {
    const ok = await confirm({ title: `Удалить правило «${r.name}»?`, body: "Журнал прошлых срабатываний останется в событиях.", confirmLabel: "Удалить", danger: true });
    if (!ok) return;
    try {
      await api2.deleteRule(r.id);
      toast("Правило удалено");
      load();
    } catch (e: any) {
      toast(e.message, "bad");
    }
  }

  async function toggle(r: RuleStatus) {
    try {
      await api2.saveRule({ ...r, enabled: !r.enabled });
      load();
    } catch (e: any) {
      toast(e.message, "bad");
    }
  }

  return (
    <div className="page">
      <PageHeader
        title="Правила оповещений"
        subtitle="Брокер проверяет каждое входящее показание. При нарушении условия появится оповещение в панели и запись в журнале, а при желании и MQTT-сообщение в alerts/<устройство>."
        actions={
          <button className="btn primary" onClick={() => setEdit({ ...EMPTY })}>
            <Plus size={16} /> Новое правило
          </button>
        }
      />
      {error && <ErrorState message={error} onRetry={load} />}
      {list && list.length === 0 && (
        <EmptyState
          icon={<Siren size={28} strokeWidth={1.5} />}
          title="Правил пока нет"
          action={
            <button className="btn primary" onClick={() => setEdit({ ...EMPTY })}>
              <Plus size={16} /> Создать первое правило
            </button>
          }
        >
          Например: «температура на кухне больше 30 °C» или «датчик не присылает данные 5 минут».
        </EmptyState>
      )}
      {list && list.length > 0 && (
        <div className="panel table-wrap">
          <table className="data">
            <thead>
              <tr>
                <th>Состояние</th>
                <th>Правило</th>
                <th>Показание</th>
                <th>Условие</th>
                <th>Текущее значение</th>
                <th>MQTT</th>
                <th>Включено</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {list.map((r) => {
                const k = r.keys.find((x) => x.active) ?? r.keys[0];
                return (
                  <tr key={r.id} className={r.active ? "row-alarm" : ""}>
                    <td>{!r.enabled ? <Status kind="idle">выключено</Status> : r.active ? <Status kind="bad">сработало</Status> : <Status kind="ok">норма</Status>}</td>
                    <td>
                      <b>{r.name}</b>
                      {r.device && <div className="muted small">{r.device}</div>}
                    </td>
                    <td>
                      {labelOf(r) && <div>{labelOf(r)}</div>}
                      <code className={`trunc ${labelOf(r) ? "muted small" : ""}`} style={{ maxWidth: 300 }} title={r.source}>
                        {r.source}
                      </code>
                    </td>
                    <td className="nowrap">{condition(r)}</td>
                    <td className="nowrap">
                      {k?.value !== undefined ? `${fmtNumber(k.value)}${k.unit ? " " + k.unit : ""}` : "—"}
                      {k?.last_ts ? <div className="muted small">{fmtAgo(k.last_ts)}</div> : null}
                    </td>
                    <td className="small">{r.publish ? <code>alerts/{r.device || `rule-${r.id}`}</code> : <span className="muted">нет</span>}</td>
                    <td>
                      <input type="checkbox" checked={r.enabled} onChange={() => toggle(r)} aria-label={`Включить правило ${r.name}`} />
                    </td>
                    <td className="nowrap">
                      <button className="btn ghost sm icon" onClick={() => setEdit(r)} title="Изменить" aria-label={`Изменить ${r.name}`}>
                        <Pencil size={14} />
                      </button>
                      <button className="btn ghost sm icon" onClick={() => remove(r)} title="Удалить" aria-label={`Удалить ${r.name}`}>
                        <Trash2 size={14} />
                      </button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      {edit && (
        <RuleDialog
          rule={edit}
          onClose={() => setEdit(null)}
          onSaved={() => {
            setEdit(null);
            load();
          }}
        />
      )}
    </div>
  );
}

function RuleDialog({ rule, onClose, onSaved }: { rule: Rule; onClose: () => void; onSaved: () => void }) {
  const { toast } = useFeedback();
  const { devices } = useDevices();
  const [r, setR] = useState<Rule>(rule);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [thr, setThr] = useState(String(rule.threshold));
  const dev = devices.find((d) => d.id === r.device);
  const options = useMemo(() => (dev ? dev.metrics.filter((m) => !m.empty || m.series.last.topic).map((m) => ({ topic: m.series.last.topic, label: m.label, unit: m.unit })) : []), [dev]);
  const thrOk = r.op === "nodata" || (thr.trim() !== "" && isFinite(Number(thr.trim().replace(",", "."))));
  const srcOk = !!r.source && validFilter(splitSource(r.source).topic);
  const upd = (p: Partial<Rule>) => setR({ ...r, ...p });

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!srcOk || !thrOk) return;
    setBusy(true);
    setErr("");
    try {
      if (r.id) await api2.saveRule(r);
      else await api2.createRule({ ...r, name: r.name.trim() || "Правило" });
      toast("Правило сохранено");
      onSaved();
    } catch (e: any) {
      setErr(e.message ?? String(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog
      open
      wide
      title={r.id ? "Изменить правило" : "Новое правило"}
      onClose={onClose}
      footer={
        <>
          <button className="btn" onClick={onClose}>
            Отмена
          </button>
          <button className="btn primary" form="rule-form" disabled={busy || !srcOk || !thrOk}>
            Сохранить
          </button>
        </>
      }
    >
      <form id="rule-form" className="form" onSubmit={submit} style={{ gap: 12 }}>
        <label className="field">
          Название
          <input value={r.name} onChange={(e) => upd({ name: e.target.value })} placeholder="Жарко на кухне" maxLength={120} autoFocus />
        </label>
        <div className="row">
          <label className="field">
            Устройство
            <select value={r.device} onChange={(e) => upd({ device: e.target.value, source: "" })}>
              <option value="">— указать топик вручную —</option>
              {devices.map((d) => (
                <option key={d.id} value={d.id}>
                  {d.name}
                </option>
              ))}
            </select>
          </label>
          <label className="field">
            Показание
            {dev ? (
              <select value={r.source} onChange={(e) => upd({ source: e.target.value })}>
                <option value="">— выберите —</option>
                {options.map((o) => (
                  <option key={o.topic} value={o.topic}>
                    {o.label}
                    {o.unit ? `, ${o.unit}` : ""}
                  </option>
                ))}
              </select>
            ) : (
              <input className="mono" value={r.source} onChange={(e) => upd({ source: e.target.value.trim() })} placeholder="sensors/kitchen/temperature" />
            )}
          </label>
        </div>
        {r.source && (
          <span className="hint muted small">
            Источник: <code>{r.source}</code>. Можно использовать + и #, например <code>sensors/+/leak</code>, и поле JSON через #: <code>tele/kitchen/SENSOR#AM2301.Temperature</code>.
          </span>
        )}
        <div className="row">
          <label className="field">
            Условие
            <select value={r.op} onChange={(e) => upd({ op: e.target.value as RuleOp })}>
              {OPS.map(([k, l]) => (
                <option key={k} value={k}>
                  {l}
                </option>
              ))}
            </select>
          </label>
          {r.op === "nodata" ? (
            <label className="field">
              Минут без данных
              <input value={String(r.minutes)} onChange={(e) => upd({ minutes: Math.max(1, Math.round(Number(e.target.value) || 1)) })} inputMode="numeric" />
            </label>
          ) : (
            <label className="field">
              Порог{dev && options.find((o) => o.topic === r.source)?.unit ? `, ${options.find((o) => o.topic === r.source)?.unit}` : ""}
              <input
                value={thr}
                onChange={(e) => {
                  setThr(e.target.value);
                  const n = Number(e.target.value.trim().replace(",", "."));
                  upd({ threshold: e.target.value.trim() !== "" && isFinite(n) ? n : 0 });
                }}
                inputMode="decimal"
                aria-invalid={!thrOk}
              />
              <span className="hint">Для вкл/выкл: 1 = включено, 0 = выключено.</span>
            </label>
          )}
        </div>
        <label className="check">
          <input type="checkbox" checked={r.publish} onChange={(e) => upd({ publish: e.target.checked })} />
          Публиковать оповещение в MQTT: <code>alerts/{r.device || "rule-N"}</code> (JSON с состоянием fired/cleared)
        </label>
        <label className="check">
          <input type="checkbox" checked={r.enabled} onChange={(e) => upd({ enabled: e.target.checked })} />
          Правило включено
        </label>
        {!srcOk && <span className="hint muted small">Выберите показание или укажите топик, чтобы сохранить правило.</span>}
        {err && <div className="alert">{err}</div>}
      </form>
    </Dialog>
  );
}
