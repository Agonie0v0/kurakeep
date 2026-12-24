import { useEffect, useRef, useState } from 'react';
import { Search } from 'lucide-react';
import { settingsDestinations } from '../../lib/settings-navigation';

type Destination = (typeof settingsDestinations)[number];
const groups = [...new Set(settingsDestinations.map(item => item.group))];

interface Props {
  activeItem: Destination;
  indicators: Record<string, boolean>;
  onSelect: (tab: Destination['tab'], sub?: Destination['sub']) => void;
}

export function SettingsNavigation({ activeItem, indicators, onSelect }: Props) {
  const [query, setQuery] = useState('');
  const listRef = useRef<HTMLDivElement>(null);
  const currentRef = useRef<HTMLButtonElement>(null);
  const terms = query.trim().toLowerCase().split(/\s+/);
  const results = settingsDestinations.filter(item => {
    const text = [item.group, item.label, item.keywords].join(' ').toLowerCase();
    return terms.every(term => text.includes(term));
  });

  // A deep link or browser history change can also switch the active section.
  useEffect(() => setQuery(''), [activeItem]);
  useEffect(() => {
    const list = listRef.current;
    if (!list) return;
    if (query || !currentRef.current) {
      list.scrollTop = 0;
      return;
    }
    const bounds = list.getBoundingClientRect();
    const rect = currentRef.current.getBoundingClientRect();
    if (rect.bottom > bounds.bottom) list.scrollTop += rect.bottom - bounds.bottom;
    if (rect.top < bounds.top) list.scrollTop -= bounds.top - rect.top;
  }, [activeItem, query]);

  const select = (item: Destination) => {
    setQuery('');
    onSelect(item.tab, item.sub);
  };

  return (
    <>
      <nav className="settings-anchor-nav" aria-label="系统设置分类" data-testid="settings-category-rail">
        <label className="settings-filter">
          <Search size={15} aria-hidden="true" />
          <input
            type="search"
            aria-label="筛选设置项"
            placeholder="搜索设置项"
            value={query}
            onChange={event => setQuery(event.target.value)}
            onKeyDown={event => {
              if (event.nativeEvent.isComposing) return;
              if (event.key === 'Escape') setQuery('');
              if (event.key === 'Enter' && query.trim() && results[0]) select(results[0]);
            }}
          />
        </label>
        <div className="settings-destinations" ref={listRef}>
          {results.length === 0 && <p role="status">没有匹配的设置项</p>}
          {results.map((item, index) => {
            const Icon = item.icon;
            const active = activeItem === item;
            return (
              <div key={item.key}>
                {item.group !== results[index - 1]?.group && (
                  <div className="settings-group-name">{item.group}</div>
                )}
                <button
                  ref={active ? currentRef : null}
                  type="button"
                  id={`settings-tab-${item.key}`}
                  className="settings-anchor-btn"
                  aria-current={active ? 'page' : undefined}
                  data-testid={`settings-rail-${item.key}`}
                  onClick={() => select(item)}
                >
                  <Icon size={15} className="settings-anchor-icon" aria-hidden="true" />
                  <span className="settings-anchor-text">{item.label}</span>
                  {indicators[item.key] && (
                    <span
                      className={`settings-anchor-dot${item.key === 'account' ? ' is-danger' : ''}`}
                      aria-hidden="true"
                    />
                  )}
                </button>
              </div>
            );
          })}
        </div>
      </nav>

      <select
        className="settings-mobile-picker"
        aria-label="选择设置项"
        value={activeItem.key}
        onChange={event => {
          const item = settingsDestinations.find(entry => entry.key === event.target.value);
          if (item) select(item);
        }}
      >
        {groups.map(group => (
          <optgroup label={group} key={group}>
            {settingsDestinations.filter(item => item.group === group).map(item => (
              <option key={item.key} value={item.key}>{item.label}{indicators[item.key] ? ' •' : ''}</option>
            ))}
          </optgroup>
        ))}
      </select>
    </>
  );
}
