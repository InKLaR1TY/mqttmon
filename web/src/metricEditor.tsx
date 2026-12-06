import { useMemo } from "react";
import { Plus, Trash2 } from "lucide-react";
import type { Discovered, MetricDef, MetricKind } from "./api";
import { useLive } from "./live";
import { fmtAgo, fmtNumber, topicLabel } from "./format";
import { splitSource, validFilter } from "./topics";

export interface EditRow {
  source: string;
  enabled: boolean;
  label: string;
  unit: string;
  kind: MetricKind;
  digits: string;
  onLabel: string;
  offLabel: string;
  min: string;
  max: string;
  sample: string;
  lastTs: number;
}

export function candidatesFrom(list: Discovered[]): EditRow[] {
  const out: EditRow[] = [];
  for (const d of list) {
    if (d.fields.length) {
      for (const f of d.fields)
        out.push(blankRow(f.topic, { unit: f.unit ?? "", kind: f.kind, sample: f.kind === "binary" ? (f.value ? "true" : "false") : fmtNumber(f.value), lastTs: d.last_ts }));
    } else if (d.kind !== "json") {
      out.push(blankRow(d.topic, { unit: d.unit ?? "", kind: d.kind === "text" ? "text" : (d.kind as MetricKind), sample: d.value !== null && d.kind !== "binary" ? fmtNumber(d.value) : d.payload.slice(0, 40), lastTs: d.last_ts }));
    }
  }
  return out;
}

export function blankRow(source: string, extra: Partial<EditRow> = {}): EditRow {
  return { source, enabled: false, label: topicLabel(source), unit: "", kind: "number", digits: "", onLabel: "", offLabel: "", min: "", max: "", sample: "", lastTs: 0, ...extra };
}

export function rowFromDef(m: MetricDef): EditRow {
  return {
    source: m.source,
    enabled: !m.hidden,
    label: m.label ?? "",
    unit: m.unit ?? "",
    kind: (m.kind || "number") as MetricKind,
    digits: m.digits !== undefined ? String(m.digits) : "",
    onLabel: m.on_label ?? "",
    offLabel: m.off_label ?? "",
    min: m.min !== undefined ? String(m.min) : "",
    max: m.max !== undefined ? String(m.max) : "",
    sample: "",
    lastTs: 0,
  };
}

const num = (s: string) => (s.trim() === "" || !isFinite(Number(s.replace(",", "."))) ? undefined : Number(s.replace(",", ".")));

function disambiguate(rows: EditRow[]): EditRow[] {
  const groups = new Map<string, EditRow[]>();
  for (const r of rows) {
    const l = r.label.trim();
    if (!l) continue;
    groups.set(l, [...(groups.get(l) ?? []), r]);
  }
  const labels = new Map<EditRow, string>();
  for (const [l, list] of groups) {
    if (list.length < 2) continue;
    const used = new Set<string>();
    list.forEach((r, i) => {
      const { topic, field } = splitSource(r.source);
      const parts = topic.split("/");
      const hint = field ? parts[parts.length - 1] : parts.slice(-2).join("/");
      let next = hint && topicLabel(hint).toLowerCase() !== l.toLowerCase() && hint.toLowerCase() !== l.toLowerCase() ? `${l} (${hint})` : i === 0 ? l : `${l} ${i + 1}`;
      if (used.has(next)) next = `${l} ${i + 1}`;
      used.add(next);
      labels.set(r, next);
    });
  }
  return rows.map((r) => (labels.has(r) ? { ...r, label: labels.get(r)! } : r));
}

export function rowsToDefs(input: EditRow[]): MetricDef[] {
  return disambiguate(input.filter((r) => r.enabled))
    .map((r) => {
      const d: MetricDef = { source: r.source.trim(), label: r.label.trim() || undefined, unit: r.unit.trim() || undefined, kind: r.kind };
      const digits = num(r.digits);
      if (digits !== undefined) d.digits = Math.max(0, Math.min(6, Math.round(digits)));
      if (r.kind === "binary") {
        if (r.onLabel.trim()) d.on_label = r.onLabel.trim();
        if (r.offLabel.trim()) d.off_label = r.offLabel.trim();
      }
      if (r.kind === "number") {
        d.min = num(r.min);
        d.max = num(r.max);
      }
      return d;
    });
}

export function mergeRows(current: EditRow[], found: EditRow[]): EditRow[] {
  const map = new Map(current.map((r) => [r.source, r] as const));
  const out = [...current];
  for (const f of found) {
    const ex = map.get(f.source);
    if (ex) {
      ex.sample = f.sample || ex.sample;
      ex.lastTs = Math.max(ex.lastTs, f.lastTs);
      if (!ex.unit && f.unit && !ex.enabled) ex.unit = f.unit;
    } else {
      out.push(f);
      map.set(f.source, f);
    }
  }
  return out;
}

export function MetricEditor({ rows, onChange, allowAdd = true }: { rows: EditRow[]; onChange: (rows: EditRow[]) => void; allowAdd?: boolean }) {
  const lv = useLive();
  const set = (i: number, patch: Partial<EditRow>) => onChange(rows.map((r, j) => (j === i ? { ...r, ...patch } : r)));
  const allOn = rows.length > 0 && rows.every((r) => r.enabled);
  const preview = useMemo(
    () =>
      rows.map((r) => {
        const s = lv.topics.get(r.source);
        if (!s) return { text: r.sample, ts: r.lastTs };
        const text = s.last.value !== null ? (s.last.kind === "binary" ? (s.last.value ? "true" : "false") : fmtNumber(s.last.value)) : s.last.payload.slice(0, 40);
        return { text, ts: s.last.t };
      }),
    [rows, lv.version],
  );

  return (
    <div className="table-wrap">
      <table className="data editor">
        <thead>
          <tr>
            <th style={{ width: 34 }}>
              <input type="checkbox" aria-label="Выбрать все" checked={allOn} onChange={(e) => onChange(rows.map((r) => ({ ...r, enabled: e.target.checked })))} />
            </th>
            <th>Источник</th>
            <th>Подпись</th>
            <th style={{ width: 86 }}>Единица</th>
            <th style={{ width: 120 }}>Тип</th>
            <th style={{ width: 70 }}>Знаков</th>
            <th>Дополнительно</th>
            <th className="num">Сейчас</th>
            <th style={{ width: 34 }} />
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => {
            const { topic, field } = splitSource(r.source);
            const bad = !validFilter(topic);
            return (
              <tr key={i} className={r.enabled ? "" : "off"}>
                <td>
                  <input type="checkbox" checked={r.enabled} onChange={(e) => set(i, { enabled: e.target.checked })} aria-label={`Показывать ${r.source}`} />
                </td>
                <td className="src">
                  {r.lastTs === 0 && allowAdd && !r.sample ? (
                    <input className="mono" value={r.source} onChange={(e) => set(i, { source: e.target.value })} aria-invalid={bad} placeholder="топик или топик#поле" />
                  ) : (
                    <>
                      <code className="trunc" title={topic}>
                        {topic}
                      </code>
                      {field && <span className="field-chip">{field}</span>}
                    </>
                  )}
                </td>
                <td>
                  <input value={r.label} onChange={(e) => set(i, { label: e.target.value })} placeholder={topicLabel(r.source)} />
                </td>
                <td>
                  <input value={r.unit} onChange={(e) => set(i, { unit: e.target.value })} placeholder="—" />
                </td>
                <td>
                  <select value={r.kind} onChange={(e) => set(i, { kind: e.target.value as MetricKind })}>
                    <option value="number">число</option>
                    <option value="binary">вкл/выкл</option>
                    <option value="text">текст</option>
                  </select>
                </td>
                <td>
                  <input value={r.digits} onChange={(e) => set(i, { digits: e.target.value })} placeholder="авто" disabled={r.kind !== "number"} inputMode="numeric" />
                </td>
                <td>
                  {r.kind === "binary" && (
                    <span className="pair">
                      <input value={r.onLabel} onChange={(e) => set(i, { onLabel: e.target.value })} placeholder="при 1: вкл" />
                      <input value={r.offLabel} onChange={(e) => set(i, { offLabel: e.target.value })} placeholder="при 0: выкл" />
                    </span>
                  )}
                  {r.kind === "number" && (
                    <span className="pair">
                      <input value={r.min} onChange={(e) => set(i, { min: e.target.value })} placeholder="мин шкалы" />
                      <input value={r.max} onChange={(e) => set(i, { max: e.target.value })} placeholder="макс шкалы" />
                    </span>
                  )}
                </td>
                <td className="num nowrap">
                  <div className="mono">{preview[i].text || "—"}</div>
                  {preview[i].ts > 0 && <div className="muted small">{fmtAgo(preview[i].ts)}</div>}
                </td>
                <td>
                  {r.lastTs === 0 && !r.sample && (
                    <button type="button" className="btn ghost sm icon" onClick={() => onChange(rows.filter((_, j) => j !== i))} title="Убрать строку" aria-label="Убрать строку">
                      <Trash2 size={14} />
                    </button>
                  )}
                </td>
              </tr>
            );
          })}
          {rows.length === 0 && (
            <tr>
              <td colSpan={9} className="muted">
                Пока ничего не найдено. Как только устройство пришлёт данные, здесь появятся его топики и поля.
              </td>
            </tr>
          )}
        </tbody>
      </table>
      {allowAdd && (
        <div style={{ padding: "10px 12px" }}>
          <button type="button" className="btn sm" onClick={() => onChange([...rows, blankRow("", { enabled: true, label: "" })])}>
            <Plus size={14} /> Добавить метрику вручную
          </button>
        </div>
      )}
    </div>
  );
}
