import { useEffect, useRef, useState } from "react";
import { useLive } from "../live";
import { Sparkline } from "../charts";
import { fmtBytes, fmtDuration, fmtInt, fmtNumber } from "../format";

interface Sample {
  t: number;
  in: number;
  out: number;
  clients: number;
  heap: number;
}

export function Broker() {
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

  if (!st) return <div className="empty">Ожидание данных от брокера…</div>;
  const b = st.broker;
  const s = st.storage;
  const series = (k: keyof Omit<Sample, "t">) => samples.current.map((x) => ({ t: x.t, v: x[k] }));

  return (
    <div className="page">
      <div className="toolbar">
        <h1>Брокер</h1>
        <span className="muted">
          mqttmon {b.version} · запущен {new Date(b.started_at).toLocaleString("ru-RU")}
        </span>
      </div>
      <div className="grid2">
        <div className="card">
          <h2>Нагрузка (за время открытия страницы)</h2>
          <div className="trend">
            <span>Входящие: {fmtNumber(b.rate_in, 1)} сообщ/с</span>
            <Sparkline points={series("in")} height={48} />
          </div>
          <div className="trend">
            <span>Исходящие: {fmtNumber(b.rate_out, 1)} сообщ/с</span>
            <Sparkline points={series("out")} height={48} />
          </div>
          <div className="trend">
            <span>Клиенты: {fmtInt(b.clients_connected)}</span>
            <Sparkline points={series("clients")} height={48} />
          </div>
          <div className="trend">
            <span>Память кучи: {fmtBytes(b.heap_alloc)}</span>
            <Sparkline points={series("heap")} height={48} />
          </div>
        </div>
        <div className="card">
          <h2>Счётчики</h2>
          <dl className="kv">
            <dt>Время работы</dt>
            <dd>{fmtDuration(b.uptime_seconds)}</dd>
            <dt>Подключено клиентов</dt>
            <dd>
              {fmtInt(b.clients_connected)} (пик {fmtInt(b.clients_peak)}, лимит {fmtInt(b.max_connections)})
            </dd>
            <dt>Сессий всего</dt>
            <dd>{fmtInt(b.sessions_total)}</dd>
            <dt>Подключений с запуска</dt>
            <dd>{fmtInt(b.connections_total)}</dd>
            <dt>Подписок</dt>
            <dd>{fmtInt(b.subscriptions)}</dd>
            <dt>Retained-сообщений</dt>
            <dd>{fmtInt(b.retained)}</dd>
            <dt>Сообщений принято / отправлено</dt>
            <dd>
              {fmtInt(b.messages_received)} / {fmtInt(b.messages_sent)}
            </dd>
            <dt>Трафик принято / отправлено</dt>
            <dd>
              {fmtBytes(b.bytes_received)} / {fmtBytes(b.bytes_sent)}
            </dd>
            <dt>Отброшено сообщений</dt>
            <dd>{fmtInt(b.messages_dropped)}</dd>
            <dt>Горутин</dt>
            <dd>{fmtInt(b.goroutines)}</dd>
            <dt>Память (куча / от ОС)</dt>
            <dd>
              {fmtBytes(b.heap_alloc)} / {fmtBytes(b.mem_sys)}
            </dd>
          </dl>
        </div>
        <div className="card">
          <h2>Безопасность</h2>
          <dl className="kv">
            <dt>Неудачных аутентификаций</dt>
            <dd className={b.auth_failures ? "warn-text" : ""}>{fmtInt(b.auth_failures)}</dd>
            <dt>Отказов ACL</dt>
            <dd className={b.acl_denied ? "warn-text" : ""}>{fmtInt(b.acl_denied)}</dd>
            <dt>Ошибок протокола</dt>
            <dd>{fmtInt(b.protocol_errors)}</dd>
          </dl>
        </div>
        <div className="card">
          <h2>Хранилище телеметрии</h2>
          <dl className="kv">
            <dt>Файл базы</dt>
            <dd className="mono">{s.path}</dd>
            <dt>Размер</dt>
            <dd>{fmtBytes(s.size_bytes)}</dd>
            <dt>Записей</dt>
            <dd>{fmtInt(s.messages)}</dd>
            <dt>Записано с запуска</dt>
            <dd>{fmtInt(s.written)}</dd>
            <dt>Не записано (переполнение)</dt>
            <dd className={s.dropped ? "warn-text" : ""}>{fmtInt(s.dropped)}</dd>
            <dt>Очередь записи</dt>
            <dd>{fmtInt(s.queue_len)}</dd>
            <dt>Срок хранения</dt>
            <dd>{s.retention_hours ? `${s.retention_hours / 24} дн.` : "без ограничения"}</dd>
            <dt>Сохраняемые топики</dt>
            <dd className="mono">{s.store_filter || "—"}</dd>
          </dl>
        </div>
      </div>
    </div>
  );
}
