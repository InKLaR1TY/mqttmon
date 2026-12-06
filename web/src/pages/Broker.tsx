import { useEffect, useRef, useState } from "react";
import { ShieldAlert, TriangleAlert } from "lucide-react";
import { api2, type AclRule, type AnonymousSettings, type ConnectionInfo } from "../api";
import { useLive } from "../live";
import { Sparkline } from "../charts";
import { fmtBytes, fmtDuration, fmtInt, fmtNumber } from "../format";
import { EmptyState, KV, PageHeader, Status, useFeedback } from "../ui";
import { validFilter } from "../topics";

interface Sample {
  t: number;
  in: number;
  out: number;
  clients: number;
  heap: number;
}

function Kpi({ label, value, hint }: { label: string; value: string; hint?: string }) {
  return (
    <div className="kpi">
      <div className="kpi-label">{label}</div>
      <div className="kpi-value">{value}</div>
      {hint && <div className="kpi-hint">{hint}</div>}
    </div>
  );
}

export function Broker({ isAdmin }: { isAdmin: boolean }) {
  const [tab, setTab] = useState<"state" | "settings">("state");
  return (
    <div className="page">
      <PageHeader
        title="Брокер"
        actions={
          isAdmin && (
            <div className="seg" role="tablist">
              <button role="tab" className={tab === "state" ? "on" : ""} aria-selected={tab === "state"} onClick={() => setTab("state")}>
                Состояние
              </button>
              <button role="tab" className={tab === "settings" ? "on" : ""} aria-selected={tab === "settings"} onClick={() => setTab("settings")}>
                Настройки
              </button>
            </div>
          )
        }
      />
      {tab === "state" || !isAdmin ? <BrokerState /> : <Settings />}
    </div>
  );
}

function BrokerState() {
  const lv = useLive();
  const st = lv.stats;
  const samples = useRef<Sample[]>([]);
  const [, force] = useState(0);

  useEffect(() => {
    if (!st) return;
    const b = st.broker;
    const arr = samples.current;
    arr.push({ t: Date.now(), in: b.rate_in, out: b.rate_out, clients: b.clients_connected, heap: b.heap_alloc });
    if (arr.length > 300) arr.shift();
    force((n) => n + 1);
  }, [st]);

  if (!st) return <EmptyState title="Ожидание данных">Статистика брокера придёт по живому соединению.</EmptyState>;
  const b = st.broker;
  const s = st.storage;
  const series = (k: keyof Omit<Sample, "t">) => samples.current.map((x) => ({ t: x.t, v: x[k] }));

  return (
    <>
      <p className="muted" style={{ marginTop: -8 }}>
        mqttmon {b.version}, запущен {new Date(b.started_at).toLocaleString("ru-RU")}
      </p>
      <div className="kpis">
        <Kpi label="Клиенты онлайн" value={fmtInt(b.clients_connected)} hint={`пик ${fmtInt(b.clients_peak)}`} />
        <Kpi label="Входящие, сообщ/с" value={fmtNumber(b.rate_in, 1)} hint={`всего ${fmtInt(b.messages_received)}`} />
        <Kpi label="Исходящие, сообщ/с" value={fmtNumber(b.rate_out, 1)} hint={`всего ${fmtInt(b.messages_sent)}`} />
        <Kpi label="Подписки" value={fmtInt(b.subscriptions)} hint={`retained: ${fmtInt(b.retained)}`} />
        <Kpi label="История" value={fmtBytes(s.size_bytes)} hint={`${fmtInt(s.messages)} записей`} />
        <Kpi label="Время работы" value={fmtDuration(b.uptime_seconds)} hint={`память ${fmtBytes(b.heap_alloc)}`} />
      </div>
      <div className="split" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(380px, 1fr))" }}>
        <section className="panel">
          <div className="panel-head">
            <h2>Нагрузка</h2>
            <span className="muted small">за время открытия страницы</span>
          </div>
          <div className="panel-body">
            <div className="trend">
              <span>Входящие: {fmtNumber(b.rate_in, 1)} сообщ/с</span>
              <Sparkline points={series("in")} height={44} />
            </div>
            <div className="trend">
              <span>Исходящие: {fmtNumber(b.rate_out, 1)} сообщ/с</span>
              <Sparkline points={series("out")} height={44} />
            </div>
            <div className="trend">
              <span>Клиенты: {fmtInt(b.clients_connected)}</span>
              <Sparkline points={series("clients")} height={44} />
            </div>
            <div className="trend">
              <span>Память кучи: {fmtBytes(b.heap_alloc)}</span>
              <Sparkline points={series("heap")} height={44} />
            </div>
          </div>
        </section>
        <section className="panel">
          <div className="panel-head">
            <h2>Счётчики</h2>
          </div>
          <div className="panel-body">
            <KV
              rows={[
                ["Время работы", fmtDuration(b.uptime_seconds)],
                ["Клиентов", `${fmtInt(b.clients_connected)} (пик ${fmtInt(b.clients_peak)}, лимит ${fmtInt(b.max_connections)})`],
                ["Сессий всего", fmtInt(b.sessions_total)],
                ["Подключений с запуска", fmtInt(b.connections_total)],
                ["Подписок", fmtInt(b.subscriptions)],
                ["Retained-сообщений", fmtInt(b.retained)],
                ["Сообщений принято / отправлено", `${fmtInt(b.messages_received)} / ${fmtInt(b.messages_sent)}`],
                ["Трафик принято / отправлено", `${fmtBytes(b.bytes_received)} / ${fmtBytes(b.bytes_sent)}`],
                ["Отброшено сообщений", fmtInt(b.messages_dropped)],
                ["Горутин", fmtInt(b.goroutines)],
                ["Память (куча / от ОС)", `${fmtBytes(b.heap_alloc)} / ${fmtBytes(b.mem_sys)}`],
              ]}
            />
          </div>
        </section>
        <section className="panel">
          <div className="panel-head">
            <h2>Безопасность</h2>
          </div>
          <div className="panel-body">
            <dl className="kv">
              <dt>Неудачных входов</dt>
              <dd className={b.auth_failures ? "warn-text" : ""}>{fmtInt(b.auth_failures)}</dd>
              <dt>Отказов ACL</dt>
              <dd className={b.acl_denied ? "warn-text" : ""}>{fmtInt(b.acl_denied)}</dd>
              <dt>Ошибок протокола</dt>
              <dd>{fmtInt(b.protocol_errors)}</dd>
            </dl>
          </div>
        </section>
        <section className="panel">
          <div className="panel-head">
            <h2>Хранилище телеметрии</h2>
          </div>
          <div className="panel-body">
            <dl className="kv">
              <dt>Файл базы</dt>
              <dd>
                <code>{s.path}</code>
              </dd>
              <dt>Размер</dt>
              <dd>{fmtBytes(s.size_bytes)}</dd>
              <dt>Записей</dt>
              <dd>{fmtInt(s.messages)}</dd>
              <dt>Записано с запуска</dt>
              <dd>{fmtInt(s.written)}</dd>
              <dt>Не записано</dt>
              <dd className={s.dropped ? "warn-text" : ""}>{fmtInt(s.dropped)}</dd>
              <dt>Очередь записи</dt>
              <dd>{fmtInt(s.queue_len)}</dd>
              <dt>Срок хранения</dt>
              <dd>{s.retention_hours ? `${s.retention_hours / 24} дн.` : "без ограничения"}</dd>
              <dt>Сохраняемые топики</dt>
              <dd>
                <code>{s.store_filter || "—"}</code>
              </dd>
            </dl>
          </div>
        </section>
      </div>
    </>
  );
}

function aclText(acl: AclRule[]): string {
  return acl.map((r) => `${r.access}:${r.pattern}`).join(", ");
}

function parseAcl(s: string): AclRule[] | null {
  const out: AclRule[] = [];
  for (const part of s.split(",").map((x) => x.trim()).filter(Boolean)) {
    const i = part.indexOf(":");
    if (i < 0) return null;
    const access = part.slice(0, i).trim() as AclRule["access"];
    const pattern = part.slice(i + 1).trim();
    if (!["read", "write", "readwrite"].includes(access) || !validFilter(pattern)) return null;
    out.push({ access, pattern });
  }
  return out;
}

function Settings() {
  const { toast, confirm } = useFeedback();
  const [st, setSt] = useState<AnonymousSettings | null>(null);
  const [info, setInfo] = useState<ConnectionInfo | null>(null);
  const [acl, setAcl] = useState("");
  const [busy, setBusy] = useState(false);

  const load = () =>
    api2.settings().then((r) => {
      setSt(r.anonymous);
      setAcl(aclText(r.anonymous.acl.length ? r.anonymous.acl : r.anonymous.default_acl));
    });

  useEffect(() => {
    load();
    api2.connectionInfo().then(setInfo, () => undefined);
  }, []);

  if (!st) return <div className="muted">Загрузка…</div>;
  const parsed = parseAcl(acl);

  async function apply(enabled: boolean) {
    if (!parsed) return;
    if (enabled) {
      const ok = await confirm({
        title: "Разрешить подключение без пароля?",
        body: (
          <>
            Любое устройство в сети сможет подключиться к брокеру без логина и публиковать данные по правилам <code>{aclText(parsed)}</code>. Включайте только в доверенной сети, например на
            демонстрации или в домашней лаборатории.
          </>
        ),
        confirmLabel: "Разрешить",
        danger: true,
      });
      if (!ok) return;
    }
    setBusy(true);
    try {
      const r = await api2.setAnonymous(enabled, parsed);
      toast(enabled ? "Подключение без пароля включено" : `Подключение без пароля выключено${r.disconnected ? `, отключено клиентов: ${r.disconnected}` : ""}`);
      await load();
    } catch (e: any) {
      toast(e.message ?? String(e), "bad");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="split" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(380px, 1fr))" }}>
      <section className="panel">
        <div className="panel-head">
          <h2>Любой датчик без пароля</h2>
          {st.enabled ? <Status kind="warn">включено</Status> : <Status kind="ok">выключено</Status>}
        </div>
        <div className="panel-body form" style={{ gap: 12 }}>
          <p className="muted">
            Когда режим включён, датчик может подключиться к брокеру, не указывая логин и пароль. Удобно для быстрого подключения готовых устройств и демонстрации. По умолчанию анонимные клиенты могут
            только публиковать данные в любые топики, кроме служебных $…, и не могут подписываться.
          </p>
          <div className="alert warn">
            <TriangleAlert size={16} />
            <span>Без пароля к брокеру может подключиться кто угодно из вашей сети и прислать ложные показания. Не включайте режим, если брокер доступен из интернета.</span>
          </div>
          {st.locked && (
            <div className="alert info">
              <ShieldAlert size={16} />
              <span>Режим задан переменной MQTTMON_ALLOW_ANONYMOUS или флагом --allow-anonymous и имеет приоритет над панелью. Чтобы управлять им здесь, уберите эту настройку и перезапустите брокер.</span>
            </div>
          )}
          <label className="field">
            Права анонимных клиентов
            <input className="mono" value={acl} onChange={(e) => setAcl(e.target.value)} disabled={st.locked} aria-invalid={!parsed} />
            <span className="hint">Формат доступ:шаблон через запятую. write:# — только публикация; readwrite:sensors/# — публикация и чтение в sensors/.</span>
            {!parsed && <span className="err">Неверный формат правил.</span>}
          </label>
          <div className="page-actions">
            {st.enabled ? (
              <>
                <button className="btn" disabled={busy || st.locked || !parsed} onClick={() => apply(true)}>
                  Сохранить права
                </button>
                <button className="btn primary" disabled={busy || st.locked} onClick={() => apply(false)}>
                  Выключить
                </button>
              </>
            ) : (
              <button className="btn danger" disabled={busy || st.locked || !parsed} onClick={() => apply(true)}>
                Разрешить подключение без пароля
              </button>
            )}
          </div>
          <span className="muted small">Изменение применяется сразу, без перезапуска брокера. При выключении анонимные клиенты отключаются.</span>
        </div>
      </section>
      <section className="panel">
        <div className="panel-head">
          <h2>Адреса для подключения устройств</h2>
        </div>
        <div className="panel-body">
          {info ? (
            <KV
              rows={[
                ["IP в локальной сети", info.lan_ips.length ? info.lan_ips.join(", ") : "не найдены"],
                ["Заданный адрес", info.public_host || "не задан (MQTTMON_PUBLIC_HOST)"],
                ["Имя компьютера", info.hostname],
                ["Порт MQTT", info.mqtt_port ? String(info.mqtt_port) : "выключен"],
                ["Порт MQTT/TLS", info.mqtts_port ? String(info.mqtts_port) : "выключен"],
                ["Запуск в Docker", info.in_docker ? "да" : "нет"],
              ]}
            />
          ) : (
            <span className="muted">Загрузка…</span>
          )}
        </div>
      </section>
    </div>
  );
}
