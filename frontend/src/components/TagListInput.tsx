import {
  useEffect,
  useRef,
  useState,
  type InputHTMLAttributes,
  type KeyboardEvent,
  type TextareaHTMLAttributes,
} from 'react';

export interface TagListInputProps
  extends Omit<InputHTMLAttributes<HTMLInputElement>, 'value' | 'onChange'> {
  value?: string[];
  onChange: (next: string[]) => void;
  mono?: boolean;
  uppercase?: boolean;
  multiline?: boolean;
  rows?: number;
  separator?: RegExp;
  transform?: (token: string) => string;
}

const DEFAULT_SEPARATOR = /[,，\r\n]+/;

function parseTokens(
  raw: string,
  separator: RegExp,
  uppercase: boolean,
  transform?: (token: string) => string,
): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(separator)) {
    let token = part.trim();
    if (!token) continue;
    if (uppercase) token = token.toUpperCase();
    if (transform) token = transform(token).trim();
    if (!token || seen.has(token)) continue;
    seen.add(token);
    out.push(token);
  }
  return out;
}

export function TagListInput({
  value,
  onChange,
  mono = false,
  uppercase = false,
  multiline = false,
  rows = 2,
  separator = DEFAULT_SEPARATOR,
  transform,
  className = '',
  onFocus,
  onBlur,
  onKeyDown,
  ...rest
}: TagListInputProps) {
  const list = value ?? [];
  const valueKey = JSON.stringify(list);
  const [rawText, setRawText] = useState<string>(() => list.join(', '));
  const focusedRef = useRef(false);
  const lastExternalKeyRef = useRef(valueKey);
  const lastEmittedKeyRef = useRef<string | null>(null);

  useEffect(() => {
    if (valueKey !== lastExternalKeyRef.current) {
      lastExternalKeyRef.current = valueKey;
      if (!focusedRef.current || valueKey !== lastEmittedKeyRef.current) {
        setRawText((value ?? []).join(', '));
      }
    }
  }, [valueKey, value]);

  const emitLive = (raw: string) => {
    setRawText(raw);
    const next = parseTokens(raw, separator, uppercase, transform);
    const nextKey = JSON.stringify(next);
    if (nextKey !== valueKey) {
      lastEmittedKeyRef.current = nextKey;
      onChange(next);
    }
  };

  const commit = (draft: string) => {
    const next = parseTokens(draft, separator, uppercase, transform);
    const nextKey = JSON.stringify(next);
    setRawText(next.join(', '));
    if (nextKey !== valueKey) {
      lastEmittedKeyRef.current = nextKey;
      onChange(next);
    }
  };

  const mergedClassName = ['input', mono ? 'mono' : '', 'u-w-full', className]
    .filter(Boolean)
    .join(' ');

  if (multiline) {
    const textareaRest = rest as Omit<
      TextareaHTMLAttributes<HTMLTextAreaElement>,
      'value' | 'onChange' | 'onFocus' | 'onBlur' | 'onKeyDown'
    >;
    return (
      <textarea
        {...textareaRest}
        rows={rows}
        className={mergedClassName}
        value={rawText}
        onFocus={(e) => {
          focusedRef.current = true;
          onFocus?.(e as unknown as Parameters<NonNullable<typeof onFocus>>[0]);
        }}
        onChange={(e) => {
          emitLive(e.target.value);
        }}
        onBlur={(e) => {
          focusedRef.current = false;
          commit(e.target.value);
          onBlur?.(e as unknown as Parameters<NonNullable<typeof onBlur>>[0]);
        }}
        onKeyDown={(e) => {
          if (
            e.key === 'Enter' &&
            (e.ctrlKey || e.metaKey) &&
            !e.nativeEvent.isComposing
          ) {
            e.preventDefault();
            commit(rawText);
          }
          onKeyDown?.(e as unknown as KeyboardEvent<HTMLInputElement>);
        }}
      />
    );
  }

  return (
    <input
      {...rest}
      type={rest.type ?? 'text'}
      className={mergedClassName}
      value={rawText}
      onFocus={(e) => {
        focusedRef.current = true;
        onFocus?.(e);
      }}
      onChange={(e) => {
        emitLive(e.target.value);
      }}
      onBlur={(e) => {
        focusedRef.current = false;
        commit(e.target.value);
        onBlur?.(e);
      }}
      onKeyDown={(e) => {
        if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
          e.preventDefault();
          commit(rawText);
        }
        onKeyDown?.(e);
      }}
    />
  );
}
