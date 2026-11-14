import { useState, type FormEvent } from "react";
import { api, ApiError } from "../api";

export function Login({ onLogin }: { onLogin: () => void }) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await api.login(username, password);
      onLogin();
    } catch (err) {
      const status = err instanceof ApiError ? err.status : 0;
      setError(
        status === 429
          ? "Слишком много неудачных попыток. Повторите через несколько минут."
          : status === 403
            ? "У этой учётной записи нет доступа к панели."
            : status === 401
              ? "Неверное имя пользователя или пароль."
              : "Сервер недоступен.",
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="login-wrap">
      <form className="login card" onSubmit={submit}>
        <div className="brand big">
          <img src="/favicon.svg" alt="" width={36} height={36} />
          <span>MQTT Monitor</span>
        </div>
        <p className="muted">Панель мониторинга MQTT-брокера</p>
        <label>
          Пользователь
          <input value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" autoFocus required />
        </label>
        <label>
          Пароль
          <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" required />
        </label>
        {error && (
          <div className="alert" role="alert">
            {error}
          </div>
        )}
        <button className="btn primary" disabled={busy}>
          {busy ? "Вход…" : "Войти"}
        </button>
      </form>
    </div>
  );
}
