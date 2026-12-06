import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { Check, CircleAlert, Copy, Inbox, X } from "lucide-react";

export function useTick(ms: number) {
  const [n, setN] = useState(0);
  useEffect(() => {
    const t = window.setInterval(() => setN((v) => v + 1), ms);
    return () => window.clearInterval(t);
  }, [ms]);
  return n;
}

export type StatusKind = "ok" | "warn" | "bad" | "idle";

export function Status({ kind, children }: { kind: StatusKind; children: ReactNode }) {
  return (
    <span className={`status ${kind === "idle" ? "" : kind}`}>
      <span className={`dot ${kind === "idle" ? "" : kind}`} aria-hidden="true" />
      {children}
    </span>
  );
}

export function PageHeader({ title, subtitle, actions }: { title: ReactNode; subtitle?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="page-head">
      <div>
        <h1>{title}</h1>
        {subtitle && <p>{subtitle}</p>}
      </div>
      {actions && <div className="page-actions">{actions}</div>}
    </div>
  );
}

export function EmptyState({ icon, title, children, action }: { icon?: ReactNode; title: string; children?: ReactNode; action?: ReactNode }) {
  return (
    <div className="empty panel">
      {icon ?? <Inbox size={28} strokeWidth={1.5} />}
      <h2>{title}</h2>
      {children && <p>{children}</p>}
      {action}
    </div>
  );
}

export function ErrorState({ message, onRetry }: { message: string; onRetry?: () => void }) {
  return (
    <div className="alert" role="alert">
      <CircleAlert size={16} />
      <div style={{ flex: 1 }}>{message}</div>
      {onRetry && (
        <button className="btn sm" onClick={onRetry}>
          Повторить
        </button>
      )}
    </div>
  );
}

export function Skeletons({ n = 3 }: { n?: number }) {
  return (
    <div className="cards" aria-busy="true" aria-label="Загрузка">
      {Array.from({ length: n }, (_, i) => (
        <div key={i} className="skeleton" />
      ))}
    </div>
  );
}

export function Dialog({
  open,
  title,
  onClose,
  children,
  footer,
  wide,
}: {
  open: boolean;
  title: string;
  onClose: () => void;
  children: ReactNode;
  footer?: ReactNode;
  wide?: boolean;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const d = ref.current;
    if (!d) return;
    if (open && !d.open) d.showModal();
    if (!open && d.open) d.close();
  }, [open]);
  if (!open) return <dialog ref={ref} />;
  return (
    <dialog ref={ref} className={wide ? "wide" : ""} onCancel={(e) => (e.preventDefault(), onClose())} aria-label={title}>
      <div className="dialog-head">
        <h2>{title}</h2>
      </div>
      <div className="dialog-body">{children}</div>
      {footer && <div className="dialog-foot">{footer}</div>}
    </dialog>
  );
}

interface ConfirmOpts {
  title: string;
  body: ReactNode;
  confirmLabel: string;
  altLabel?: string;
  danger?: boolean;
}

interface Feedback {
  toast: (text: string, kind?: "ok" | "bad") => void;
  confirm: (o: ConfirmOpts) => Promise<boolean | "alt">;
}

const FeedbackCtx = createContext<Feedback>({ toast: () => {}, confirm: async () => false });

export const useFeedback = () => useContext(FeedbackCtx);

export function FeedbackProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<{ id: number; text: string; kind: "ok" | "bad" }[]>([]);
  const [ask, setAsk] = useState<(ConfirmOpts & { resolve: (v: boolean | "alt") => void }) | null>(null);
  const idRef = useRef(0);

  const toast = useCallback((text: string, kind: "ok" | "bad" = "ok") => {
    const id = ++idRef.current;
    setToasts((l) => [...l, { id, text, kind }]);
    window.setTimeout(() => setToasts((l) => l.filter((t) => t.id !== id)), kind === "bad" ? 7000 : 3500);
  }, []);

  const confirm = useCallback((o: ConfirmOpts) => new Promise<boolean | "alt">((resolve) => setAsk({ ...o, resolve })), []);

  const close = (v: boolean | "alt") => {
    ask?.resolve(v);
    setAsk(null);
  };

  return (
    <FeedbackCtx.Provider value={{ toast, confirm }}>
      {children}
      <Dialog
        open={ask !== null}
        title={ask?.title ?? ""}
        onClose={() => close(false)}
        footer={
          <>
            <button className="btn" onClick={() => close(false)}>
              Отмена
            </button>
            {ask?.altLabel && (
              <button className="btn" onClick={() => close("alt")}>
                {ask.altLabel}
              </button>
            )}
            <button className={`btn ${ask?.danger ? "danger" : "primary"}`} onClick={() => close(true)} autoFocus>
              {ask?.confirmLabel}
            </button>
          </>
        }
      >
        {ask?.body}
      </Dialog>
      <div className="toasts" role="status" aria-live="polite">
        {toasts.map((t) => (
          <div key={t.id} className={`toast ${t.kind}`}>
            {t.kind === "ok" ? <Check size={16} /> : <CircleAlert size={16} />}
            {t.text}
          </div>
        ))}
      </div>
    </FeedbackCtx.Provider>
  );
}

export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand("copy");
    ta.remove();
    return ok;
  }
}

export function CopyButton({ text, label = "Копировать", className = "btn ghost sm icon" }: { text: string; label?: string; className?: string }) {
  const { toast } = useFeedback();
  return (
    <button
      type="button"
      className={className}
      title={label}
      aria-label={label}
      onClick={async () => {
        const ok = await copyText(text);
        toast(ok ? "Скопировано" : "Не удалось скопировать", ok ? "ok" : "bad");
      }}
    >
      <Copy size={14} />
    </button>
  );
}

export function CodeBlock({ text }: { text: string }) {
  return (
    <div className="codeblock">
      <pre>{text}</pre>
      <span className="copy">
        <CopyButton text={text} />
      </span>
    </div>
  );
}

export function CloseButton({ onClick }: { onClick: () => void }) {
  return (
    <button className="btn ghost sm icon" onClick={onClick} title="Закрыть" aria-label="Закрыть">
      <X size={16} />
    </button>
  );
}

export function Inspector({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  return (
    <aside className="inspector" aria-label="Инспектор">
      <div className="inspector-head">
        <h2>{title}</h2>
        <span style={{ display: "flex", gap: 4 }}>
          <CopyButton text={title} label="Копировать идентификатор" />
          <CloseButton onClick={onClose} />
        </span>
      </div>
      <div className="inspector-body">{children}</div>
    </aside>
  );
}

export function KV({ rows }: { rows: [string, ReactNode][] }) {
  return (
    <dl className="kv">
      {rows.map(([k, v]) => (
        <div key={k} style={{ display: "contents" }}>
          <dt>{k}</dt>
          <dd>{v}</dd>
        </div>
      ))}
    </dl>
  );
}
