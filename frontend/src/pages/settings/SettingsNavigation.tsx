import { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { Check, ChevronDown, X } from 'lucide-react';
import { settingsDestinations } from '../../lib/settings-navigation';

type Destination = (typeof settingsDestinations)[number];
const groups = [...new Set(settingsDestinations.map((item) => item.group))];

interface Props {
  activeItem: Destination;
  indicators: Record<string, boolean>;
  onSelect: (tab: Destination['tab'], sub?: Destination['sub']) => void;
}

export function SettingsNavigation({ activeItem, indicators, onSelect }: Props) {
  const [sheetOpen, setSheetOpen] = useState(false);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const sheetRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!sheetOpen) return;
    sheetRef.current?.focus({ preventScroll: true });
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        setSheetOpen(false);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
      triggerRef.current?.focus({ preventScroll: true });
    };
  }, [sheetOpen]);

  const ActiveIcon = activeItem.icon;
  const hasDangerIndicator = Boolean(indicators.account);
  const hasAnyIndicator =
    Boolean(indicators[activeItem.key]) ||
    Object.values(indicators).some(Boolean);

  return (
    <>
      <nav
        className="settings-anchor-nav"
        aria-label="系统设置分类"
        data-testid="settings-category-rail"
      >
        <div className="settings-destinations">
          {settingsDestinations.map((item, index) => {
            const Icon = item.icon;
            const active = activeItem.key === item.key;
            const showGroup = item.group !== settingsDestinations[index - 1]?.group;
            return (
              <div key={item.key}>
                {showGroup ? (
                  <div className="settings-group-name">{item.group}</div>
                ) : null}
                <button
                  type="button"
                  id={`settings-tab-${item.key}`}
                  className="settings-anchor-btn"
                  aria-current={active ? 'page' : undefined}
                  data-testid={`settings-rail-${item.key}`}
                  onClick={() => onSelect(item.tab, item.sub)}
                >
                  <Icon
                    size={15}
                    className="settings-anchor-icon"
                    aria-hidden="true"
                  />
                  <span className="settings-anchor-text">{item.label}</span>
                  {indicators[item.key] ? (
                    <span
                      className={`settings-anchor-dot${
                        item.key === 'account' ? ' is-danger' : ''
                      }`}
                      aria-hidden="true"
                    />
                  ) : null}
                </button>
              </div>
            );
          })}
        </div>
      </nav>

      <button
        ref={triggerRef}
        type="button"
        className="settings-mobile-trigger"
        aria-label="切换设置分类"
        aria-haspopup="dialog"
        aria-expanded={sheetOpen}
        data-testid="settings-mobile-trigger"
        onClick={() => setSheetOpen(true)}
      >
        <span className="settings-mobile-trigger-icon" aria-hidden="true">
          <ActiveIcon size={16} />
        </span>
        <span className="settings-mobile-trigger-copy">
          <span className="settings-mobile-trigger-group">{activeItem.group}</span>
          <span className="settings-mobile-trigger-label">{activeItem.label}</span>
        </span>
        <span className="settings-mobile-trigger-right">
          {hasAnyIndicator ? (
            <span
              className={`settings-anchor-dot${
                hasDangerIndicator ? ' is-danger' : ''
              }`}
              aria-hidden="true"
            />
          ) : null}
          <ChevronDown
            size={16}
            className="settings-mobile-trigger-chevron"
            aria-hidden="true"
          />
        </span>
      </button>

      {sheetOpen
        ? createPortal(
            <div
              className="settings-sheet-backdrop"
              role="presentation"
              onClick={() => setSheetOpen(false)}
            >
              <div
                ref={sheetRef}
                className="settings-sheet"
                role="dialog"
                aria-modal="true"
                aria-label="切换设置分类"
                tabIndex={-1}
                data-testid="settings-mobile-sheet"
                onClick={(event) => event.stopPropagation()}
              >
                <div className="settings-sheet-handle" aria-hidden="true" />
                <div className="settings-sheet-head">
                  <h2 className="settings-sheet-title">切换设置分类</h2>
                  <button
                    type="button"
                    className="icon-button settings-sheet-close"
                    aria-label="关闭"
                    onClick={() => setSheetOpen(false)}
                  >
                    <X size={18} aria-hidden="true" />
                  </button>
                </div>
                <div className="settings-sheet-body">
                  {groups.map((group) => (
                    <div className="settings-sheet-group" key={group}>
                      <div className="settings-sheet-group-name">{group}</div>
                      <div className="settings-sheet-list">
                        {settingsDestinations
                          .filter((item) => item.group === group)
                          .map((item) => {
                            const Icon = item.icon;
                            const active = activeItem.key === item.key;
                            return (
                              <button
                                key={item.key}
                                type="button"
                                className={`settings-sheet-item${
                                  active ? ' is-active' : ''
                                }`}
                                aria-current={active ? 'page' : undefined}
                                data-testid={`settings-sheet-item-${item.key}`}
                                onClick={() => {
                                  onSelect(item.tab, item.sub);
                                  setSheetOpen(false);
                                }}
                              >
                                <span
                                  className="settings-sheet-item-icon"
                                  aria-hidden="true"
                                >
                                  <Icon size={16} />
                                </span>
                                <span className="settings-sheet-item-label">
                                  {item.label}
                                </span>
                                {indicators[item.key] ? (
                                  <span
                                    className={`settings-anchor-dot${
                                      item.key === 'account' ? ' is-danger' : ''
                                    }`}
                                    aria-hidden="true"
                                  />
                                ) : null}
                                {active ? (
                                  <Check
                                    size={16}
                                    className="settings-sheet-item-check"
                                    aria-hidden="true"
                                  />
                                ) : null}
                              </button>
                            );
                          })}
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            </div>,
            document.body,
          )
        : null}
    </>
  );
}
