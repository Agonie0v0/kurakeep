import {
  useEffect,
  useRef,
  type ButtonHTMLAttributes,
  type CSSProperties,
  type HTMLAttributes,
  type InputHTMLAttributes,
  type JSX,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';
import { AlertTriangle, Loader2, Search, Trash2, X } from 'lucide-react';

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
  primary: 'btn btn-primary',
  coral: 'btn btn-coral',
  secondary: 'btn',
  ghost: 'btn btn-ghost',
  danger: 'btn btn-danger-solid',
};

const sizeClassMap: Record<ButtonSize, string> = {
  xs: 'btn-sm',
  sm: 'btn-sm',
  md: '',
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
        pill ? 'btn-pill' : '',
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

const badgeClassMap: Record<BadgeVariant, string> = {
  brand: 'b-accent',
  'brand-solid': 'b-accent b-solid',
  coral: 'b-jav',
  'coral-solid': 'b-jav b-solid',
  ok: 'b-ok',
  'ok-solid': 'b-ok b-solid',
  warn: 'b-warn',
  'warn-solid': 'b-warn b-solid',
  danger: 'b-danger',
  'danger-solid': 'b-danger b-solid',
  info: 'b-accent',
  neutral: '',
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
      className={['badge', badgeClassMap[variant], className]
        .filter(Boolean)
        .join(' ')}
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

export type SkeletonSize =
  | 'xs'
  | 'sm'
  | 'line'
  | 'title'
  | 'chip'
  | 'heading'
  | 'row'
  | 'md'
  | 'ctl'
  | 'row-lg'
  | 'item'
  | 'item-lg'
  | 'box'
  | 'card'
  | 'banner'
  | 'lg'
  | 'hero'
  | 'panel'
  | 'tall'
  | 'xl'
  | 'canvas';

export type SkeletonWidth = 'full' | '88' | '80' | '70' | '55' | 'sm';

export function Skeleton({
  size,
  width,
  panel = false,
  className = '',
}: {
  size?: SkeletonSize;
  width?: SkeletonWidth;
  panel?: boolean;
  className?: string;
}) {
  return (
    <div
      className={cx(
        'kk-skeleton',
        size && `kk-skeleton-${size}`,
        width && `kk-skeleton-w-${width}`,
        panel && 'is-panel',
        className,
      )}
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
  backdropClassName?: string;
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
  backdropClassName,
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

  const derivedBackdrop = className
    ? className
        .split(/\s+/)
        .filter(Boolean)
        .map((cls) => `${cls}-backdrop`)
    : [];
  const backdropClass = Array.from(
    new Set([
      'modal-backdrop',
      ...derivedBackdrop,
      ...(backdropClassName
        ? backdropClassName.split(/\s+/).filter(Boolean)
        : []),
    ]),
  ).join(' ');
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
      backdropClassName="confirm-dialog-backdrop"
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
          className="btn"
          disabled={busy}
          onClick={onCancel}
        >
          {cancelLabel}
        </button>
        <button
          type="button"
          className={
            tone === 'danger' ? 'btn btn-danger-solid' : 'btn btn-primary'
          }
          disabled={busy}
          onClick={onConfirm}
        >
          {busy ? busyLabel : confirmLabel}
        </button>
      </div>
    </Modal>
  );
}


/* ==========================================================================
   v3 设计系统辅助组件（对应 components.css 中的 .page-head / .panel / .seg 等）
   ========================================================================== */

function cx(...parts: Array<string | false | null | undefined>): string {
  return parts.filter(Boolean).join(' ');
}

export function PageHeader({
  title,
  views,
  meta,
  actions,
  className,
}: {
  title: ReactNode;
  views?: ReactNode;
  /** 标题右侧的元信息（计数、说明等） */
  meta?: ReactNode;
  actions?: ReactNode;
  className?: string;
}) {
  return (
    <header className={cx('page-head', Boolean(views) && 'has-views', className)}>
      <div className="page-head-left">
        <h1 className="t-page">{title}</h1>
        {meta ? <span className="t-meta">{meta}</span> : null}
      </div>
      {views}
      {actions ? <div className="page-actions">{actions}</div> : null}
    </header>
  );
}

export interface SectionTabItem<T extends string = string> {
  id: T;
  label: ReactNode;
  badge?: number;
  warn?: boolean;
  dot?: boolean;
  dotTone?: 'warn' | 'danger' | 'ok';
  disabled?: boolean;
}

export interface SectionTabsProps<T extends string = string> {
  id?: string;
  label: string;
  tabs: readonly SectionTabItem<T>[];
  active: T;
  onChange: (tab: T) => void;
  className?: string;
}

export function SectionTabs<T extends string = string>({
  id,
  label,
  tabs,
  active,
  onChange,
  className,
}: SectionTabsProps<T>) {
  const containerRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const reveal = () => {
      const tab = el.querySelector<HTMLElement>('[aria-selected="true"]');
      if (!tab) return;
      const box = tab.getBoundingClientRect();
      const bounds = el.getBoundingClientRect();
      if (box.left < bounds.left || box.right > bounds.right) {
        el.scrollLeft += box.left - bounds.left - (bounds.width - box.width) / 2;
      }
    };
    reveal();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(reveal);
    observer.observe(el);
    return () => observer.disconnect();
  }, [active]);

  const moveFocus = (targetIndex: number) => {
    const nextTab = tabs[targetIndex];
    if (!nextTab || nextTab.disabled) return;
    onChange(nextTab.id);
    const btnId = id ? `${id}-tab-${nextTab.id}` : undefined;
    if (btnId) {
      document.getElementById(btnId)?.focus();
    } else {
      const btns = containerRef.current?.querySelectorAll<HTMLElement>('[role="tab"]');
      btns?.[targetIndex]?.focus();
    }
  };

  return (
    <div
      ref={containerRef}
      className={cx('section-tabs', className)}
      role="tablist"
      aria-label={label}
      onKeyDown={(event) => {
        const enabledIndices = tabs
          .map((t, idx) => (t.disabled ? -1 : idx))
          .filter((idx) => idx >= 0);
        if (!enabledIndices.length) return;
        const activePos = enabledIndices.findIndex((idx) => tabs[idx]?.id === active);
        const cur = activePos >= 0 ? activePos : 0;
        let targetPos = -1;
        if (event.key === 'ArrowRight') targetPos = (cur + 1) % enabledIndices.length;
        else if (event.key === 'ArrowLeft')
          targetPos = (cur + enabledIndices.length - 1) % enabledIndices.length;
        else if (event.key === 'Home') targetPos = 0;
        else if (event.key === 'End') targetPos = enabledIndices.length - 1;
        if (targetPos < 0) return;
        const targetIdx = enabledIndices[targetPos];
        if (targetIdx === undefined) return;
        event.preventDefault();
        moveFocus(targetIdx);
      }}
    >
      {tabs.map((tab) => {
        const isActive = tab.id === active;
        const badgeCount = typeof tab.badge === 'number' && tab.badge > 0 ? tab.badge : 0;
        return (
          <button
            key={tab.id}
            type="button"
            role="tab"
            id={id ? `${id}-tab-${tab.id}` : undefined}
            data-testid={id ? `${id}-tab-${tab.id}` : `section-tab-${tab.id}`}
            className={cx('section-tab', isActive && 'is-active')}
            aria-selected={isActive}
            tabIndex={isActive ? 0 : -1}
            disabled={tab.disabled}
            onClick={() => onChange(tab.id)}
          >
            <span className="section-tab-label">{tab.label}</span>
            {badgeCount > 0 ? (
              <span className={cx('section-tab-badge', tab.warn && 'is-warn')}>
                {badgeCount > 99 ? '99+' : badgeCount}
              </span>
            ) : null}
            {tab.dot ? (
              <span
                className={cx('section-tab-dot', tab.dotTone && `is-${tab.dotTone}`)}
                aria-hidden="true"
              />
            ) : null}
          </button>
        );
      })}
    </div>
  );
}

export interface PanelProps {
  title?: ReactNode;
  icon?: ReactNode;
  /** 标题旁的小徽标 / 计数 */
  badge?: ReactNode;
  actions?: ReactNode;
  /** 无内边距（列表、表格、网格自带间距时使用） */
  flush?: boolean;
  className?: string;
  bodyClassName?: string;
  children?: ReactNode;
}

export function Panel({
  title,
  icon,
  badge,
  actions,
  flush = false,
  className,
  bodyClassName,
  children,
}: PanelProps) {
  return (
    <section className={cx('panel', className)}>
      {title || actions ? (
        <header className="panel-head">
          <div className="panel-title">
            {icon}
            {title ? <h2 className="t-section">{title}</h2> : null}
            {badge}
          </div>
          {actions ? <div className="row-act">{actions}</div> : null}
        </header>
      ) : null}
      {children !== undefined && children !== null ? (
        <div className={cx('panel-body', flush && 'flush', bodyClassName)}>
          {children}
        </div>
      ) : null}
    </section>
  );
}

export interface SegmentedOption<T extends string = string> {
  value: T;
  label: ReactNode;
  disabled?: boolean;
}

export function Segmented<T extends string = string>({
  value,
  options,
  onChange,
  ariaLabel,
  className,
}: {
  value: T;
  options: readonly SegmentedOption<T>[];
  onChange: (next: T) => void;
  ariaLabel?: string;
  className?: string;
}) {
  return (
    <div className={cx('seg', className)} role="group" aria-label={ariaLabel}>
      {options.map((opt) => (
        <button
          key={opt.value}
          type="button"
          className={value === opt.value ? 'on' : undefined}
          aria-pressed={value === opt.value}
          disabled={opt.disabled}
          onClick={() => onChange(opt.value)}
        >
          {opt.label}
        </button>
      ))}
    </div>
  );
}

export function Chip({
  active = false,
  children,
  className,
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & { active?: boolean }) {
  return (
    <button
      type="button"
      className={cx('chip', active && 'on', className)}
      aria-pressed={active}
      {...props}
    >
      {children}
    </button>
  );
}

export interface KpiItem {
  key?: string;
  label: ReactNode;
  value: ReactNode;
  /** 数字下方的补充信息（徽标、对比文案） */
  foot?: ReactNode;
}

/** 放进 <Panel flush> 内使用；列数 = items.length，窄屏自动两列 */
export function KpiStrip({ items }: { items: readonly KpiItem[] }) {
  return (
    <div
      className="kpi-strip"
      style={{ '--n': items.length } as CSSProperties}
    >
      {items.map((item, index) => (
        <div className="kpi-cell" key={item.key ?? index}>
          <span className="t-label">{item.label}</span>
          <span className="kpi-num">{item.value}</span>
          {item.foot ? <div className="kpi-foot">{item.foot}</div> : null}
        </div>
      ))}
    </div>
  );
}

export function StatusDot({
  tone = 'neutral',
  live = false,
}: {
  tone?: 'ok' | 'warn' | 'danger' | 'neutral';
  live?: boolean;
}) {
  return (
    <span
      className={cx('dot', tone !== 'neutral' && tone, live && 'live')}
      aria-hidden="true"
    />
  );
}

export function Kbd({ children }: { children: ReactNode }) {
  return <span className="kbd">{children}</span>;
}

/** 由任意字符串稳定映射到 1~8 号渐变封面 */
export function artIndexFor(key: string): number {
  let h = 0;
  for (let i = 0; i < key.length; i += 1) {
    h = (h * 31 + key.charCodeAt(i)) >>> 0;
  }
  return (h % 8) + 1;
}

/** 渐变封面占位：无真实海报时使用，.art-top 中可放类型/后缀徽标 */
export function ArtCover({
  code,
  seed,
  variant = 'poster',
  top,
  className,
}: {
  code?: string;
  /** 决定配色，缺省取 code */
  seed?: string;
  variant?: 'poster' | 'backdrop' | 'thumb';
  top?: ReactNode;
  className?: string;
}) {
  const n = artIndexFor(seed ?? code ?? '');
  return (
    <div className={cx('art', `art-${n}`, variant, className)}>
      {top ? <div className="art-top">{top}</div> : null}
      {code ? <span className="art-code">{code}</span> : null}
    </div>
  );
}

/* ==========================================================================
   布局原语与公共结构块（供工作台各页面复用，避免手写内联布局样式）
   ========================================================================== */

export type SpacingToken = '0' | '1' | '2' | '3' | '4' | '5' | '6';

export interface FilterBarProps extends HTMLAttributes<HTMLDivElement> {
  filters?: ReactNode;
  actions?: ReactNode;
  border?: 'none' | 'top' | 'bottom';
  ariaLabel?: string;
  children?: ReactNode;
}

/** 工具栏与筛选栏容器（对应 .toolbar） */
export function FilterBar({
  filters,
  actions,
  border = 'none',
  ariaLabel,
  className,
  children,
  ...rest
}: FilterBarProps) {
  return (
    <div
      role="toolbar"
      aria-label={ariaLabel}
      className={cx(
        'toolbar',
        border === 'top' && 'is-bordered-top',
        border === 'bottom' && 'is-bordered-bottom',
        className,
      )}
      {...rest}
    >
      {filters ? <div className="filters">{filters}</div> : null}
      {children}
      {actions ? <div className="page-actions">{actions}</div> : null}
    </div>
  );
}

export interface TableWrapProps extends HTMLAttributes<HTMLDivElement> {
  dimmed?: boolean;
  children: ReactNode;
}

/** 数据表格横向滚动包裹容器 */
export function TableWrap({
  dimmed = false,
  className,
  children,
  ...rest
}: TableWrapProps) {
  return (
    <div
      className={cx('u-table-scroll', dimmed && 'is-dimmed', className)}
      {...rest}
    >
      {children}
    </div>
  );
}

export interface InlineRowProps extends HTMLAttributes<HTMLDivElement> {
  gap?: SpacingToken;
  align?: 'center' | 'start' | 'end';
  justify?: 'start' | 'between' | 'end' | 'center';
  wrap?: boolean;
  children: ReactNode;
}

const alignClassMap = {
  center: 'u-items-center',
  start: 'u-items-start',
  end: 'u-items-end',
} as const;

const justifyClassMap = {
  start: '',
  between: 'u-between',
  end: 'u-justify-end',
  center: 'u-justify-center',
} as const;

/** 水平弹性行布局 */
export function InlineRow({
  gap = '2',
  align = 'center',
  justify = 'start',
  wrap = false,
  className,
  children,
  ...rest
}: InlineRowProps) {
  return (
    <div
      className={cx(
        'u-flex',
        `u-gap-${gap}`,
        alignClassMap[align],
        justifyClassMap[justify],
        wrap && 'u-wrap',
        className,
      )}
      {...rest}
    >
      {children}
    </div>
  );
}

export interface StackProps extends HTMLAttributes<HTMLDivElement> {
  gap?: SpacingToken;
  alignStart?: boolean;
  children: ReactNode;
}

/** 垂直网格堆叠容器 */
export function Stack({
  gap = '3',
  alignStart = false,
  className,
  children,
  ...rest
}: StackProps) {
  return (
    <div
      className={cx(
        'u-grid',
        'u-min-w-0',
        `u-gap-${gap}`,
        alignStart && 'u-content-start',
        className,
      )}
      {...rest}
    >
      {children}
    </div>
  );
}

export interface ClusterProps extends HTMLAttributes<HTMLDivElement> {
  gap?: SpacingToken;
  align?: 'center' | 'start' | 'end';
  children: ReactNode;
}

/** 自动换行胶囊 / 徽标 / 按钮簇 */
export function Cluster({
  gap = '2',
  align = 'center',
  className,
  children,
  ...rest
}: ClusterProps) {
  return (
    <div
      className={cx(
        'u-flex',
        'u-wrap',
        alignClassMap[align],
        `u-gap-${gap}`,
        className,
      )}
      {...rest}
    >
      {children}
    </div>
  );
}

export type CalloutTone = 'neutral' | 'info' | 'ok' | 'warn' | 'danger';

export interface CalloutProps extends Omit<HTMLAttributes<HTMLDivElement>, 'title'> {
  tone?: CalloutTone;
  icon?: ReactNode;
  title?: ReactNode;
  actions?: ReactNode;
  children?: ReactNode;
}

/** 语义提示块（遵循 DESIGN.md：无 border-left 彩条与卡片嵌套） */
export function Callout({
  tone = 'info',
  icon,
  title,
  actions,
  className,
  children,
  role = 'note',
  ...rest
}: CalloutProps) {
  return (
    <div
      role={role}
      className={cx(
        'kk-callout',
        tone !== 'neutral' && `kk-callout-${tone}`,
        className,
      )}
      {...rest}
    >
      <div className="kk-callout-main">
        {icon ? (
          <span className="kk-callout-icon" aria-hidden="true">
            {icon}
          </span>
        ) : null}
        <div className="kk-callout-body">
          {title ? <strong className="kk-callout-title">{title}</strong> : null}
          {children}
        </div>
      </div>
      {actions ? <div className="kk-callout-actions">{actions}</div> : null}
    </div>
  );
}

export interface ProgressBarProps {
  value: number;
  tone?: 'accent' | 'ok' | 'warn' | 'danger';
  minVisible?: boolean;
  ariaLabel?: string;
  className?: string;
}

/** 统一进度条（0~100） */
export function ProgressBar({
  value,
  tone = 'accent',
  minVisible = false,
  ariaLabel,
  className,
}: ProgressBarProps) {
  const clamped = Number.isFinite(value)
    ? Math.max(0, Math.min(100, Math.round(value)))
    : 0;
  const displayPct = minVisible && clamped < 2 ? 2 : clamped;
  return (
    <div
      className={cx('kk-progress', className)}
      role="progressbar"
      aria-label={ariaLabel}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={clamped}
    >
      <div
        className={cx('kk-progress-bar', tone !== 'accent' && `is-${tone}`)}
        style={{ width: `${displayPct}%` }}
      />
    </div>
  );
}

export interface SearchInputProps
  extends Omit<InputHTMLAttributes<HTMLInputElement>, 'onChange' | 'value' | 'size'> {
  value: string;
  onChange: (next: string) => void;
  onClear?: () => void;
  size?: 'sm' | 'md';
  clearLabel?: string;
  inputClassName?: string;
}

/** 带前置放大镜与一键清空按钮的紧凑搜索输入框 */
export function SearchInput({
  value,
  onChange,
  onClear,
  size = 'md',
  clearLabel = '清空搜索',
  className,
  inputClassName,
  type = 'text',
  ...rest
}: SearchInputProps) {
  return (
    <div className={cx('kk-search-field', className)}>
      <span className="kk-search-icon" aria-hidden="true">
        <Search size={14} />
      </span>
      <input
        type={type}
        className={cx(
          'input kk-search-input',
          size === 'sm' && 'is-sm',
          value && 'has-clear',
          inputClassName,
        )}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        {...rest}
      />
      {value ? (
        <button
          type="button"
          className="btn btn-ghost btn-icon btn-sm kk-search-clear"
          aria-label={clearLabel}
          onClick={() => {
            if (onClear) onClear();
            else onChange('');
          }}
        >
          <X size={13} aria-hidden="true" />
        </button>
      ) : null}
    </div>
  );
}

export interface FloatingSaveBarProps {
  open: boolean;
  label: ReactNode;
  ariaLabel?: string;
  className?: string;
  'data-testid'?: string;
  children: ReactNode;
}

/**
 * 悬浮在视口底部的未保存更改保存栏。
 * 通过 Portal 挂载到 document.body，避免受页面过渡动画 transform / backdrop-filter / overflow 影响，
 * 确保移动端与桌面端均始终固定悬浮在屏幕底部导航栏上方。
 */
export function FloatingSaveBar({
  open,
  label,
  ariaLabel = '未保存更改',
  className,
  'data-testid': dataTestId,
  children,
}: FloatingSaveBarProps) {
  if (!open) return null;
  const bar = (
    <div
      className={cx('kk-dirty-bar', className)}
      role="region"
      aria-label={ariaLabel}
      data-testid={dataTestId}
    >
      <span className="kk-dirty-bar-text">{label}</span>
      <div className="kk-dirty-bar-actions">{children}</div>
    </div>
  );
  if (typeof document === 'undefined' || !document.body) {
    return bar;
  }
  return createPortal(bar, document.body);
}
