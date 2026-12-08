import {
  useEffect,
  useRef,
  type ButtonHTMLAttributes,
  type CSSProperties,
  type JSX,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';
import { AlertTriangle, Loader2, Trash2, X } from 'lucide-react';

export type ButtonVariant =
  | 'primary'
  | 'coral'
  | 'secondary'
  | 'ghost'
  | 'danger';

export type ButtonSize = 'xs' | 'sm' | 'md';

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: ButtonSize;
  loading?: boolean;
  pill?: boolean;
  children: ReactNode;
}

const variantClassMap: Record<ButtonVariant, string> = {
  primary: 'primary kk-btn-primary',
  coral: 'kk-btn kk-btn-coral',
  secondary: 'secondary',
  ghost: 'kk-btn kk-btn-ghost',
  danger: 'primary danger kk-btn-danger',
};

const sizeClassMap: Record<ButtonSize, string> = {
  xs: 'kk-btn-xs',
  sm: 'kk-btn-sm',
  md: 'kk-btn-md',
};

export function Button({
  variant = 'secondary',
  size = 'md',
  loading = false,
  pill = false,
  disabled,
  className = '',
  children,
  type = 'button',
  ...rest
}: ButtonProps) {
  return (
    <button
      type={type}
      disabled={disabled || loading}
      className={[
        variantClassMap[variant],
        sizeClassMap[size],
        pill ? 'kk-btn-pill' : '',
        className,
      ]
        .filter(Boolean)
        .join(' ')}
      {...rest}
    >
      {loading ? <Loader2 size={14} className="kk-spin" aria-hidden="true" /> : null}
      {children}
    </button>
  );
}

export type BadgeVariant =
  | 'brand'
  | 'brand-solid'
  | 'coral'
  | 'coral-solid'
  | 'ok'
  | 'ok-solid'
  | 'warn'
  | 'warn-solid'
  | 'danger'
  | 'danger-solid'
  | 'info'
  | 'neutral';

export function Badge({
  variant = 'neutral',
  className = '',
  children,
}: {
  variant?: BadgeVariant;
  className?: string;
  children: ReactNode;
}) {
  return (
    <span
      className={`kk-badge kk-badge--${variant}${className ? ` ${className}` : ''}`}
    >
      {children}
    </span>
  );
}

export type AccentTone =
  | 'brand'
  | 'coral'
  | 'ok'
  | 'warn'
  | 'violet'
  | 'neutral';

export function IconChip({
  icon,
  tone = 'brand',
  size = 'md',
}: {
  icon: ReactNode;
  tone?: AccentTone;
  size?: 'sm' | 'md' | 'lg';
}): JSX.Element {
  return (
    <span className={`bento-icon-chip is-${tone} is-${size}`} aria-hidden="true">
      {icon}
    </span>
  );
}

export interface SectionCardProps {
  title?: ReactNode;
  subtitle?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
  bodyClassName?: string;
}

export function SectionCard({
  title,
  actions,
  children,
  className = '',
  bodyClassName = 'kk-section-body',
}: SectionCardProps) {
  return (
    <section
      className={`settings-section kk-section${className ? ` ${className}` : ''}`}
    >
      {title || actions ? (
        <header className="kk-section-head">
          <div className="kk-section-head-copy">
            {title ? <h2 className="kk-section-title">{title}</h2> : null}
          </div>
          {actions ? <div className="kk-section-actions">{actions}</div> : null}
        </header>
      ) : null}
      <div className={bodyClassName}>{children}</div>
    </section>
  );
}

// 兼容既有页面导入名称
export const Card = SectionCard;

export interface SettingGroupProps {
  title?: string;
  icon?: ReactNode;
  tone?: AccentTone;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
  'data-testid'?: string;
}

export interface SettingRowProps {
  label: string;
  control: ReactNode;
  htmlFor?: string;
  align?: 'center' | 'start';
  stack?: boolean;
  className?: string;
}

export function SettingGroup({
  title,
  icon,
  tone = 'brand',
  actions,
  children,
  className = '',
  'data-testid': dataTestId,
}: SettingGroupProps) {
  return (
    <section
      className={`kk-group${className ? ` ${className}` : ''}`}
      data-testid={dataTestId}
    >
      {title || icon || actions ? (
        <header className="kk-group-head">
          {title || icon ? (
            <div className="kk-group-title">
              {icon ? <IconChip icon={icon} tone={tone} size="sm" /> : null}
              {title ? <h3>{title}</h3> : null}
            </div>
          ) : (
            <span />
          )}
          {actions ? <div className="kk-group-actions">{actions}</div> : null}
        </header>
      ) : null}
      <div className="kk-group-body">{children}</div>
    </section>
  );
}

export function SettingRow({
  label,
  control,
  htmlFor,
  align = 'center',
  stack = false,
  className = '',
}: SettingRowProps) {
  const classes = [
    'kk-row',
    align === 'start' ? 'is-start' : '',
    stack ? 'is-stacked' : '',
    className,
  ]
    .filter(Boolean)
    .join(' ');
  return (
    <div className={classes}>
      {htmlFor ? (
        <label className="kk-row-label" htmlFor={htmlFor}>
          {label}
        </label>
      ) : (
        <span className="kk-row-label">{label}</span>
      )}
      <div className="kk-row-control">{control}</div>
    </div>
  );
}

export interface ToggleProps {
  checked: boolean;
  onChange: (next: boolean) => void;
  label?: ReactNode;
  description?: ReactNode;
  disabled?: boolean;
  ariaLabel?: string;
}

export function Toggle({
  checked,
  onChange,
  label,
  description,
  disabled = false,
  ariaLabel,
}: ToggleProps) {
  return (
    <label className={`kk-toggle-row${disabled ? ' is-disabled' : ''}`}>
      {label || description ? (
        <span className="kk-toggle-copy">
          {label ? <span className="kk-toggle-title">{label}</span> : null}
          {description ? (
            <span className="kk-toggle-desc">{description}</span>
          ) : null}
        </span>
      ) : null}
      <span className={`appearance-switch${disabled ? ' is-disabled' : ''}`}>
        <input
          type="checkbox"
          role="switch"
          checked={checked}
          disabled={disabled}
          aria-checked={checked}
          aria-label={ariaLabel}
          onChange={(e) => {
            if (!disabled) onChange(e.target.checked);
          }}
        />
        <span className="appearance-switch-slider" aria-hidden="true" />
      </span>
    </label>
  );
}

// 兼容既有页面导入名称
export const ToggleSwitch = Toggle;

export function Skeleton({
  className = '',
  style,
}: {
  className?: string;
  style?: CSSProperties;
}) {
  return (
    <div
      className={`kk-skeleton${className ? ` ${className}` : ''}`}
      style={style}
      aria-hidden="true"
    />
  );
}

export function EmptyState({
  icon,
  title,
  description,
  actions,
  compact = false,
}: {
  icon: ReactNode;
  title: string;
  description?: string;
  actions?: ReactNode;
  compact?: boolean;
}) {
  return (
    <div className={`kk-empty${compact ? ' is-compact' : ''}`}>
      <div className="kk-empty-icon" aria-hidden="true">
        {icon}
      </div>
      <h3>{title}</h3>
      {description ? <p>{description}</p> : null}
      {actions ? <div className="kk-empty-actions">{actions}</div> : null}
    </div>
  );
}

const modalStack: symbol[] = [];

function getFocusableElements(container: HTMLElement): HTMLElement[] {
  return Array.from(
    container.querySelectorAll<HTMLElement>(
      'a[href], button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])',
    ),
  ).filter(
    (element) =>
      element.getClientRects().length > 0 &&
      getComputedStyle(element).visibility !== 'hidden',
  );
}

export interface ModalProps {
  open?: boolean;
  title: string;
  close?: () => void;
  onClose?: () => void;
  className?: string;
  heading?: ReactNode;
  footer?: ReactNode;
  children: ReactNode;
}

export function Modal({
  open = true,
  title,
  close,
  onClose,
  className,
  heading,
  footer,
  children,
}: ModalProps) {
  const ref = useRef<HTMLDivElement>(null);
  const closeHandler = close ?? onClose;
  const closeRef = useRef(closeHandler);
  closeRef.current = closeHandler;

  useEffect(() => {
    if (!open) return;
    const token = Symbol('modal');
    modalStack.push(token);
    const previousFocus = document.activeElement as HTMLElement | null;
    if (ref.current && !ref.current.contains(document.activeElement)) {
      ref.current.focus({ preventScroll: true });
    }

    const onKeyDown = (event: KeyboardEvent) => {
      if (modalStack[modalStack.length - 1] !== token) return;
      if (event.key === 'Escape') {
        event.preventDefault();
        closeRef.current?.();
        return;
      }
      if (event.key !== 'Tab' || !ref.current) return;
      const focusable = getFocusableElements(ref.current);
      if (!focusable.length) {
        event.preventDefault();
        ref.current.focus({ preventScroll: true });
        return;
      }
      const first = focusable[0]!;
      const last = focusable[focusable.length - 1]!;
      const active = document.activeElement as HTMLElement | null;
      if (!active || !ref.current.contains(active)) {
        event.preventDefault();
        (event.shiftKey ? last : first).focus();
      } else if (event.shiftKey && active === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && active === last) {
        event.preventDefault();
        first.focus();
      }
    };

    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
      const index = modalStack.lastIndexOf(token);
      if (index !== -1) modalStack.splice(index, 1);
      if (previousFocus && previousFocus.isConnected) {
        previousFocus.focus({ preventScroll: true });
      }
    };
  }, [open]);

  if (!open) return null;

  const backdropClass = className
    ? `modal-backdrop ${className}-backdrop`
    : 'modal-backdrop';
  const dialogClass = className ? `modal-dialog ${className}` : 'modal-dialog';

  return createPortal(
    <div
      className={backdropClass}
      onClick={() => closeRef.current?.()}
    >
      <div
        ref={ref}
        role="dialog"
        aria-modal="true"
        aria-label={title}
        tabIndex={-1}
        className={dialogClass}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="dialog-heading">
          {heading || <h2>{title}</h2>}
          {closeHandler ? (
            <button
              type="button"
              className="icon-button"
              aria-label="关闭"
              onClick={closeHandler}
            >
              <X aria-hidden="true" />
            </button>
          ) : null}
        </div>
        {children}
        {footer ? <div className="dialog-actions">{footer}</div> : null}
      </div>
    </div>,
    document.body,
  );
}

export interface ConfirmDialogProps {
  open?: boolean;
  title: string;
  description: ReactNode;
  detail?: ReactNode;
  error?: string;
  confirmLabel?: string;
  cancelLabel?: string;
  busyLabel?: string;
  busy?: boolean;
  tone?: 'danger' | 'warning' | 'primary';
  onCancel: () => void;
  onConfirm: () => void;
}

export function ConfirmDialog({
  open = true,
  title,
  description,
  detail,
  error,
  confirmLabel = '确认操作',
  cancelLabel = '取消',
  busyLabel = '正在处理…',
  busy = false,
  tone = 'danger',
  onCancel,
  onConfirm,
}: ConfirmDialogProps) {
  return (
    <Modal
      open={open}
      title={title}
      className="confirm-dialog"
      close={busy ? undefined : onCancel}
    >
      <div className="confirm-dialog-body">
        <div className={`confirm-dialog-icon is-${tone}`} aria-hidden="true">
          {tone === 'danger' ? <Trash2 /> : <AlertTriangle />}
        </div>
        <div className="confirm-dialog-copy">
          <div className="confirm-dialog-desc">
            {typeof description === 'string' ? (
              <p>{description}</p>
            ) : (
              description
            )}
          </div>
          {detail ? (
            <div className="confirm-dialog-detail">
              {typeof detail === 'string' ? <p>{detail}</p> : detail}
            </div>
          ) : null}
        </div>
      </div>
      {error ? (
        <p className="confirm-dialog-error" role="alert">
          {error}
        </p>
      ) : null}
      <div className="dialog-actions">
        <button
          type="button"
          className="secondary"
          disabled={busy}
          onClick={onCancel}
        >
          {cancelLabel}
        </button>
        <button
          type="button"
          className={tone === 'danger' ? 'primary danger' : 'primary'}
          disabled={busy}
          onClick={onConfirm}
        >
          {busy ? busyLabel : confirmLabel}
        </button>
      </div>
    </Modal>
  );
}
