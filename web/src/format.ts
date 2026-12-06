import { metricName } from "./topics";

export function fmtNumber(v: number, digits = 2): string {
  if (!isFinite(v)) return "—";
  const abs = Math.abs(v);
  const d = abs >= 1000 ? 0 : abs >= 100 ? 1 : digits;
  return v.toLocaleString("ru-RU", { maximumFractionDigits: d, minimumFractionDigits: 0 });
}

export function fmtInt(v: number): string {
  return Math.round(v).toLocaleString("ru-RU");
}

export function fmtBytes(n: number): string {
  if (n < 1024) return `${n} Б`;
  const units = ["КиБ", "МиБ", "ГиБ", "ТиБ"];
  let v = n / 1024;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toLocaleString("ru-RU", { maximumFractionDigits: 1 })} ${units[i]}`;
}

export function fmtDuration(sec: number): string {
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = Math.floor(sec % 60);
  if (d > 0) return `${d} д ${h} ч`;
  if (h > 0) return `${h} ч ${m} мин`;
  if (m > 0) return `${m} мин ${s} с`;
  return `${s} с`;
}

export function fmtTime(ms: number, withDate = false): string {
  const d = new Date(ms);
  const time = d.toLocaleTimeString("ru-RU", { hour: "2-digit", minute: "2-digit", second: "2-digit" });
  if (!withDate) return time;
  return `${d.toLocaleDateString("ru-RU", { day: "2-digit", month: "2-digit" })} ${time}`;
}

export function fmtAgo(ms: number): string {
  const s = Math.max(0, (Date.now() - ms) / 1000);
  if (s < 5) return "только что";
  if (s < 60) return `${Math.floor(s)} с назад`;
  if (s < 3600) return `${Math.floor(s / 60)} мин назад`;
  if (s < 86400) return `${Math.floor(s / 3600)} ч назад`;
  return `${Math.floor(s / 86400)} д назад`;
}

export function leaf(topic: string): string {
  const i = topic.lastIndexOf("/");
  return i >= 0 ? topic.slice(i + 1) : topic;
}

export function parent(topic: string): string {
  const i = topic.lastIndexOf("/");
  return i >= 0 ? topic.slice(0, i) : "";
}

const metricNames: Record<string, string> = {
  POWER: "Реле",
  temp: "Температура",
  hum: "Влажность",
  dewpoint: "Точка росы",
  illuminance: "Освещённость",
  illuminance_lux: "Освещённость",
  lux: "Освещённость",
  linkquality: "Качество связи",
  occupancy: "Присутствие",
  contact: "Контакт",
  water_leak: "Протечка",
  current: "Ток",
  energy: "Энергия",
  total: "Энергия всего",
  today: "Энергия сегодня",
  rssi: "Уровень Wi-Fi",
  signal: "Сигнал Wi-Fi",
  state: "Состояние",
  relay: "Реле",
  heater: "Обогреватель",
  fan: "Вентиляция",
  temperature: "Температура",
  humidity: "Влажность",
  pressure: "Давление",
  co2: "CO₂",
  leak: "Протечка",
  door: "Дверь",
  motion: "Движение",
  soil_moisture: "Влажность почвы",
  light: "Освещённость",
  battery: "Батарея",
  status: "Статус",
  power: "Мощность",
  voltage: "Напряжение",
};

export function metricLabel(name: string): string {
  return metricNames[name] ?? metricNames[name.toLowerCase()] ?? name;
}

export function topicLabel(topic: string): string {
  const name = metricName(topic);
  if (/^\d+$/.test(name)) {
    const parts = topic.split("#")[0].split("/");
    const prev = parts.length >= 2 ? parts[parts.length - 2] : "";
    if (prev && !/^\d+$/.test(prev)) return `${metricLabel(prev)} ${name}`;
  }
  return metricLabel(name);
}

export function binaryLabel(name: string, value: number): { text: string; alarm: boolean } | null {
  const on = value !== 0;
  switch (name) {
    case "door":
      return { text: on ? "открыта" : "закрыта", alarm: on };
    case "leak":
      return { text: on ? "ПРОТЕЧКА" : "сухо", alarm: on };
    case "motion":
    case "occupancy":
      return { text: on ? "движение" : "нет движения", alarm: false };
    case "water_leak":
      return { text: on ? "ПРОТЕЧКА" : "сухо", alarm: on };
    case "contact":
      return { text: on ? "закрыто" : "открыто", alarm: !on };
  }
  return null;
}
