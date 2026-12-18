import { useState } from 'react';
import { GripVertical, Plus, X } from 'lucide-react';
import { Badge, Button } from '../../components/ui';
import { usePointerReorder } from '../../hooks/usePointerReorder';

export const DEFAULT_PROVIDERS: readonly string[] = [
  'FANZA',
  'JAVDB',
  'JAVBUS',
  'AVBASE',
  'FC2',
  'MGS',
  '1PONDO',
  'CARIBBEANCOM',
  'HEYZO',
  'TPDB',
  'STASHDB',
  'LOCAL_NFO',
];

const EXTRA_PRESET_PROVIDERS: readonly string[] = [
  'DMM',
];

const ALL_PRESETS: readonly string[] = Array.from(
  new Set([...DEFAULT_PROVIDERS, ...EXTRA_PRESET_PROVIDERS]),
);

export interface ProviderPriorityListProps {
  providers: string[];
  onChange: (next: string[]) => void;
  extraPresets?: readonly string[];
  enabledMap?: Record<string, boolean>;
}

export function ProviderPriorityList({
  providers,
  onChange,
  extraPresets = [],
  enabledMap,
}: ProviderPriorityListProps) {
  const [newProviderInput, setNewProviderInput] = useState('');

  const { listRef, draggingKey, startDrag, moveByDelta } = usePointerReorder({
    items: providers,
    getKey: (p) => p,
    onChange,
    axis: 'grid',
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

  const quickAddChips = Array.from(new Set([...ALL_PRESETS, ...extraPresets])).filter(
    (p) => !providers.includes(p),
  );

  return (
    <div className="stack-sm u-w-full">
      <ol
        ref={listRef}
        className={`provider-grid${draggingKey ? ' is-reordering' : ''}`}
        data-testid="provider-priority-list"
      >
        {providers.map((provider, idx) => (
          <li
            key={provider}
            data-reorder-key={provider}
            data-provider-item={provider}
            tabIndex={0}
            className={`provider-card${draggingKey === provider ? ' is-dragging' : ''}`}
            onPointerDown={(e) => startDrag(provider, e)}
            onKeyDown={(e) => {
              if (e.target !== e.currentTarget) return;
              if (e.key === 'ArrowLeft' || e.key === 'ArrowUp') {
                e.preventDefault();
                moveByDelta(provider, -1);
              } else if (e.key === 'ArrowRight' || e.key === 'ArrowDown') {
                e.preventDefault();
                moveByDelta(provider, 1);
              }
            }}
          >
            <GripVertical
              size={14}
              className="sortable-grip"
              aria-hidden="true"
            />
            <span
              className={`provider-rank-badge tabular-nums${
                idx === 0
                  ? ' is-top1'
                  : idx === 1
                    ? ' is-top2'
                    : idx === 2
                      ? ' is-top3'
                      : ''
              }`}
            >
              {String(idx + 1).padStart(2, '0')}
            </span>
            <span className="provider-card-name kk-mono kk-truncate">
              {provider}
            </span>
            {enabledMap && Object.prototype.hasOwnProperty.call(enabledMap, provider.toUpperCase()) ? (
              <Badge variant={enabledMap[provider.toUpperCase()] ? 'ok' : 'neutral'}>
                {enabledMap[provider.toUpperCase()] ? '已启用' : '停用'}
              </Badge>
            ) : null}
            <button
              type="button"
              className="provider-card-remove"
              aria-label={`移除 ${provider}`}
              onPointerDown={(e) => e.stopPropagation()}
              onClick={() => handleRemove(provider)}
            >
              <X size={13} aria-hidden="true" />
            </button>
          </li>
        ))}
      </ol>

      {providers.length === 0 ? (
        <span className="t-meta">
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
          className="input mono"
        />
        <Button size="sm" variant="secondary" onClick={handleAddCustom}>
          <Plus size={14} aria-hidden="true" />
          添加
        </Button>
      </div>
    </div>
  );
}
