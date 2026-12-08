import { useState } from 'react';
import { GripVertical, Plus, X } from 'lucide-react';
import { Button } from '../../components/ui';
import { usePointerReorder } from '../../hooks/usePointerReorder';

export const DEFAULT_PROVIDERS: readonly string[] = [
  'FANZA',
  'AVBASE',
  'JAVBUS',
  'JAV321',
  'MGS',
  'DUGA',
  'FC2',
  'HEYZO',
  '1PONDO',
  'CARIBBEANCOM',
];

const EXTRA_PRESET_PROVIDERS: readonly string[] = [
  'DMM',
  'PACOPACOMAMA',
  'TOKYO-HOT',
  'GETCHU',
];

const ALL_PRESETS: readonly string[] = Array.from(
  new Set([...DEFAULT_PROVIDERS, ...EXTRA_PRESET_PROVIDERS]),
);

export interface ProviderPriorityListProps {
  providers: string[];
  onChange: (next: string[]) => void;
}

export function ProviderPriorityList({
  providers,
  onChange,
}: ProviderPriorityListProps) {
  const [newProviderInput, setNewProviderInput] = useState('');

  const { listRef, draggingKey, startDrag, moveByDelta } = usePointerReorder({
    items: providers,
    getKey: (p) => p,
    onChange,
    axis: 'y',
  });

  const addProvider = (raw: string) => {
    const val = raw.trim().toUpperCase();
    if (!val || providers.includes(val)) return;
    onChange([...providers, val]);
  };

  const handleAddCustom = () => {
    addProvider(newProviderInput);
    setNewProviderInput('');
  };

  const handleRemove = (name: string) => {
    onChange(providers.filter((p) => p !== name));
  };

  const quickAddChips = ALL_PRESETS.filter((p) => !providers.includes(p));

  return (
    <div className="kk-stack" style={{ gap: 10, width: '100%' }}>
      <ol
        ref={listRef}
        className={`sortable-list${draggingKey ? ' is-reordering' : ''}`}
        data-testid="provider-priority-list"
      >
        {providers.map((provider, idx) => (
          <li
            key={provider}
            data-reorder-key={provider}
            data-provider-item={provider}
            tabIndex={0}
            className={`sortable-item${draggingKey === provider ? ' is-dragging' : ''}`}
            onPointerDown={(e) => startDrag(provider, e)}
            onKeyDown={(e) => {
              if (e.target !== e.currentTarget) return;
              if (e.key === 'ArrowUp') {
                e.preventDefault();
                moveByDelta(provider, -1);
              } else if (e.key === 'ArrowDown') {
                e.preventDefault();
                moveByDelta(provider, 1);
              }
            }}
          >
            <span className="sortable-grip" aria-hidden="true">
              <GripVertical size={15} />
            </span>
            <span className="sortable-rank tabular-nums">
              {String(idx + 1).padStart(2, '0')}
            </span>
            <span className="sortable-name kk-mono">{provider}</span>
            <button
              type="button"
              className="sortable-remove"
              aria-label={`移除 ${provider}`}
              onPointerDown={(e) => e.stopPropagation()}
              onClick={() => handleRemove(provider)}
            >
              <X size={14} aria-hidden="true" />
            </button>
          </li>
        ))}
      </ol>

      {providers.length === 0 ? (
        <span className="muted" style={{ fontSize: 12 }}>
          暂无数据源，可从下方添加或恢复默认
        </span>
      ) : null}

      {quickAddChips.length > 0 ? (
        <div className="sortable-presets" aria-label="快捷添加数据源">
          {quickAddChips.map((preset) => (
            <button
              key={preset}
              type="button"
              className="sortable-preset-chip kk-mono"
              onClick={() => addProvider(preset)}
            >
              <Plus size={12} aria-hidden="true" />
              {preset}
            </button>
          ))}
        </div>
      ) : null}

      <div className="sortable-add-row">
        <input
          type="text"
          value={newProviderInput}
          onChange={(e) => setNewProviderInput(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              handleAddCustom();
            }
          }}
          placeholder="自定义数据源，如 DMM"
          className="kk-input kk-mono"
        />
        <Button size="sm" variant="secondary" onClick={handleAddCustom}>
          <Plus size={14} aria-hidden="true" />
          添加
        </Button>
      </div>
    </div>
  );
}
