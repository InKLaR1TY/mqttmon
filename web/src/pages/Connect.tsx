import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from "react";
import { Check, ChevronLeft, CircleAlert, Circle, Cpu, Loader2, Microchip, Radar, Save, Search, Settings2, ToggleRight, TriangleAlert, Wifi, Zap, FlaskConical } from "lucide-react";
import { api, api2, type AclRule, type ConnectionInfo, type Discovered } from "../api";
import { href } from "../App";
import { fmtAgo } from "../format";
import { candidatesFrom, MetricEditor, mergeRows, rowsToDefs, type EditRow } from "../metricEditor";
import { splitSource, validFilter } from "../topics";
import { CodeBlock, CopyButton, PageHeader, useFeedback } from "../ui";

const NAME_RE = /^[a-z0-9][a-z0-9_-]{0,31}$/;
const RESERVED = ["sensors", "commands", "tele", "stat", "cmnd", "shellies", "zigbee2mqtt", "alerts", "homeassistant", "tasmota"];
const ALPHABET = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789";

function genPassword(len = 16): string {
  const limit = 256 - (256 % ALPHABET.length);
  let out = "";
  while (out.length < len) {
    const buf = new Uint8Array(len * 2);
    crypto.getRandomValues(buf);
    for (const b of buf) if (b < limit && out.length < len) out += ALPHABET[b % ALPHABET.length];
  }
  return out;
}

function slug(s: string): string {
  return s
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 32);
}

type TypeKey = "custom" | "mqttmon" | "tasmota" | "esphome" | "shelly" | "zigbee2mqtt" | "existing";

interface TypeDef {
  key: TypeKey;
  title: string;
  desc: string;
  icon: ReactNode;
  account: boolean;
  defaultName?: string;
  acl: (n: string) => AclRule[];
  deviceTopics: ((n: string) => string[]) | null;
  filter: (n: string) => string;
  command: (n: string) => string;
}

const IC = { size: 22, strokeWidth: 1.6 };

const TYPES: TypeDef[] = [
  {
    key: "custom",
    title: "Свой датчик, ESP32, Arduino",
    desc: "Прошивка публикует число или JSON в sensors/<имя>/<метрика>.",
    icon: <Microchip {...IC} />,
    account: true,
    acl: (n) => [
      { pattern: `sensors/${n}/#`, access: "readwrite" },
      { pattern: `commands/${n}/#`, access: "read" },
    ],
    deviceTopics: (n) => [`sensors/${n}/#`],
    filter: (n) => `sensors/${n}/#`,
    command: (n) => `commands/${n}`,
  },
  {
    key: "mqttmon",
    title: "Симулятор датчиков mqttmon",
    desc: "Программа-имитатор для демонстрации, если настоящего датчика нет.",
    icon: <FlaskConical {...IC} />,
    account: true,
    acl: (n) => [
      { pattern: `sensors/${n}/#`, access: "readwrite" },
      { pattern: `commands/${n}/#`, access: "read" },
    ],
    deviceTopics: (n) => [`sensors/${n}/#`],
    filter: (n) => `sensors/${n}/#`,
    command: (n) => `commands/${n}`,
  },
  {
    key: "tasmota",
    title: "Tasmota",
    desc: "Розетки, реле и датчики с прошивкой Tasmota: tele/<имя>/SENSOR.",
    icon: <ToggleRight {...IC} />,
    account: true,
    acl: (n) => [
      { pattern: `tele/${n}/#`, access: "readwrite" },
      { pattern: `stat/${n}/#`, access: "readwrite" },
      { pattern: `cmnd/${n}/#`, access: "read" },
    ],
    deviceTopics: (n) => [`tele/${n}/#`, `stat/${n}/#`],
    filter: (n) => `+/${n}/#`,
    command: (n) => `cmnd/${n}`,
  },
  {
    key: "esphome",
    title: "ESPHome",
    desc: "Узлы ESPHome с компонентом mqtt: <имя>/sensor/<датчик>/state.",
    icon: <Cpu {...IC} />,
    account: true,
    acl: (n) => [{ pattern: `${n}/#`, access: "readwrite" }],
    deviceTopics: (n) => [`${n}/#`],
    filter: (n) => `${n}/#`,
    command: () => "",
  },
  {
    key: "shelly",
    title: "Shelly",
    desc: "Реле и счётчики Shelly: shellies/<имя>/relay/0/power.",
    icon: <Zap {...IC} />,
    account: true,
    acl: (n) => [{ pattern: `shellies/${n}/#`, access: "readwrite" }],
    deviceTopics: (n) => [`shellies/${n}/#`],
    filter: (n) => `shellies/${n}/#`,
    command: (n) => `shellies/${n}/relay/0/command`,
  },
  {
    key: "zigbee2mqtt",
    title: "Zigbee2MQTT",
    desc: "Zigbee-датчики через шлюз Zigbee2MQTT: zigbee2mqtt/<устройство>.",
    icon: <Wifi {...IC} />,
    account: true,
    defaultName: "zigbee2mqtt",
    acl: () => [{ pattern: "zigbee2mqtt/#", access: "readwrite" }],
    deviceTopics: null,
    filter: () => "zigbee2mqtt/+",
    command: () => "",
  },
  {
    key: "existing",
    title: "Уже публикует в брокер",
    desc: "Устройство уже подключено. Найдите его топики и настройте карточку.",
    icon: <Search {...IC} />,
    account: false,
    acl: () => [],
    deviceTopics: null,
    filter: () => "#",
    command: () => "",
  },
];

interface Account {
  name: string;
  password: string;
  anonymous: boolean;
  existing: boolean;
  at: number;
}

export function Connect({ preset }: { preset?: string }) {
  const [type, setType] = useState<TypeDef | null>(null);
  const [account, setAccount] = useState<Account | null>(null);
  const [step, setStep] = useState(1);
  const [info, setInfo] = useState<ConnectionInfo | null>(null);
  const [savedId, setSavedId] = useState("");

  useEffect(() => {
    api2.connectionInfo().then(setInfo, () => setInfo(null));
    const t = TYPES.find((x) => x.key === preset);
    if (t) choose(t);
  }, []);

  function choose(t: TypeDef) {
    setType(t);
    setAccount(null);
    setSavedId("");
    if (!t.account) {
      setAccount({ name: "", password: "", anonymous: false, existing: true, at: Date.now() - 15 * 60_000 });
      setStep(3);
    } else setStep(2);
  }

  function restart() {
    setType(null);
    setAccount(null);
    setSavedId("");
    setStep(1);
  }

  return (
    <div className="page">
      <a className="crumb" href={href({ page: "dashboard" })}>
        <ChevronLeft size={16} /> Устройства
      </a>
      <PageHeader title="Подключить устройство" subtitle="Мастер создаст учётную запись с доступом только к нужным топикам, подскажет настройки прошивки и сам найдёт показания устройства." />
      <div className="stepper" aria-label="Шаги">
        <Step n={1} state={step > 1 ? "done" : "current"} label="Тип устройства" onClick={step > 1 && !savedId ? restart : undefined} />
        <Step n={2} state={!type?.account && step > 1 ? "done" : step > 2 ? "done" : step === 2 ? "current" : "todo"} label="Подключение к брокеру" />
        <Step n={3} state={step > 3 ? "done" : step === 3 ? "current" : "todo"} label="Обнаружение показаний" />
        <Step n={4} state={step === 4 ? "done" : "todo"} label="Готово" />
      </div>

      {step === 1 && (
        <div className="type-grid">
          {TYPES.map((t) => (
            <button key={t.key} className="type-card" onClick={() => choose(t)}>
              <span className="type-icon">{t.icon}</span>
              <span className="type-title">{t.title}</span>
              <span className="type-desc">{t.desc}</span>
            </button>
          ))}
        </div>
      )}

      {step === 2 && type && <AccountStep type={type} info={info} account={account} onAccount={setAccount} onNext={() => setStep(3)} onBack={restart} />}

      {step === 3 && type && account && (
        <DiscoverStep
          type={type}
          account={account}
          onBack={() => (type.account ? setStep(2) : restart())}
          onSaved={(id) => {
            setSavedId(id);
            setStep(4);
          }}
        />
      )}

      {step === 4 && (
        <section className="panel panel-body done-box">
          <Check size={28} className="ok-ico" />
          <h2>Устройство сохранено</h2>
          <p className="muted">Карточка появилась на главной странице и обновляется в реальном времени. Для неё можно настроить правила оповещений.</p>
          <div className="page-actions" style={{ justifyContent: "center" }}>
            <a className="btn primary" href={href({ page: "device", name: savedId })}>
              Открыть устройство
            </a>
            <a className="btn" href={href({ page: "rules" })}>
              Создать правило
            </a>
            <button className="btn" onClick={restart}>
              Подключить ещё одно
            </button>
          </div>
        </section>
      )}
    </div>
  );
}

function Step({ n, state, label, onClick }: { n: number; state: "done" | "current" | "todo"; label: string; onClick?: () => void }) {
  const inner = (
    <>
      <span className="n">{state === "done" ? <Check size={13} /> : n}</span>
      {label}
    </>
  );
  if (onClick)
    return (
      <button type="button" className={`step ${state === "todo" ? "" : state} clickable`} onClick={onClick}>
        {inner}
      </button>
    );
  return (
    <div className={`step ${state === "todo" ? "" : state}`} aria-current={state === "current" ? "step" : undefined}>
      {inner}
    </div>
  );
}

function hostChoices(info: ConnectionInfo | null): string[] {
  const out: string[] = [];
  if (info?.public_host) out.push(info.public_host);
  for (const ip of info?.lan_ips ?? []) if (!out.includes(ip)) out.push(ip);
  if (!out.includes(location.hostname)) out.push(location.hostname);
  return out;
}

function AccountStep({
  type,
  info,
  account,
  onAccount,
  onNext,
  onBack,
}: {
  type: TypeDef;
  info: ConnectionInfo | null;
  account: Account | null;
  onAccount: (a: Account | null) => void;
  onNext: () => void;
  onBack: () => void;
}) {
  const [name, setName] = useState(type.defaultName ?? "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [exists, setExists] = useState(false);
  const [anon, setAnon] = useState(false);
  const hosts = hostChoices(info);
  const [host, setHost] = useState("");
  const h = host || hosts[0] || location.hostname;
  const port = info?.mqtt_port || 1883;
  const reserved = type.key !== "zigbee2mqtt" && RESERVED.includes(name);
  const valid = NAME_RE.test(name) && !reserved;

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!valid) return;
    setError("");
    setExists(false);
    if (anon) {
      onAccount({ name, password: "", anonymous: true, existing: false, at: Date.now() });
      return;
    }
    setBusy(true);
    try {
      const users = await api.users();
      if (users.some((u) => u.username.toLowerCase() === name)) {
        setExists(true);
        return;
      }
      const password = genPassword();
      await api.putUser(name, { password, role: "device", acl: type.acl(name) });
      onAccount({ name, password, anonymous: false, existing: false, at: Date.now() });
    } catch (err: any) {
      setError(err.message ?? String(err));
    } finally {
      setBusy(false);
    }
  }

  if (!account)
    return (
      <form className="panel panel-body form" onSubmit={submit} style={{ maxWidth: 640 }}>
        <div className="type-head">
          <span className="type-icon">{type.icon}</span>
          <div>
            <h2>{type.title}</h2>
            <p className="muted small">{type.desc}</p>
          </div>
        </div>
        <label className="field">
          {type.key === "zigbee2mqtt" ? "Имя учётной записи шлюза" : "Имя устройства"}
          <input value={name} onChange={(e) => setName(e.target.value.trim().toLowerCase())} placeholder="kitchen" autoFocus autoComplete="off" spellCheck={false} maxLength={32} aria-invalid={!!name && !valid} />
          <span className="hint">
            Латиницей, например kitchen или garage-1. Это логин MQTT{type.key === "zigbee2mqtt" ? "" : " и часть топиков"}: <code>{type.filter(name || "имя")}</code>
          </span>
          {reserved && <span className="err">Это имя занято служебными топиками, выберите другое.</span>}
          {name && !reserved && !valid && <span className="err">Только строчные латинские буквы, цифры, дефис и подчёркивание, до 32 символов.</span>}
        </label>
        <fieldset className="acl">
          <legend>Права учётной записи</legend>
          {type.acl(name || "имя").map((r) => (
            <div key={r.pattern} className="small">
              <code>{r.pattern}</code> <span className="muted">{r.access === "read" ? "только чтение (команды)" : "публикация и чтение"}</span>
            </div>
          ))}
        </fieldset>
        {info?.anonymous && (
          <label className="check">
            <input type="checkbox" checked={anon} onChange={(e) => setAnon(e.target.checked)} />
            Не создавать учётную запись: в брокере включено подключение без пароля
          </label>
        )}
        {exists && (
          <div className="alert warn" role="alert">
            <TriangleAlert size={16} />
            <span>
              Учётная запись «{name}» уже существует. Её пароль панели неизвестен: используйте старый пароль из прошивки или задайте новый в разделе «Пользователи».{" "}
              <button type="button" className="btn sm" onClick={() => onAccount({ name, password: "", anonymous: false, existing: true, at: Date.now() })}>
                Продолжить с ней
              </button>
            </span>
          </div>
        )}
        {error && (
          <div className="alert" role="alert">
            <CircleAlert size={16} />
            {error}
          </div>
        )}
        <div className="page-actions">
          <button type="button" className="btn" onClick={onBack}>
            Назад
          </button>
          <button className="btn primary" disabled={!valid || busy}>
            {busy ? "Создание…" : anon ? "Дальше" : "Создать учётную запись"}
          </button>
        </div>
      </form>
    );

  const p = { host: h, port, name: account.name, password: account.anonymous ? "" : account.password || "<пароль учётной записи>", anonymous: account.anonymous };
  return (
    <div className="connect-grid">
      <div style={{ display: "flex", flexDirection: "column", gap: 16, minWidth: 0 }}>
        <section className="panel">
          <div className="panel-head">
            <h2>Параметры подключения</h2>
            {hosts.length > 1 && (
              <label className="small muted" style={{ display: "flex", alignItems: "center", gap: 8 }}>
                Адрес брокера
                <select value={h} onChange={(e) => setHost(e.target.value)}>
                  {hosts.map((x) => (
                    <option key={x}>{x}</option>
                  ))}
                </select>
              </label>
            )}
          </div>
          <div className="panel-body">
            {!account.anonymous && account.password && (
              <div className="alert warn" style={{ marginBottom: 12 }}>
                <TriangleAlert size={16} />
                <span>Пароль показывается один раз. Скопируйте его сейчас, позже его можно только заменить в разделе «Пользователи».</span>
              </div>
            )}
            {info?.in_docker && !info.public_host && (
              <div className="alert info" style={{ marginBottom: 12 }}>
                <CircleAlert size={16} />
                <span>Брокер запущен в Docker: адреса контейнера недоступны из сети. Укажите в прошивке IP компьютера в локальной сети (команда ipconfig или ip addr) или задайте MQTTMON_PUBLIC_HOST.</span>
              </div>
            )}
            <Param k="Адрес брокера" v={h} note={info && info.lan_ips.length ? "IP этого компьютера в локальной сети" : undefined} />
            <Param k="Порт MQTT" v={String(port)} />
            {account.anonymous ? <Param k="Логин и пароль" v="не нужны" /> : <Param k="Логин" v={account.name} />}
            {!account.anonymous && <Param k="Пароль" v={account.password || "прежний пароль учётной записи"} copy={account.password || undefined} />}
            <Param k="Client ID" v={account.name} note="любой уникальный, рекомендуем имя устройства" />
            <Param k="Топики данных" v={type.filter(account.name)} />
          </div>
        </section>
        <section className="panel">
          <div className="panel-head">
            <h2>Что настроить в устройстве</h2>
          </div>
          <div className="panel-body instr">{instructions(type.key, p)}</div>
        </section>
      </div>
      <aside style={{ display: "flex", flexDirection: "column", gap: 16, position: "sticky", top: 68 }}>
        <WaitPanel account={account} filter={type.filter(account.name)} />
        <button className="btn primary" onClick={onNext}>
          <Radar size={16} /> Перейти к обнаружению
        </button>
      </aside>
    </div>
  );
}

function WaitPanel({ account, filter }: { account: Account; filter: string }) {
  const [online, setOnline] = useState(false);
  const [got, setGot] = useState<Discovered | null>(null);
  useEffect(() => {
    let stop = false;
    const poll = async () => {
      try {
        const [cl, d] = await Promise.all([api.clients(), validFilter(filter) ? api2.discover(filter, account.at - 5000) : Promise.resolve({ topics: [] as Discovered[], now: 0 })]);
        if (stop) return;
        setOnline(cl.some((c) => c.connected && (c.username === account.name || c.client_id === account.name)));
        const list = d.topics.filter((t) => !t.topic.includes("/bridge/"));
        setGot(list.length ? list[0] : null);
      } catch {
        return;
      }
    };
    poll();
    const t = window.setInterval(poll, 2500);
    return () => {
      stop = true;
      window.clearInterval(t);
    };
  }, [account, filter]);
  return (
    <section className="panel">
      <div className="panel-head">
        <h2>Ожидание устройства</h2>
      </div>
      <div className="panel-body" aria-live="polite">
        <ul className="checklist">
          <li className="done">
            <Check className="ico" size={16} />
            <span>{account.anonymous ? "Подключение без пароля разрешено" : account.existing ? `Учётная запись «${account.name}»` : `Учётная запись «${account.name}» создана`}</span>
          </li>
          <li className={online || got ? "done" : ""}>
            {online || got ? <Check className="ico" size={16} /> : <Loader2 className="ico spin" size={16} />}
            <span>{online || got ? "Устройство подключилось к брокеру" : "Ожидание подключения"}</span>
          </li>
          <li className={got ? "done" : ""}>
            {got ? <Check className="ico" size={16} /> : <Circle className="ico" size={16} />}
            <span>
              {got ? (
                <>
                  Получены данные <code>{got.topic}</code>
                </>
              ) : (
                <>
                  Первое сообщение в <code>{filter}</code>
                </>
              )}
            </span>
          </li>
        </ul>
      </div>
    </section>
  );
}

interface P {
  host: string;
  port: number;
  name: string;
  password: string;
  anonymous: boolean;
}

function Steps({ children }: { children: ReactNode }) {
  return <ol className="howto">{children}</ol>;
}

function instructions(key: TypeKey, p: P): ReactNode {
  const auth = p.anonymous ? "" : ` -u ${p.name} -P '${p.password}'`;
  switch (key) {
    case "custom":
      return (
        <>
          <Steps>
            <li>
              Подключитесь к брокеру с параметрами слева. Публикуйте показания в <code>sensors/{p.name}/&lt;метрика&gt;</code>, например <code>sensors/{p.name}/temperature</code>.
            </li>
            <li>
              Формат данных любой из: число <code>22.4</code>, <code>on/off</code>, JSON <code>{'{"value": 22.4, "unit": "°C"}'}</code> или JSON с несколькими полями <code>{'{"temperature": 22.4, "humidity": 41}'}</code>, панель разберёт каждое поле.
            </li>
            <li>
              Необязательно: статус <code>sensors/{p.name}/status</code> = <code>online</code> (retain) и Last Will <code>offline</code>. Команды приходят в <code>commands/{p.name}/…</code>.
            </li>
          </Steps>
          <div className="section-title">Arduino / ESP32 (PubSubClient)</div>
          <CodeBlock text={arduino(p)} />
          <div className="section-title" style={{ marginTop: 12 }}>
            Проверка из командной строки
          </div>
          <CodeBlock text={`mosquitto_pub -h ${p.host} -p ${p.port} -i ${p.name}${auth} \\\n  -t sensors/${p.name}/temperature -m '{"value": 22.4, "unit": "°C"}'`} />
        </>
      );
    case "mqttmon":
      return (
        <>
          <Steps>
            <li>Запустите «Симулятор датчиков» (из консоли mqttmon пункт «Запустить имитатор датчиков» или simulator/run_windows.bat).</li>
            <li>Нажмите «Добавить устройство» и заполните поля ниже, затем «Подключить».</li>
            <li>Меняйте условия в симуляторе (обогреватель, вентиляция, открыть окно) — показания в панели изменятся в реальном времени. Команды можно отправлять со страницы устройства.</li>
          </Steps>
          <CodeBlock text={`Имя устройства: ${p.name}\nАдрес брокера:  ${p.host}\nПорт:           ${p.port}\nЛогин:          ${p.anonymous ? "(пусто)" : p.name}\nПароль:         ${p.anonymous ? "(пусто)" : p.password}\nClient ID:      ${p.name}`} />
        </>
      );
    case "tasmota":
      return (
        <>
          <Steps>
            <li>Откройте веб-интерфейс устройства Tasmota в браузере (его IP-адрес).</li>
            <li>
              <b>Configuration → Configure MQTT</b> и заполните: Host <code>{p.host}</code>, Port <code>{p.port}</code>, Client <code>{p.name}</code>, User <code>{p.anonymous ? "(пусто)" : p.name}</code>, Password <code>{p.anonymous ? "(пусто)" : p.password}</code>, Topic <code>{p.name}</code>, Full Topic <code>%prefix%/%topic%/</code>.
            </li>
            <li>Нажмите Save, устройство перезагрузится и начнёт публиковать tele/{p.name}/SENSOR и tele/{p.name}/STATE.</li>
            <li>
              Чтобы данные приходили чаще, в <b>Console</b> выполните <code>TelePeriod 10</code>.
            </li>
          </Steps>
          <div className="section-title">Или одной командой в консоли Tasmota</div>
          <CodeBlock text={`Backlog MqttHost ${p.host}; MqttPort ${p.port}; MqttUser ${p.anonymous ? "0" : p.name}; MqttPassword ${p.anonymous ? "0" : p.password}; Topic ${p.name}; FullTopic %prefix%/%topic%/; TelePeriod 10`} />
        </>
      );
    case "esphome":
      return (
        <>
          <Steps>
            <li>Добавьте в YAML-конфигурацию узла блок mqtt (можно вместе с api или вместо него) и прошейте устройство.</li>
            <li>
              Каждый датчик будет публиковать <code>{p.name}/sensor/&lt;имя&gt;/state</code>, статус узла <code>{p.name}/status</code>.
            </li>
          </Steps>
          <CodeBlock text={`mqtt:\n  broker: ${p.host}\n  port: ${p.port}\n${p.anonymous ? "" : `  username: ${p.name}\n  password: "${p.password}"\n`}  client_id: ${p.name}\n  topic_prefix: ${p.name}\n  discovery: false`} />
        </>
      );
    case "shelly":
      return (
        <>
          <Steps>
            <li>
              Shelly первого поколения: <b>Internet & Security → Advanced - Developer Settings</b>, включите <b>Enable action execution via MQTT</b>.
            </li>
            <li>
              Server <code>
                {p.host}:{p.port}
              </code>
              , Username <code>{p.anonymous ? "(пусто)" : p.name}</code>, Password <code>{p.anonymous ? "(пусто)" : p.password}</code>, отметьте <b>Use custom MQTT prefix</b> и укажите <code>shellies/{p.name}</code>.
            </li>
            <li>
              Shelly Plus/Pro: <b>Settings → MQTT</b>, Client ID <code>{p.name}</code>, MQTT prefix <code>shellies/{p.name}</code>, включите Generic status update.
            </li>
            <li>Сохраните, устройство перезагрузится и начнёт публиковать мощность и состояние реле.</li>
          </Steps>
        </>
      );
    case "zigbee2mqtt":
      return (
        <>
          <Steps>
            <li>Откройте configuration.yaml Zigbee2MQTT и укажите брокер:</li>
          </Steps>
          <CodeBlock text={`mqtt:\n  base_topic: zigbee2mqtt\n  server: mqtt://${p.host}:${p.port}\n${p.anonymous ? "" : `  user: ${p.name}\n  password: "${p.password}"\n`}  client_id: ${p.name}`} />
          <Steps>
            <li>Перезапустите Zigbee2MQTT. Каждое сопряжённое устройство публикует JSON в zigbee2mqtt/&lt;имя устройства&gt;.</li>
            <li>На следующем шаге выберите нужное устройство в списке, панель разберёт все его поля: температуру, влажность, батарею, качество связи.</li>
          </Steps>
        </>
      );
    default:
      return null;
  }
}

function arduino(p: P): string {
  return `#include <WiFi.h>
#include <PubSubClient.h>

WiFiClient net;
PubSubClient mqtt(net);

void setup() {
  WiFi.begin("WIFI_SSID", "WIFI_PASSWORD");
  while (WiFi.status() != WL_CONNECTED) delay(500);
  mqtt.setServer("${p.host}", ${p.port});
}

void loop() {
  if (!mqtt.connected()) {
    mqtt.connect("${p.name}", ${p.anonymous ? "NULL, NULL" : `"${p.name}", "${p.password}"`},
                 "sensors/${p.name}/status", 1, true, "offline");
    mqtt.publish("sensors/${p.name}/status", "online", true);
  }
  mqtt.loop();
  float t = 22.4;
  char buf[48];
  snprintf(buf, sizeof buf, "{\\"value\\": %.1f, \\"unit\\": \\"°C\\"}", t);
  mqtt.publish("sensors/${p.name}/temperature", buf);
  delay(5000);
}`;
}

const PREFIXES = new Set(["zigbee2mqtt", "shellies", "tele", "stat", "sensors", "home", "devices", "homeassistant", "esphome"]);

const STATUS_RE = /\/(status|lwt|online|availability|connected)$/i;

function autoEnable(r: EditRow): EditRow {
  const { topic, field } = splitSource(r.source);
  if (STATUS_RE.test(topic)) return { ...r, enabled: false };
  return { ...r, enabled: r.kind === "binary" || (r.kind === "number" && (!field || r.unit !== "")) };
}

function DiscoverStep({ type, account, onBack, onSaved }: { type: TypeDef; account: Account; onBack: () => void; onSaved: (id: string) => void }) {
  const { toast } = useFeedback();
  const [filter, setFilter] = useState(type.key === "existing" ? "#" : type.filter(account.name));
  const [since, setSince] = useState(account.at - 60_000);
  const [found, setFound] = useState<Discovered[]>([]);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [rows, setRows] = useState<EditRow[]>([]);
  const [id, setId] = useState(type.deviceTopics ? account.name : "");
  const [name, setName] = useState(type.deviceTopics ? account.name : "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const typed = type.deviceTopics !== null;
  const userTouched = useRef(false);
  const [taken, setTaken] = useState<Set<string>>(new Set());
  useEffect(() => {
    api2.devices().then((l) => setTaken(new Set(l.map((d) => d.id))), () => undefined);
  }, []);

  const poll = useCallback(async () => {
    if (!validFilter(filter)) return;
    try {
      const r = await api2.discover(filter, since);
      const list = r.topics.filter((t) => !t.topic.includes("/bridge/") && !t.topic.startsWith("alerts/"));
      setFound(list);
      setError("");
    } catch (e: any) {
      setError(e.message ?? String(e));
    }
  }, [filter, since]);

  useEffect(() => {
    poll();
    const t = window.setInterval(poll, 2000);
    return () => window.clearInterval(t);
  }, [poll]);

  useEffect(() => {
    if (!typed) return;
    setSelected((s) => {
      const n = new Set(s);
      for (const d of found) n.add(d.topic);
      return n.size === s.size ? s : n;
    });
  }, [found, typed]);

  const chosen = useMemo(() => found.filter((d) => selected.has(d.topic)), [found, selected]);

  useEffect(() => {
    setRows((cur) => {
      const known = new Set(cur.map((r) => r.source));
      const fresh = candidatesFrom(chosen).map((r) => (known.has(r.source) ? r : autoEnable(r)));
      const merged = mergeRows(cur, fresh);
      const allowed = new Set(candidatesFrom(chosen).map((r) => r.source));
      return merged.filter((r) => allowed.has(r.source) || (r.lastTs === 0 && !r.sample));
    });
    if (!typed && chosen.length && !userTouched.current) {
      const parts = chosen[0].topic.split("/").filter(Boolean);
      const leaf = (PREFIXES.has(parts[0]) && parts.length > 1 ? parts[1] : parts[0]) ?? "";
      setId(slug(leaf));
      setName(leaf);
    }
  }, [chosen, typed]);

  function toggle(topic: string) {
    setSelected((s) => {
      const n = new Set(s);
      if (n.has(topic)) n.delete(topic);
      else n.add(topic);
      return n;
    });
  }

  const idValid = /^[a-z0-9][a-z0-9_-]{0,63}$/.test(id);
  const topics = typed ? type.deviceTopics!(account.name) : type.key === "zigbee2mqtt" ? chosen.flatMap((d) => [d.topic, `${d.topic}/availability`]) : chosen.map((d) => d.topic);
  const replacing = idValid && taken.has(id);

  async function save() {
    if (!idValid || !topics.length) return;
    setBusy(true);
    try {
      await api2.saveDevice({ id, name: name.trim() || id, kind: type.key === "existing" ? "generic" : type.key === "custom" ? "custom" : type.key, topics, metrics: rowsToDefs(rows), command_topic: type.command(account.name) });
      toast(`Устройство «${name || id}» сохранено`);
      onSaved(id);
    } catch (e: any) {
      toast(e.message ?? String(e), "bad");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="form">
      <section className="panel">
        <div className="panel-head">
          <h2>
            <Loader2 size={16} className="spin" style={{ verticalAlign: -3, marginRight: 8, color: "var(--accent)" }} />
            Панель слушает брокер
          </h2>
          <div className="page-actions">
            <label className="search">
              <Search size={16} />
              <input className="mono" value={filter} onChange={(e) => setFilter(e.target.value.trim())} aria-label="Шаблон топиков" aria-invalid={!validFilter(filter)} style={{ width: 240 }} />
            </label>
            <div className="seg" role="group" aria-label="Период">
              {(
                [
                  ["с начала мастера", account.at - 60_000],
                  ["за час", Date.now() - 3600_000],
                  ["за сутки", Date.now() - 86400_000],
                ] as const
              ).map(([l, v], i) => (
                <button key={l} className={(i === 0 && since === account.at - 60_000) || (i > 0 && Math.abs(since - v) < 120_000) ? "on" : ""} onClick={() => setSince(v)}>
                  {l}
                </button>
              ))}
            </div>
          </div>
        </div>
        {error && (
          <div className="panel-body">
            <div className="alert">{error}</div>
          </div>
        )}
        <div className="table-wrap" style={{ maxHeight: 300, overflowY: "auto" }}>
          <table className="data">
            <thead>
              <tr>
                <th style={{ width: 34 }} />
                <th>Топик</th>
                <th>Последние данные</th>
                <th>Распознано</th>
                <th className="num">Сообщений</th>
                <th>Когда</th>
              </tr>
            </thead>
            <tbody>
              {found.map((d) => (
                <tr key={d.topic} className={selected.has(d.topic) ? "sel click" : "click"} onClick={() => toggle(d.topic)}>
                  <td>
                    <input type="checkbox" checked={selected.has(d.topic)} onChange={() => toggle(d.topic)} onClick={(e) => e.stopPropagation()} aria-label={`Выбрать ${d.topic}`} />
                  </td>
                  <td>
                    <code>{d.topic}</code>
                    {d.claimed_by && <span className="tag">в устройстве {d.claimed_by}</span>}
                    {d.retained && <span className="tag">retain</span>}
                  </td>
                  <td>
                    <code className="trunc" style={{ maxWidth: 320 }}>
                      {d.payload}
                    </code>
                  </td>
                  <td className="small">
                    {d.fields.length ? `JSON, полей: ${d.fields.length}` : d.kind === "number" ? `число${d.unit ? ", " + d.unit : ""}` : d.kind === "binary" ? "вкл/выкл" : "текст"}
                  </td>
                  <td className="num">{d.count}</td>
                  <td className="nowrap muted">{fmtAgo(d.last_ts)}</td>
                </tr>
              ))}
              {found.length === 0 && (
                <tr>
                  <td colSpan={6}>
                    <span className="muted" style={{ display: "inline-flex", gap: 8, alignItems: "center" }}>
                      <Loader2 size={14} className="spin" /> Ждём сообщений в <code>{filter}</code>. Включите устройство или симулятор; новые топики появятся автоматически.
                    </span>
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </section>

      <section className="panel">
        <div className="panel-head">
          <h2>
            <Settings2 size={16} style={{ verticalAlign: -3, marginRight: 8 }} />
            Карточка устройства
          </h2>
          <span className="muted small">Отметьте показания, которые нужно выводить, и подпишите их</span>
        </div>
        <div className="panel-body row" style={{ paddingBottom: 0 }}>
          <label className="field">
            Название
            <input value={name} onChange={(e) => ((userTouched.current = true), setName(e.target.value))} placeholder="Кухня" maxLength={80} />
          </label>
          <label className="field">
            Идентификатор
            <input className="mono" value={id} onChange={(e) => ((userTouched.current = true), setId(e.target.value.trim().toLowerCase()))} aria-invalid={!!id && !idValid} placeholder="kitchen" />
            {id && !idValid && <span className="err">Латиница, цифры, - и _</span>}
          </label>
          <label className="field">
            Топики устройства
            <input className="mono" value={topics.join(", ")} disabled />
          </label>
        </div>
        <div style={{ paddingTop: 12 }}>
          <MetricEditor rows={rows} onChange={setRows} />
        </div>
      </section>

      <div className="page-actions">
        <button className="btn" onClick={onBack}>
          Назад
        </button>
        <button className="btn primary" onClick={save} disabled={busy || !idValid || topics.length === 0}>
          <Save size={16} /> {replacing ? "Заменить существующее устройство" : "Сохранить устройство"}
        </button>
        {replacing && <span className="muted small">Устройство «{id}» уже есть: сохранение заменит его настройки. Измените идентификатор, чтобы создать новое.</span>}
        {!typed && topics.length === 0 && <span className="muted small">Отметьте хотя бы один топик в списке выше</span>}
      </div>
    </div>
  );
}

function Param({ k, v, note, copy }: { k: string; v: string; note?: string; copy?: string }) {
  return (
    <div className="param">
      <span className="k">{k}</span>
      <span>
        <span className="v">{v}</span>
        {note && (
          <span className="muted small" style={{ display: "block" }}>
            {note}
          </span>
        )}
      </span>
      <CopyButton text={copy ?? v} label={`Копировать: ${k}`} />
    </div>
  );
}
