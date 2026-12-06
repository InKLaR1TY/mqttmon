import { useEffect, useState, type FormEvent } from "react";
import { ChevronLeft, RefreshCw, Save, Trash2 } from "lucide-react";
import { ApiError, api2, type DeviceProfile } from "../api";
import { href } from "../App";
import { KIND_LABEL } from "../kinds";
import { candidatesFrom, MetricEditor, mergeRows, rowFromDef, rowsToDefs, type EditRow } from "../metricEditor";
import { defaultCommandTopic } from "../devices";
import { validFilter, validTopicName } from "../topics";
import { ErrorState, PageHeader, useFeedback } from "../ui";

export async function discoverAll(patterns: string[], since: number) {
  const res = await Promise.all(patterns.filter(validFilter).map((p) => api2.discover(p, since)));
  const seen = new Set<string>();
  return res.flatMap((r) => r.topics).filter((d) => !seen.has(d.topic) && (seen.add(d.topic), true));
}

export function Configure({ id }: { id: string }) {
  const { toast, confirm } = useFeedback();
  const [profile, setProfile] = useState<DeviceProfile | null>(null);
  const [exists, setExists] = useState(false);
  const [rows, setRows] = useState<EditRow[]>([]);
  const [topicsText, setTopicsText] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function scan(patterns: string[], current: EditRow[]) {
    const found = await discoverAll(patterns, 0);
    setRows(mergeRows(current, candidatesFrom(found)));
  }

  useEffect(() => {
    (async () => {
      try {
        let p: DeviceProfile;
        let ex = true;
        try {
          p = await api2.device(id);
        } catch (e) {
          if (!(e instanceof ApiError) || e.status !== 404) throw e;
          ex = false;
          p = { id, name: id, kind: "custom", topics: [`sensors/${id}/#`], metrics: [], command_topic: `commands/${id}` };
        }
        setProfile(p);
        setExists(ex);
        setTopicsText(p.topics.join("\n"));
        const initial = p.metrics.map(rowFromDef);
        setRows(initial);
        await scan(p.topics, initial);
      } catch (e: any) {
        setError(e.message ?? String(e));
      }
    })();
  }, [id]);

  if (error && !profile) return <ErrorState message={error} />;
  if (!profile) return <div className="page muted">Загрузка…</div>;

  const topics = topicsText
    .split(/[\n,]/)
    .map((s) => s.trim())
    .filter(Boolean);
  const topicsBad = topics.filter((t) => !validFilter(t));
  const cmdBad = profile.command_topic !== "" && !validTopicName(profile.command_topic);

  async function save(e: FormEvent) {
    e.preventDefault();
    if (!profile || topicsBad.length || cmdBad) return;
    setBusy(true);
    try {
      const body: DeviceProfile = { ...profile, topics, metrics: rowsToDefs(rows) };
      await api2.saveDevice(body);
      toast(`Устройство «${body.name}» сохранено`);
      location.hash = href({ page: "device", name: id });
    } catch (err: any) {
      toast(err.message ?? String(err), "bad");
    } finally {
      setBusy(false);
    }
  }

  async function removeProfile() {
    const ok = await confirm({
      title: "Сбросить настройки устройства?",
      body: "Профиль (имя, подписи, выбранные метрики) будет удалён. История показаний сохранится.",
      confirmLabel: "Сбросить",
      danger: true,
    });
    if (!ok) return;
    try {
      await api2.deleteDevice(id, false);
      toast("Профиль удалён");
      location.hash = href({ page: "dashboard" });
    } catch (err: any) {
      toast(err.message ?? String(err), "bad");
    }
  }

  const upd = (patch: Partial<DeviceProfile>) => setProfile({ ...profile, ...patch });

  return (
    <form className="page" onSubmit={save}>
      <a className="crumb" href={href({ page: "device", name: id })}>
        <ChevronLeft size={16} /> {profile.name}
      </a>
      <PageHeader
        title={exists ? `Настройка: ${profile.name}` : `Новый профиль: ${id}`}
        subtitle="Выберите, какие показания показывать на карточке, и как их подписать. Изменения применяются сразу после сохранения."
        actions={
          <>
            {exists && (
              <button type="button" className="btn outline-danger" onClick={removeProfile}>
                <Trash2 size={16} /> Сбросить профиль
              </button>
            )}
            <button className="btn primary" disabled={busy || topicsBad.length > 0 || cmdBad}>
              <Save size={16} /> Сохранить
            </button>
          </>
        }
      />
      <section className="panel panel-body form">
        <div className="row">
          <label className="field">
            Название
            <input value={profile.name} onChange={(e) => upd({ name: e.target.value })} maxLength={80} required />
          </label>
          <label className="field">
            Идентификатор
            <input className="mono" value={profile.id} disabled />
          </label>
          <label className="field">
            Тип
            <select value={profile.kind} onChange={(e) => upd({ kind: e.target.value, command_topic: profile.command_topic || defaultCommandTopic(e.target.value, id, topics) })}>
              {Object.entries(KIND_LABEL)
                .filter(([k]) => k !== "auto")
                .map(([k, l]) => (
                  <option key={k} value={k}>
                    {l}
                  </option>
                ))}
            </select>
          </label>
        </div>
        <div className="row">
          <label className="field">
            Топики устройства
            <textarea rows={3} value={topicsText} onChange={(e) => setTopicsText(e.target.value)} spellCheck={false} aria-invalid={topicsBad.length > 0} />
            <span className="hint">По одному шаблону в строке, можно + и #. Например tele/kitchen/# для Tasmota.</span>
            {topicsBad.length > 0 && <span className="err">Неверный шаблон: {topicsBad.join(", ")}</span>}
          </label>
          <label className="field">
            Топик команд
            <input className="mono" value={profile.command_topic} onChange={(e) => upd({ command_topic: e.target.value.trim() })} placeholder="необязательно" aria-invalid={cmdBad} />
            <span className="hint">Базовый топик для блока «Отправить команду»: commands/имя, cmnd/имя (Tasmota) и т.п.</span>
            {cmdBad && <span className="err">Топик команд не может содержать + и #.</span>}
          </label>
        </div>
      </section>
      <section className="panel">
        <div className="panel-head">
          <h2>Метрики</h2>
          <span className="page-actions">
            <span className="muted small">Ничего не выбрано: показываются все найденные показания</span>
            <button type="button" className="btn sm" onClick={() => scan(topics, rows)}>
              <RefreshCw size={14} /> Найти новые поля
            </button>
          </span>
        </div>
        <MetricEditor rows={rows} onChange={setRows} />
      </section>
    </form>
  );
}
