import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Pencil, Plus, Trash2, X } from "lucide-react";
import { api, type AclRule, type Role, type User } from "../api";
import { Dialog, ErrorState, PageHeader, useFeedback } from "../ui";

const roleLabel: Record<Role, string> = {
  admin: "Администратор",
  viewer: "Наблюдатель",
  device: "Устройство",
};

const roleHint: Record<Role, string> = {
  admin: "Полный доступ к панели и ко всем топикам MQTT.",
  viewer: "Просмотр панели; доступ по MQTT определяется правилами ACL.",
  device: "Только MQTT, доступ к топикам по правилам ACL. Вход в панель запрещён.",
};

interface Draft {
  username: string;
  password: string;
  role: Role;
  acl: AclRule[];
  isNew: boolean;
}

const newDraft = (): Draft => ({ username: "", password: "", role: "device", acl: [{ pattern: "sensors/%u/#", access: "readwrite" }], isNew: true });

export function Users({ self }: { self: string }) {
  const { confirm, toast } = useFeedback();
  const [list, setList] = useState<User[] | null>(null);
  const [draft, setDraft] = useState<Draft | null>(null);
  const [error, setError] = useState("");
  const [formError, setFormError] = useState("");
  const [busy, setBusy] = useState(false);

  const load = useCallback(() => {
    api.users().then(
      (l) => {
        setList(l);
        setError("");
      },
      (e) => setError(e.message),
    );
  }, []);
  useEffect(load, [load]);

  async function save(e: FormEvent) {
    e.preventDefault();
    if (!draft) return;
    setFormError("");
    setBusy(true);
    try {
      const res = await api.putUser(draft.username, {
        password: draft.password || undefined,
        role: draft.role,
        acl: draft.acl.filter((r) => r.pattern.trim()),
      });
      toast(`Пользователь ${draft.username} сохранён` + (res.disconnected ? `, переподключено соединений: ${res.disconnected}` : ""));
      setDraft(null);
      load();
    } catch (err: any) {
      setFormError(err.message);
    } finally {
      setBusy(false);
    }
  }

  async function remove(u: User) {
    const ok = await confirm({
      title: `Удалить пользователя ${u.username}?`,
      body: "Активные подключения этого пользователя будут разорваны, сохранённые сессии удалены.",
      confirmLabel: "Удалить пользователя",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.deleteUser(u.username);
      toast(`Пользователь ${u.username} удалён`);
      load();
    } catch (err: any) {
      toast(err.message, "bad");
    }
  }

  const setAcl = (fn: (a: AclRule[]) => AclRule[]) => setDraft((d) => (d ? { ...d, acl: fn(d.acl) } : d));

  return (
    <div className="page">
      <PageHeader
        title="Пользователи"
        subtitle="Учётные записи панели и MQTT-клиентов с правилами доступа."
        actions={
          <button className="btn primary" onClick={() => (setFormError(""), setDraft(newDraft()))}>
            <Plus size={16} /> Добавить пользователя
          </button>
        }
      />
      {error && <ErrorState message={error} onRetry={load} />}
      <div className="panel table-wrap">
        <table className="data">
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
            {(list ?? []).map((u) => (
              <tr key={u.username}>
                <td>
                  <b>{u.username}</b>
                  {u.username === self && <span className="tag">вы</span>}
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
                <td className="nowrap" style={{ textAlign: "right" }}>
                  <button
                    className="btn ghost sm icon"
                    title="Изменить"
                    aria-label={`Изменить ${u.username}`}
                    onClick={() => (setFormError(""), setDraft({ username: u.username, password: "", role: u.role, acl: u.acl.map((r) => ({ ...r })), isNew: false }))}
                  >
                    <Pencil size={14} />
                  </button>
                  <button className="btn ghost sm icon" title="Удалить" aria-label={`Удалить ${u.username}`} onClick={() => remove(u)}>
                    <Trash2 size={14} />
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <Dialog
        open={draft !== null}
        wide
        title={draft?.isNew ? "Новый пользователь" : `Изменение: ${draft?.username}`}
        onClose={() => setDraft(null)}
        footer={
          <>
            <button type="button" className="btn" onClick={() => setDraft(null)}>
              Отмена
            </button>
            <button type="submit" form="user-form" className="btn primary" disabled={busy}>
              Сохранить
            </button>
          </>
        }
      >
        {draft && (
          <form id="user-form" className="form" onSubmit={save}>
            <div className="row">
              <label className="field">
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
              <label className="field">
                {draft.isNew ? "Пароль (от 8 символов)" : "Новый пароль"}
                <input
                  type="password"
                  value={draft.password}
                  onChange={(e) => setDraft({ ...draft, password: e.target.value })}
                  minLength={8}
                  maxLength={72}
                  required={draft.isNew}
                  autoComplete="new-password"
                  placeholder={draft.isNew ? "" : "пусто: не менять"}
                />
              </label>
              <label className="field">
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
                <p className="muted small" style={{ marginBottom: 8 }}>
                  Шаблон: фильтр топиков MQTT (<code>+</code>, <code>#</code>). Подстановки: <code>%u</code> имя пользователя, <code>%c</code> client ID. Всё, что не разрешено,
                  запрещено.
                </p>
                {draft.acl.map((r, i) => (
                  <div className="acl-row" key={i}>
                    <input
                      className="mono"
                      value={r.pattern}
                      placeholder="sensors/%u/#"
                      onChange={(e) => setAcl((a) => a.map((x, j) => (j === i ? { ...x, pattern: e.target.value } : x)))}
                      aria-label="Шаблон топика"
                    />
                    <select value={r.access} onChange={(e) => setAcl((a) => a.map((x, j) => (j === i ? { ...x, access: e.target.value as AclRule["access"] } : x)))} aria-label="Доступ">
                      <option value="read">чтение</option>
                      <option value="write">запись</option>
                      <option value="readwrite">чтение и запись</option>
                    </select>
                    <button type="button" className="btn ghost sm icon" onClick={() => setAcl((a) => a.filter((_, j) => j !== i))} aria-label="Удалить правило" title="Удалить правило">
                      <X size={14} />
                    </button>
                  </div>
                ))}
                <button type="button" className="btn sm" onClick={() => setAcl((a) => [...a, { pattern: "", access: "read" }])}>
                  <Plus size={14} /> Правило
                </button>
              </fieldset>
            )}
            {formError && <ErrorState message={formError} />}
          </form>
        )}
      </Dialog>
    </div>
  );
}
