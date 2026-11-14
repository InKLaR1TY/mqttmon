import { useState, type FormEvent } from "react";
import { api } from "../api";

export function Publish() {
  const [topic, setTopic] = useState("sensors/test/temperature");
  const [payload, setPayload] = useState('{"value": 22.5, "unit": "°C"}');
  const [qos, setQos] = useState(1);
  const [retain, setRetain] = useState(false);
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null);

  async function submit(e: FormEvent) {
    e.preventDefault();
    try {
      await api.publish(topic, payload, qos, retain);
      setResult({ ok: true, text: `Опубликовано в ${topic} в ${new Date().toLocaleTimeString("ru-RU")}` });
    } catch (err: any) {
      setResult({ ok: false, text: err.message });
    }
  }

  return (
    <div className="page narrow">
      <h1>Публикация сообщения</h1>
      <p className="muted">
        Сообщение публикуется от имени панели и доставляется подписчикам так же, как сообщение от MQTT-клиента. Удобно для проверки
        подписок и отправки команд устройствам.
      </p>
      <form className="card form" onSubmit={submit}>
        <label>
          Топик
          <input value={topic} onChange={(e) => setTopic(e.target.value)} required />
        </label>
        <label>
          Данные (payload)
          <textarea value={payload} onChange={(e) => setPayload(e.target.value)} rows={5} />
        </label>
        <div className="row">
          <label>
            QoS
            <select value={qos} onChange={(e) => setQos(Number(e.target.value))}>
              <option value={0}>0 — не более одного раза</option>
              <option value={1}>1 — хотя бы один раз</option>
            </select>
          </label>
          <label className="check">
            <input type="checkbox" checked={retain} onChange={(e) => setRetain(e.target.checked)} /> Retain (сохранить для новых подписчиков)
          </label>
        </div>
        {result && (
          <div className={`alert ${result.ok ? "ok" : ""}`} role="status">
            {result.text}
          </div>
        )}
        <button className="btn primary">Опубликовать</button>
      </form>
    </div>
  );
}
