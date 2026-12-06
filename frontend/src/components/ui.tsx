import type { ButtonHTMLAttributes, ReactNode } from 'react';
import { Loader2 } from 'lucide-react';

export type ButtonVariant =
  | 'primary'
  | 'coral'
  | 'secondary'
  | 'ghost'
  | 'danger';

export type ButtonSize = 'xs' | 'sm' | 'md';

interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: ButtonSize;
  loading?: boolean;
  pill?: boolean;
  children: ReactNode;
}

const variantClasses: Record<ButtonVariant, string> = {
  primary:
    'bg-[var(--brand-solid)] text-[var(--on-solid)] border border-transparent hover:bg-[var(--brand-solid-hover)]',
  coral:
    'bg-[var(--coral-solid)] text-[var(--on-solid)] border border-transparent hover:bg-[var(--coral-solid-hover)]',
  secondary:
    'bg-[var(--bg-surface)] text-[var(--text-primary)] border border-[var(--border-strong)] hover:bg-[var(--bg-hover)]',
  ghost:
    'bg-transparent text-[var(--text-secondary)] border border-transparent hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]',
  danger:
    'bg-[var(--danger-solid)] text-[var(--on-solid)] border border-transparent hover:bg-[var(--danger-solid-hover)]',
};

const sizeClasses: Record<ButtonSize, string> = {
  xs: 'h-7 px-2.5 text-xs gap-1',
  sm: 'h-8 px-3 text-xs gap-1.5',
  md: 'h-9 px-3.5 text-sm gap-2',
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
      className={`inline-flex shrink-0 items-center justify-center font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--brand)] disabled:pointer-events-none disabled:opacity-50 ${
        pill ? 'rounded-full' : 'rounded-lg'
      } ${variantClasses[variant]} ${sizeClasses[size]} ${className}`}
      {...rest}
    >
      {loading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : null}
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

const badgeClasses: Record<BadgeVariant, string> = {
  brand:
    'bg-[var(--brand-soft)] text-[var(--brand)] border-[var(--brand-soft-border)]',
  'brand-solid':
    'bg-[var(--brand-solid)] text-[var(--on-solid)] border-transparent',
  coral:
    'bg-[var(--coral-soft)] text-[var(--coral)] border-[var(--coral-soft-border)]',
  'coral-solid':
    'bg-[var(--coral-solid)] text-[var(--on-solid)] border-transparent',
  ok: 'bg-[var(--ok-soft)] text-[var(--ok)] border-[var(--ok-soft-border)]',
  'ok-solid': 'bg-[var(--ok-solid)] text-[var(--on-solid)] border-transparent',
  warn: 'bg-[var(--warn-soft)] text-[var(--warn)] border-[var(--warn-soft-border)]',
  'warn-solid': 'bg-[var(--warn-solid)] text-[var(--on-solid)] border-transparent',
  danger:
    'bg-[var(--danger-soft)] text-[var(--danger)] border-[var(--danger-soft-border)]',
  'danger-solid':
    'bg-[var(--danger-solid)] text-[var(--on-solid)] border-transparent',
  info: 'bg-[var(--info-soft)] text-[var(--info)] border-[var(--info-soft-border)]',
  neutral:
    'bg-[var(--bg-subtle)] text-[var(--text-secondary)] border-[var(--border-subtle)]',
};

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
      className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-medium leading-4 ${badgeClasses[variant]} ${className}`}
    >
      {children}
    </span>
  );
}

export function Card({
  title,
  subtitle,
  actions,
  children,
  className = '',
  bodyClassName = 'p-5',
}: {
  title?: ReactNode;
  subtitle?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
  bodyClassName?: string;
}) {
  return (
    <section className={`kk-card ${className}`}>
      {title || subtitle || actions ? (
        <header className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--border-subtle)] px-5 py-3.5">
          <div className="min-w-0">
            {title ? (
              <h2 className="text-sm font-semibold text-[var(--text-primary)]">
                {title}
              </h2>
            ) : null}
            {subtitle ? (
              <p className="mt-0.5 text-xs text-[var(--text-secondary)]">{subtitle}</p>
            ) : null}
          </div>
          {actions ? <div className="flex items-center gap-2">{actions}</div> : null}
        </header>
      ) : null}
      <div className={bodyClassName}>{children}</div>
    </section>
  );
}

export function ToggleSwitch({
  checked,
  onChange,
  label,
  description,
  disabled = false,
}: {
  checked: boolean;
  onChange: (next: boolean) => void;
  label?: string;
  description?: string;
  disabled?: boolean;
}) {
  return (
    <label
      className={`flex items-start justify-between gap-4 ${
        disabled ? 'cursor-not-allowed opacity-60' : 'cursor-pointer'
      }`}
    >
      {label || description ? (
        <span className="min-w-0 flex-1">
          {label ? (
            <span className="block text-sm font-medium text-[var(--text-primary)]">
              {label}
            </span>
          ) : null}
          {description ? (
            <span className="mt-0.5 block text-xs text-[var(--text-secondary)]">
              {description}
            </span>
          ) : null}
        </span>
      ) : null}
      <button
        type="button"
        role="switch"
        aria-checked={checked}
        disabled={disabled}
        onClick={() => !disabled && onChange(!checked)}
        className={`relative inline-flex h-6 w-10 shrink-0 items-center rounded-full border transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--brand)] ${
          checked
            ? 'border-transparent bg-[var(--brand-solid)]'
            : 'border-[var(--border-strong)] bg-[var(--bg-subtle)]'
        }`}
      >
        <span
          className={`inline-block h-4 w-4 rounded-full transition-transform ${
            checked
              ? 'translate-x-5 bg-[var(--on-solid)]'
              : 'translate-x-1 bg-[var(--text-muted)]'
          }`}
        />
      </button>
    </label>
  );
}

export function Skeleton({ className = '' }: { className?: string }) {
  return <div className={`kk-skeleton ${className}`} aria-hidden="true" />;
}

export function EmptyState({
  icon,
  title,
  description,
  actions,
}: {
  icon: ReactNode;
  title: string;
  description: string;
  actions?: ReactNode;
}) {
  return (
    <div className="flex flex-col items-center justify-center rounded-xl border border-dashed border-[var(--border-strong)] bg-[var(--bg-subtle)] px-6 py-12 text-center">
      <div className="mb-3 flex h-11 w-11 items-center justify-center rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-secondary)]">
        {icon}
      </div>
      <h3 className="text-sm font-semibold text-[var(--text-primary)]">{title}</h3>
      <p className="mt-1 max-w-md text-xs leading-relaxed text-[var(--text-secondary)]">
        {description}
      </p>
      {actions ? <div className="mt-4 flex flex-wrap justify-center gap-2">{actions}</div> : null}
    </div>
  );
}
