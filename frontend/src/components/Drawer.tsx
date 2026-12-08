import { useEffect, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { X } from 'lucide-react';

export interface DrawerProps {
  open: boolean;
  onClose: () => void;
  title: ReactNode;
  subtitle?: ReactNode;
  children: ReactNode;
  footer?: ReactNode;
}

export function Drawer({
  open,
  onClose,
  title,
  subtitle,
  children,
  footer,
}: DrawerProps) {
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, onClose]);

  if (!open) return null;

  return createPortal(
    <div
      className="kk-drawer-backdrop"
      onClick={onClose}
      role="dialog"
      aria-modal="true"
    >
      <aside className="kk-drawer" onClick={(e) => e.stopPropagation()}>
        <header className="kk-drawer-head">
          <div style={{ minWidth: 0 }}>
            <h2 className="kk-truncate">{title}</h2>
            {subtitle ? <p>{subtitle}</p> : null}
          </div>
          <button
            type="button"
            className="icon-button"
            onClick={onClose}
            aria-label="关闭抽屉"
          >
            <X aria-hidden="true" />
          </button>
        </header>
        <div className="kk-drawer-body">{children}</div>
        {footer ? <footer className="kk-drawer-foot">{footer}</footer> : null}
      </aside>
    </div>,
    document.body,
  );
}
