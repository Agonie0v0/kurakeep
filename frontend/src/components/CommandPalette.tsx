import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
} from 'react';
import { createPortal } from 'react-dom';
import { Search } from 'lucide-react';

export interface CommandItem {
  id: string;
  /** 分组标签，显示为右侧徽标：跳转 / 影片 / 操作 … */
  group: string;
  title: string;
  subtitle?: string;
  keywords?: string;
  /** 右侧补充提示（如快捷键、状态） */
  hint?: string;
  run: () => void;
}

export interface CommandPaletteProps {
  open: boolean;
  onClose: () => void;
  /** 当面板关闭时按下 Ctrl+K / ⌘K 的回调（用于打开）；缺省则只处理关闭 */
  onOpen?: () => void;
  onLibrarySearch?: (query: string) => void;
  items: readonly CommandItem[];
  placeholder?: string;
}

const MAX_RESULTS = 50;

/** 子序列匹配得分：连续命中加分，未命中返回 -1 */
function subsequenceScore(text: string, token: string): number {
  let ti = 0;
  let score = 0;
  let streak = 0;
  for (let i = 0; i < text.length && ti < token.length; i += 1) {
    if (text[i] === token[ti]) {
      ti += 1;
      streak += 1;
      score += streak;
    } else {
      streak = 0;
    }
  }
  return ti === token.length ? score : -1;
}

function scoreItem(item: CommandItem, tokens: string[]): number {
  const title = item.title.toLowerCase();
  const rest = `${item.keywords ?? ''} ${item.subtitle ?? ''} ${item.group} ${item.hint ?? ''}`.toLowerCase();
  let total = 0;
  for (const token of tokens) {
    const inTitle = title.indexOf(token);
    if (inTitle >= 0) {
      total += 1000 - inTitle + (inTitle === 0 ? 200 : 0);
      continue;
    }
    if (rest.includes(token)) {
      total += 500;
      continue;
    }
    const fuzzy = subsequenceScore(title, token);
    if (fuzzy >= 0) {
      total += 100 + fuzzy;
      continue;
    }
    return -1;
  }
  return total;
}

/** 模糊过滤：空查询保持原顺序；多关键词需同时命中 */
export function filterCommandItems(
  items: readonly CommandItem[],
  query: string,
): CommandItem[] {
  const tokens = query.toLowerCase().split(/\s+/).filter(Boolean);
  if (tokens.length === 0) return items.slice(0, MAX_RESULTS);
  return items
    .map((item, index) => ({ item, index, score: scoreItem(item, tokens) }))
    .filter((entry) => entry.score >= 0)
    .sort((a, b) => b.score - a.score || a.index - b.index)
    .slice(0, MAX_RESULTS)
    .map((entry) => entry.item);
}

export function CommandPalette({
  open,
  onClose,
  onOpen,
  onLibrarySearch,
  items,
  placeholder = '输入页面、番号（SSIS-816）、演员或操作',
}: CommandPaletteProps) {
  const [query, setQuery] = useState('');
  const [cursor, setCursor] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const prevFocus = useRef<HTMLElement | null>(null);

  const results = useMemo(() => {
    if (!open) return [];
    const matches = filterCommandItems(items, query);
    const text = query.trim();
    if (text && onLibrarySearch) {
      matches.splice(3, 0, {
        id: 'library-search',
        group: '媒体库',
        title: `在全部入库影片中搜索「${text}」`,
        run: () => onLibrarySearch(text),
      });
    }
    return matches;
  }, [items, query, open, onLibrarySearch]);

  // Ctrl+K / ⌘K 全局开关
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault();
        if (open) onClose();
        else onOpen?.();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [open, onClose, onOpen]);

  // 打开时重置并聚焦；关闭时归还焦点
  useEffect(() => {
    if (!open) return;
    prevFocus.current = document.activeElement as HTMLElement | null;
    setQuery('');
    setCursor(0);
    const timer = window.setTimeout(() => inputRef.current?.focus(), 20);
    return () => {
      window.clearTimeout(timer);
      const el = prevFocus.current;
      if (el && el.isConnected) el.focus({ preventScroll: true });
    };
  }, [open]);

  // Esc 关闭
  useEffect(() => {
    if (!open) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [open, onClose]);

  // 结果变化时把光标限制在范围内；选中项滚入视野
  useEffect(() => {
    setCursor((prev) => Math.min(prev, Math.max(0, results.length - 1)));
  }, [results.length]);

  useEffect(() => {
    const el = listRef.current?.querySelector<HTMLElement>('[data-on="true"]');
    el?.scrollIntoView({ block: 'nearest' });
  }, [cursor, results]);

  const execute = useCallback(
    (item: CommandItem | undefined) => {
      if (!item) return;
      onClose();
      item.run();
    },
    [onClose],
  );

  const onInputKeyDown = (event: ReactKeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing) return;
    if (event.key === 'Tab') {
      event.preventDefault();
    } else if (event.key === 'ArrowDown') {
      event.preventDefault();
      setCursor((prev) => Math.min(prev + 1, results.length - 1));
    } else if (event.key === 'ArrowUp') {
      event.preventDefault();
      setCursor((prev) => Math.max(prev - 1, 0));
    } else if (event.key === 'Enter') {
      event.preventDefault();
      execute(results[cursor]);
    }
  };

  if (!open) return null;

  return createPortal(
    <div
      className="overlay cmdk-wrap"
      onMouseDown={(event) => {
        if (event.target === event.currentTarget) onClose();
      }}
    >
      <div className="cmdk" role="dialog" aria-modal="true" aria-label="命令面板">
        <div className="cmdk-in">
          <Search size={16} aria-hidden="true" />
          <input
            ref={inputRef}
            type="search"
            value={query}
            placeholder={placeholder}
            aria-label="搜索影片、番号或命令"
            role="combobox"
            aria-expanded={open}
            aria-controls="command-results"
            aria-activedescendant={results[cursor] ? `command-result-${cursor}` : undefined}
            autoComplete="off"
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            enterKeyHint="search"
            onChange={(event) => {
              setQuery(event.target.value);
              setCursor(0);
            }}
            onKeyDown={onInputKeyDown}
          />
          <span className="kbd">ESC</span>
        </div>
        <div className="cmdk-list" id="command-results" ref={listRef} role="listbox">
          {results.length > 0 ? (
            results.map((item, index) => (
              <button
                key={item.id}
                id={`command-result-${index}`}
                tabIndex={-1}
                type="button"
                role="option"
                aria-selected={index === cursor}
                data-on={index === cursor}
                className={`cmdk-item${index === cursor ? ' on' : ''}`}
                onMouseMove={() => setCursor(index)}
                onClick={() => execute(item)}
              >
                <span className="cmdk-main">
                  <span className="t-item trunc">{item.title}</span>
                  {item.subtitle ? (
                    <span className="t-meta trunc">{item.subtitle}</span>
                  ) : null}
                </span>
                <span className="row-act">
                  {item.hint ? <span className="t-meta">{item.hint}</span> : null}
                  <span className="badge">{item.group}</span>
                </span>
              </button>
            ))
          ) : (
            <div className="cmdk-empty">没有匹配项</div>
          )}
        </div>
        <div className="cmdk-foot" aria-hidden="true">
          <span>↑↓ 选择</span>
          <span>Enter 执行</span>
          <span>Esc 关闭</span>
        </div>
      </div>
    </div>,
    document.body,
  );
}
