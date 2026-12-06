import { useState, type FormEvent } from "react";
import { Send } from "lucide-react";
import { api } from "../api";
import { PageHeader, useFeedback } from "../ui";

export function Publish() {
  const { toast } = useFeedback();
  const [topic, setTopic] = useState("sensors/test/temperature");
  const [payload, setPayload] = useState('{"value": 22.5, "unit": "°C"}');
  const [qos, setQos] = useState(1);
  const [retain, setRetain] = useState(false);
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    try {
      await api.publish(topic, payload, qos, retain);
      const text = `Опубликовано в ${topic} в ${new Date().toLocaleTimeString("ru-RU")}`;
      setResult({ ok: true, text });
      toast("Сообщение опубликовано");
    } catch (err: any) {
      setResult({ ok: false, text: err.message });
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="page narrow">
      <PageHeader title="Публикация" subtitle="Сообщение уходит от имени панели и доставляется подписчикам как обычное MQTT-сообщение. Удобно для проверки и отправки команд." />
      <form className="panel panel-body form" onSubmit={submit}>
        <label className="field">
          Топик
          <input className="mono" value={topic} onChange={(e) => setTopic(e.target.value)} required />
        </label>
        <label className="field">
          Данные (payload)
          <textarea value={payload} onChange={(e) => setPayload(e.target.value)} rows={5} />
        </label>
        <div className="row">
          <label className="field">
            QoS
            <select value={qos} onChange={(e) => setQos(Number(e.target.value))}>
              <option value={0}>0, не более одного раза</option>
              <option value={1}>1, хотя бы один раз</option>
            </select>
          </label>
          <label className="check" style={{ alignSelf: "end", height: 34 }}>
            <input type="checkbox" checked={retain} onChange={(e) => setRetain(e.target.checked)} /> Retain: сохранить для новых подписчиков
          </label>
        </div>
        {result && (
          <div className={`alert ${result.ok ? "ok" : ""}`} role="status">
            {result.text}
          </div>
        )}
        <div>
          <button className="btn primary" disabled={busy}>
            <Send size={16} /> Опубликовать
          </button>
        </div>
      </form>
    </div>
  );
}
