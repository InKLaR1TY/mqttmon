export function splitSource(s: string): { topic: string; field: string } {
  const i = s.indexOf("#");
  if (i >= 0 && i < s.length - 1) return { topic: s.slice(0, i), field: s.slice(i + 1) };
  return { topic: s, field: "" };
}

export function mqttMatch(filter: string, topic: string): boolean {
  if (topic.startsWith("$") && (filter.startsWith("+") || filter.startsWith("#"))) return false;
  const f = filter.split("/");
  const t = topic.split("/");
  for (let i = 0; i < f.length; i++) {
    if (f[i] === "#") return true;
    if (i >= t.length) return false;
    if (f[i] !== "+" && f[i] !== t[i]) return false;
  }
  return f.length === t.length;
}

export function matchSource(source: string, key: string): boolean {
  const s = splitSource(source);
  const k = splitSource(key);
  return s.field === k.field && mqttMatch(s.topic, k.topic);
}

export function inPatterns(patterns: string[], key: string): boolean {
  const k = splitSource(key).topic;
  return patterns.some((p) => mqttMatch(p, k));
}

export function validFilter(s: string): boolean {
  if (!s || s.length > 65535) return false;
  const levels = s.split("/");
  for (let i = 0; i < levels.length; i++) {
    const l = levels[i];
    if (l.includes("#") && (l !== "#" || i !== levels.length - 1)) return false;
    if (l.includes("+") && l !== "+") return false;
  }
  return true;
}

export function validTopicName(s: string): boolean {
  return !!s && !s.includes("+") && !s.includes("#");
}

export function metricName(topic: string): string {
  const { topic: t, field } = splitSource(topic);
  if (field) {
    const i = field.lastIndexOf(".");
    return i >= 0 ? field.slice(i + 1) : field;
  }
  const parts = t.split("/");
  const last = parts[parts.length - 1];
  if (["state", "value", "val"].includes(last.toLowerCase()) && parts.length >= 2) return parts[parts.length - 2];
  return last;
}
