import {
  createContext,
  useCallback,
  useContext,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { AlertCircle, CheckCircle2, Info, TriangleAlert, X } from 'lucide-react';

export type ToastKind = 'success' | 'error' | 'info' | 'warning';

interface ToastItem {
  id: number;
  kind: ToastKind;
  title: string;
  detail?: string;
}

interface ToastContextValue {
  pushToast: (kind: ToastKind, title: string, detail?: string) => void;
  success: (title: string, detail?: string) => void;
  error: (title: string, detail?: string) => void;
  info: (title: string, detail?: string) => void;
  warning: (title: string, detail?: string) => void;
}

const ToastContext = createContext<ToastContextValue | null>(null);

export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([]);
  const nextId = useRef(1);

  const dismiss = useCallback((id: number) => {
    setItems((prev) => prev.filter((it) => it.id !== id));
  }, []);

  const pushToast = useCallback(
    (kind: ToastKind, title: string, detail?: string) => {
      const id = nextId.current++;
      setItems((prev) => [...prev.slice(-4), { id, kind, title, detail }]);
      window.setTimeout(() => {
        dismiss(id);
      }, kind === 'error' ? 5200 : 3400);
    },
    [dismiss],
  );

  const value = useMemo<ToastContextValue>(
    () => ({
      pushToast,
      success: (title, detail) => pushToast('success', title, detail),
      error: (title, detail) => pushToast('error', title, detail),
      info: (title, detail) => pushToast('info', title, detail),
      warning: (title, detail) => pushToast('warning', title, detail),
    }),
    [pushToast],
  );

  return (
    <ToastContext.Provider value={value}>
      {children}
      <div
        aria-live="polite"
        className="pointer-events-none fixed right-4 bottom-4 z-50 flex w-full max-w-sm flex-col gap-2"
      >
        {items.map((item) => (
          <ToastCard key={item.id} item={item} onClose={() => dismiss(item.id)} />
        ))}
      </div>
    </ToastContext.Provider>
  );
}

function ToastCard({ item, onClose }: { item: ToastItem; onClose: () => void }) {
  const styles: Record<ToastKind, { color: string; bg: string; border: string; Icon: typeof Info }> = {
    success: {
      color: 'text-[var(--ok)]',
      bg: 'bg-[var(--ok-soft)]',
      border: 'border-[var(--ok-soft-border)]',
      Icon: CheckCircle2,
    },
    error: {
      color: 'text-[var(--danger)]',
      bg: 'bg-[var(--danger-soft)]',
      border: 'border-[var(--danger-soft-border)]',
      Icon: AlertCircle,
    },
    warning: {
      color: 'text-[var(--warn)]',
      bg: 'bg-[var(--warn-soft)]',
      border: 'border-[var(--warn-soft-border)]',
      Icon: TriangleAlert,
    },
    info: {
      color: 'text-[var(--brand)]',
      bg: 'bg-[var(--brand-soft)]',
      border: 'border-[var(--brand-soft-border)]',
      Icon: Info,
    },
  };

  const cfg = styles[item.kind];
  const Icon = cfg.Icon;

  return (
    <div
      role="status"
      className="kk-popover pointer-events-auto flex items-start gap-3 px-3.5 py-3"
    >
      <div
        className={`mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-md border ${cfg.bg} ${cfg.border} ${cfg.color}`}
      >
        <Icon className="h-3.5 w-3.5" />
      </div>
      <div className="min-w-0 flex-1">
        <p className="text-sm font-medium text-[var(--text-primary)]">{item.title}</p>
        {item.detail ? (
          <p className="mt-0.5 break-words text-xs text-[var(--text-secondary)]">
            {item.detail}
          </p>
        ) : null}
      </div>
      <button
        type="button"
        onClick={onClose}
        aria-label="关闭通知"
        className="rounded-md p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
      >
        <X className="h-3.5 w-3.5" />
      </button>
    </div>
  );
}

export function useToast() {
  const ctx = useContext(ToastContext);
  if (!ctx) {
    throw new Error('useToast must be used within ToastProvider');
  }
  return ctx;
}
