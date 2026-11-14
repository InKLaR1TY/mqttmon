import { useCallback, useEffect, useState, type FormEvent } from "react";
import { api, type AclRule, type Role, type User } from "../api";

const roleLabel: Record<Role, string> = {
  admin: "Администратор",
  viewer: "Наблюдатель",
  device: "Устройство",
};

const roleHint: Record<Role, string> = {
  admin: "Полный доступ к панели и ко всем топикам MQTT.",
  viewer: "Просмотр панели; доступ по MQTT — по правилам ACL.",
  device: "Только MQTT, доступ к топикам — по правилам ACL. Вход в панель запрещён.",
};

interface Draft {
  username: string;
  password: string;
  role: Role;
  acl: AclRule[];
  isNew: boolean;
}

const emptyDraft: Draft = { username: "", password: "", role: "device", acl: [{ pattern: "sensors/%u/#", access: "readwrite" }], isNew: true };

export function Users({ self }: { self: string }) {
  const [list, setList] = useState<User[]>([]);
  const [draft, setDraft] = useState<Draft | null>(null);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const load = useCallback(() => {
    api.users().then(setList, (e) => setError(e.message));
  }, []);
  useEffect(load, [load]);

  async function save(e: FormEvent) {
    e.preventDefault();
    if (!draft) return;
    setError("");
    try {
      const res = await api.putUser(draft.username, {
        password: draft.password || undefined,
        role: draft.role,
        acl: draft.acl.filter((r) => r.pattern.trim()),
      });
      setNotice(
        `Пользователь ${draft.username} сохранён` + (res.disconnected ? `; переподключено MQTT-соединений: ${res.disconnected}` : ""),
      );
      setDraft(null);
      load();
    } catch (err: any) {
      setError(err.message);
    }
  }

  async function remove(u: User) {
    if (!confirm(`Удалить пользователя ${u.username}? Его активные подключения будут разорваны.`)) return;
    try {
      await api.deleteUser(u.username);
      setNotice(`Пользователь ${u.username} удалён`);
      load();
    } catch (err: any) {
      setError(err.message);
    }
  }

  return (
    <div className="page">
      <div className="toolbar">
        <h1>Пользователи и права доступа</h1>
        <button className="btn primary" onClick={() => setDraft({ ...emptyDraft, acl: [...emptyDraft.acl] })}>
          Добавить
        </button>
      </div>
      {notice && <div className="alert ok">{notice}</div>}
      {error && <div className="alert">{error}</div>}

      {draft && (
        <form className="card form" onSubmit={save}>
          <h2>{draft.isNew ? "Новый пользователь" : `Изменение: ${draft.username}`}</h2>
          <div className="row">
            <label>
              Имя
              <input
                value={draft.username}
                onChange={(e) => setDraft({ ...draft, username: e.target.value })}
                disabled={!draft.isNew}
                pattern="[A-Za-z0-9_.@\-]{1,64}"
                title="Латинские буквы, цифры, _ . @ -"
                required
              />
            </label>
            <label>
              {draft.isNew ? "Пароль (не менее 8 символов)" : "Новый пароль (пусто — не менять)"}
              <input
                type="password"
                value={draft.password}
                onChange={(e) => setDraft({ ...draft, password: e.target.value })}
                minLength={8}
                maxLength={72}
                required={draft.isNew}
                autoComplete="new-password"
              />
            </label>
            <label>
              Роль
              <select value={draft.role} onChange={(e) => setDraft({ ...draft, role: e.target.value as Role })}>
                {(Object.keys(roleLabel) as Role[]).map((r) => (
                  <option key={r} value={r}>
                    {roleLabel[r]}
                  </option>
                ))}
              </select>
            </label>
          </div>
          <p className="muted small">{roleHint[draft.role]}</p>
          {draft.role !== "admin" && (
            <fieldset className="acl">
              <legend>Правила ACL</legend>
              <p className="muted small">
                Шаблон — фильтр топиков MQTT (<code>+</code>, <code>#</code>). Подстановки: <code>%u</code> — имя пользователя, <code>%c</code> — client ID.
                Всё, что не разрешено, запрещено.
              </p>
              {draft.acl.map((r, i) => (
                <div className="acl-row" key={i}>
                  <input
                    value={r.pattern}
                    placeholder="sensors/%u/#"
                    onChange={(e) => setDraft({ ...draft, acl: draft.acl.map((x, j) => (j === i ? { ...x, pattern: e.target.value } : x)) })}
                    aria-label="Шаблон топика"
                  />
                  <select
                    value={r.access}
                    onChange={(e) => setDraft({ ...draft, acl: draft.acl.map((x, j) => (j === i ? { ...x, access: e.target.value as AclRule["access"] } : x)) })}
                    aria-label="Доступ"
                  >
                    <option value="read">чтение</option>
                    <option value="write">запись</option>
                    <option value="readwrite">чтение и запись</option>
                  </select>
                  <button type="button" className="btn small ghost" onClick={() => setDraft({ ...draft, acl: draft.acl.filter((_, j) => j !== i) })} aria-label="Удалить правило">
                    ✕
                  </button>
                </div>
              ))}
              <button type="button" className="btn small" onClick={() => setDraft({ ...draft, acl: [...draft.acl, { pattern: "", access: "read" }] })}>
                + правило
              </button>
            </fieldset>
          )}
          <div className="actions">
            <button className="btn primary">Сохранить</button>
            <button type="button" className="btn ghost" onClick={() => setDraft(null)}>
              Отмена
            </button>
          </div>
        </form>
      )}

      <div className="card table-wrap">
        <table>
          <thead>
            <tr>
              <th>Имя</th>
              <th>Роль</th>
              <th>Права ACL</th>
              <th>Создан</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {list.map((u) => (
              <tr key={u.username}>
                <td>
                  <b>{u.username}</b> {u.username === self && <span className="badge small">вы</span>}
                </td>
                <td>{roleLabel[u.role]}</td>
                <td>
                  {u.role === "admin" ? (
                    <span className="muted">все топики</span>
                  ) : u.acl.length === 0 ? (
                    <span className="muted">нет доступа</span>
                  ) : (
                    u.acl.map((r, i) => (
                      <code key={i} className="chip">
                        {r.pattern} <span className="muted">{r.access === "readwrite" ? "rw" : r.access === "read" ? "r" : "w"}</span>
                      </code>
                    ))
                  )}
                </td>
                <td className="nowrap">{new Date(u.created_at).toLocaleDateString("ru-RU")}</td>
                <td className="nowrap">
                  <button className="btn small" onClick={() => setDraft({ username: u.username, password: "", role: u.role, acl: u.acl.map((r) => ({ ...r })), isNew: false })}>
                    Изменить
                  </button>{" "}
                  <button className="btn small danger" onClick={() => remove(u)}>
                    Удалить
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
