import type {
  CSSProperties,
  InputHTMLAttributes,
  ReactNode,
  SelectHTMLAttributes,
  TextareaHTMLAttributes,
} from 'react';

/* 设置页共享小组件：全部基于 v3 设计系统类（.input / .switch / .set-row / .field-grid / .kv） */

const FULL: CSSProperties = { width: '100%' };

export function Divider() {
  return <div aria-hidden="true" style={{ borderTop: '1px solid var(--line-soft)' }} />;
}

/** 面板内的小节：标题行（左标题 + 右操作）+ 内容 */
export function Block({
  title,
  hint,
  actions,
  children,
}: {
  title?: ReactNode;
  hint?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="stack-sm">
      {title || actions ? (
        <div className="opt-row">
          <div style={{ display: 'grid', gap: '0.125rem', minWidth: 0 }}>
            {title ? <h3 className="t-item" style={{ margin: 0, fontWeight: 650 }}>{title}</h3> : null}
            {hint ? <span className="t-meta">{hint}</span> : null}
          </div>
          {actions ? <div className="row-act">{actions}</div> : null}
        </div>
      ) : null}
      {children}
    </div>
  );
}

/** label 上置 + 控件 */
export function Field({
  label,
  htmlFor,
  extra,
  hint,
  children,
}: {
  label: ReactNode;
  htmlFor?: string;
  extra?: ReactNode;
  hint?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div style={{ display: 'grid', gap: '0.25rem', minWidth: 0, alignContent: 'start' }}>
      <div className="opt-row" style={{ minHeight: '1.25rem' }}>
        {htmlFor ? (
          <label className="t-label" htmlFor={htmlFor}>{label}</label>
        ) : (
          <span className="t-label">{label}</span>
        )}
        {extra}
      </div>
      {children}
      {hint ? <span className="t-meta">{hint}</span> : null}
    </div>
  );
}

export function TextInput({
  mono = false,
  className = '',
  style,
  ...rest
}: InputHTMLAttributes<HTMLInputElement> & { mono?: boolean }) {
  return (
    <input
      {...rest}
      className={['input', mono ? 'mono' : '', className].filter(Boolean).join(' ')}
      style={{ ...FULL, ...style }}
    />
  );
}

export function TextArea({
  mono = false,
  className = '',
  ...rest
}: TextareaHTMLAttributes<HTMLTextAreaElement> & { mono?: boolean }) {
  return (
    <textarea
      {...rest}
      className={['input', mono ? 'mono' : '', className].filter(Boolean).join(' ')}
    />
  );
}

export function SelectInput({
  className = '',
  style,
  ...rest
}: SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <select
      {...rest}
      className={['input', className].filter(Boolean).join(' ')}
      style={{ ...FULL, ...style }}
    />
  );
}

/** 带单位后缀的数字输入 */
export function NumberUnit({
  id,
  value,
  unit,
  min = 1,
  max,
  onChange,
}: {
  id: string;
  value: number;
  unit: string;
  min?: number;
  max?: number;
  onChange: (next: number) => void;
}) {
  return (
    <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem' }}>
      <input
        id={id}
        type="number"
        min={min}
        max={max}
        value={value}
        className="input tnum"
        style={FULL}
        onChange={(e) => {
          const parsed = Number(e.target.value);
          onChange(Number.isFinite(parsed) ? Math.max(min, parsed) : min);
        }}
      />
      <span className="t-meta" style={{ flexShrink: 0 }}>{unit}</span>
    </div>
  );
}

export function Switch({
  checked,
  onChange,
  ariaLabel,
  disabled,
}: {
  checked: boolean;
  onChange: (next: boolean) => void;
  ariaLabel: string;
  disabled?: boolean;
}) {
  return (
    <button
      type="button"
      role="switch"
      className="switch"
      aria-checked={checked}
      aria-label={ariaLabel}
      disabled={disabled}
      onClick={() => onChange(!checked)}
    >
      <i />
    </button>
  );
}

/** 开关行：左标题 + 说明，右开关 */
export function SwitchRow({
  title,
  desc,
  checked,
  onChange,
  ariaLabel,
}: {
  title: ReactNode;
  desc?: ReactNode;
  checked: boolean;
  onChange: (next: boolean) => void;
  ariaLabel?: string;
}) {
  return (
    <div className="set-row">
      <div style={{ minWidth: 0 }}>
        <div className="t-item">{title}</div>
        {desc ? <div className="t-meta">{desc}</div> : null}
      </div>
      <Switch
        checked={checked}
        onChange={onChange}
        ariaLabel={ariaLabel ?? (typeof title === 'string' ? title : '开关')}
      />
    </div>
  );
}

/** 开关行组：行与行之间由 .set-row 自带分隔线 */
export function SwitchGroup({ children }: { children: ReactNode }) {
  return <div>{children}</div>;
}

/** 测试结果提示块 */
export function ResultNote({
  tone,
  title,
  children,
}: {
  tone: 'ok' | 'warn' | 'danger';
  title: ReactNode;
  children?: ReactNode;
}) {
  const color = `var(--${tone})`;
  return (
    <div
      className="kv"
      role="status"
      style={{ background: `var(--${tone}-soft)`, color }}
    >
      <strong style={{ fontSize: '0.8125rem' }}>{title}</strong>
      {children}
    </div>
  );
}
