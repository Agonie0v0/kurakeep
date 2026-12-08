import {
  createContext,
  useCallback,
  useContext,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';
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
      setItems((prev) => [...prev.slice(-3), { id, kind, title, detail }]);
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
      {typeof document !== 'undefined' && items.length > 0
        ? createPortal(
            <div aria-live="polite" className="kk-toast-stack">
              {items.map((item, idx) => (
                <ToastCard
                  key={item.id}
                  item={item}
                  isPrimary={idx === 0}
                  onClose={() => dismiss(item.id)}
                />
              ))}
            </div>,
            document.body,
          )
        : null}
    </ToastContext.Provider>
  );
}

function ToastCard({
  item,
  isPrimary,
  onClose,
}: {
  item: ToastItem;
  isPrimary: boolean;
  onClose: () => void;
}) {
  const iconMap: Record<ToastKind, typeof Info> = {
    success: CheckCircle2,
    error: AlertCircle,
    warning: TriangleAlert,
    info: Info,
  };
  const Icon = iconMap[item.kind];

  return (
    <div
      id={isPrimary ? 'toast' : undefined}
      role="status"
      className={`app-toast is-${item.kind}`}
    >
      <span className="app-toast-icon" aria-hidden="true">
        <Icon />
      </span>
      <div className="app-toast-text">
        <strong>{item.title}</strong>
        {item.detail ? <small>{item.detail}</small> : null}
      </div>
      <button
        type="button"
        onClick={onClose}
        aria-label="关闭通知"
        className="app-toast-close"
      >
        <X size={14} aria-hidden="true" />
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
