import {
  useEffect,
  useRef,
  useState,
  type InputHTMLAttributes,
  type ReactNode,
  type SelectHTMLAttributes,
  type TextareaHTMLAttributes,
} from 'react';
import { Badge, Callout, InlineRow, Stack } from '../../components/ui';

export const CLEAR_SECRET_SENTINEL = '__CLEAR__';

export function SecretStatusExtra({
  isSet,
  masked,
  inputValue,
  onStageClear,
  onUndoClear,
  showUnset = false,
}: {
  isSet: boolean;
  masked?: string;
  inputValue: string;
  onStageClear: () => void;
  onUndoClear: () => void;
  showUnset?: boolean;
}) {
  const isClearStaged = inputValue.trim() === CLEAR_SECRET_SENTINEL;
  if (isSet && isClearStaged) {
    return (
      <InlineRow gap="2">
        <Badge variant="warn">保存后将清空</Badge>
        <button type="button" className="text-button" onClick={onUndoClear}>
          撤销
        </button>
      </InlineRow>
    );
  }
  if (isSet) {
    return (
      <InlineRow gap="2">
        <Badge variant="ok">
          已配置{masked ? ` ${masked}` : ''}
        </Badge>
        <button type="button" className="text-button" onClick={onStageClear}>
          清空
        </button>
      </InlineRow>
    );
  }
  if (showUnset) {
    return <Badge variant="neutral">未配置</Badge>;
  }
  return null;
}

/* 设置页共享小组件：全部基于 v3 设计系统类（.input / .switch / .set-row / .field-grid / .kv） */

export function Divider() {
  return <div aria-hidden="true" className="u-divider" />;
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
          <Stack gap="1">
            {title ? <h3 className="t-item u-m-0 u-fw-semibold">{title}</h3> : null}
            {hint ? <span className="t-meta">{hint}</span> : null}
          </Stack>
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
    <Stack gap="1" alignStart>
      <div className="opt-row">
        {htmlFor ? (
          <label className="t-label" htmlFor={htmlFor}>{label}</label>
        ) : (
          <span className="t-label">{label}</span>
        )}
        {extra}
      </div>
      {children}
      {hint ? <span className="t-meta">{hint}</span> : null}
    </Stack>
  );
}

export function TextInput({
  mono = false,
  className = '',
  ...rest
}: InputHTMLAttributes<HTMLInputElement> & { mono?: boolean }) {
  return (
    <input
      {...rest}
      className={['input', mono ? 'mono' : '', 'u-w-full', className].filter(Boolean).join(' ')}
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
  ...rest
}: SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <select
      {...rest}
      className={['input', 'u-w-full', className].filter(Boolean).join(' ')}
    />
  );
}

/** 带单位后缀的数字输入（支持输入/退格过程中暂留空串或中间值，失焦时钳制回退） */
export function NumberUnit({
  id,
  value,
  unit,
  min = 1,
  max,
  fallback,
  onChange,
}: {
  id: string;
  value: number;
  unit: string;
  min?: number;
  max?: number;
  fallback?: number;
  onChange: (next: number) => void;
}) {
  const [raw, setRaw] = useState<string>(() => String(value));
  const focusedRef = useRef(false);

  useEffect(() => {
    if (!focusedRef.current) {
      setRaw(String(value));
    }
  }, [value]);

  const clampVal = (num: number): number => {
    let next = num;
    if (min !== undefined) next = Math.max(min, next);
    if (max !== undefined) next = Math.min(max, next);
    return next;
  };

  return (
    <InlineRow gap="2">
      <input
        id={id}
        type="number"
        min={min}
        max={max}
        value={raw}
        className="input tnum u-w-full"
        onFocus={() => {
          focusedRef.current = true;
        }}
        onChange={(e) => {
          const text = e.target.value;
          setRaw(text);
          const trimmed = text.trim();
          if (trimmed === '' || trimmed === '-') return;
          const parsed = Number(trimmed);
          if (!Number.isFinite(parsed)) return;
          const inMin = min === undefined || parsed >= min;
          const inMax = max === undefined || parsed <= max;
          if (inMin && inMax) {
            onChange(parsed);
          }
        }}
        onBlur={() => {
          focusedRef.current = false;
          const trimmed = raw.trim();
          const parsed = trimmed === '' ? Number.NaN : Number(trimmed);
          const defaultVal = fallback ?? min ?? 0;
          const finalVal = Number.isFinite(parsed)
            ? clampVal(parsed)
            : clampVal(defaultVal);
          setRaw(String(finalVal));
          if (finalVal !== value) {
            onChange(finalVal);
          }
        }}
      />
      <span className="t-meta u-shrink-0">{unit}</span>
    </InlineRow>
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
      <div className="u-min-w-0">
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
  return (
    <Callout tone={tone} title={title} role="status">
      {children}
    </Callout>
  );
}
