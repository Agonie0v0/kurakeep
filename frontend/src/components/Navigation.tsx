import {
  useCallback,
  useEffect,
  useRef,
  useState,
} from 'react';
import {
  FlaskConical,
  GripVertical,
  History,
  Inbox,
  LayoutDashboard,
  RotateCcw,
  ScrollText,
  Settings,
  X,
} from 'lucide-react';
import { usePointerReorder } from '../hooks/usePointerReorder';
import { createSpring, type LiquidSpring } from '../lib/liquid-spring';
import { isLiquidGlassPreset } from '../lib/theme-presets';
import type { NavPage } from '../types/api';

const NAV_STORAGE_KEY = 'kurakeep-navigation';

const NAV_ITEMS = [
  ['inbox', '待整理', Inbox],
  ['overview', '总览', LayoutDashboard],
  ['history', '历史', History],
  ['sandbox', '沙盒', FlaskConical],
  ['logs', '日志', ScrollText],
  ['settings', '设置', Settings],
] as const;

export type NavigationView = NavPage;
const DEFAULT_ORDER: NavigationView[] = NAV_ITEMS.map(([id]) => id);

export interface NavigationProps {
  active: NavPage;
  change: (view: NavPage) => void;
  variant?: 'rail' | 'dock';
  collapsed?: boolean;
  pendingCount?: number;
  hasUpdate?: boolean;
  hasSettingsAlert?: boolean;
  isRunning?: boolean;
}

export function Navigation({
  active,
  change,
  variant = 'rail',
  collapsed = false,
  pendingCount = 0,
  hasUpdate = false,
  hasSettingsAlert = false,
  isRunning = false,
}: NavigationProps) {
  const [order, setOrder] = useState<NavigationView[]>(() => {
    try {
      const saved: unknown = JSON.parse(
        globalThis.localStorage?.getItem(NAV_STORAGE_KEY) || 'null',
      );
      if (Array.isArray(saved)) {
        return [...new Set([...saved, ...DEFAULT_ORDER])].filter(
          (id): id is NavigationView =>
            DEFAULT_ORDER.includes(id as NavigationView),
        );
      }
    } catch {
      /* Local preferences are optional. */
    }
    return DEFAULT_ORDER;
  });

  const dragged = useRef<NavigationView | null>(null);
  const navigation = useRef<HTMLElement>(null);
  const pillRef = useRef<HTMLSpanElement>(null);
  const pillSpringsRef = useRef<{
    x: LiquidSpring;
    y: LiquidSpring;
    w: LiquidSpring;
    h: LiquidSpring;
  } | null>(null);
  const hasMeasuredPillRef = useRef(false);
  const prevLayoutRef = useRef<{ variant: 'rail' | 'dock'; collapsed: boolean }>({
    variant,
    collapsed,
  });

  const save = useCallback((next: NavigationView[]) => {
    setOrder(next);
    try {
      globalThis.localStorage?.setItem(NAV_STORAGE_KEY, JSON.stringify(next));
    } catch {
      /* Storage may be unavailable. */
    }
  }, []);

  const { listRef, draggingKey, startDrag, moveByDelta } = usePointerReorder({
    items: order,
    getKey: (id) => id,
    onChange: save,
    axis: 'y',
  });

  const syncPill = useCallback((forceInstant = false) => {
    const nav = navigation.current;
    const pill = pillRef.current;
    const springs = pillSpringsRef.current;
    if (!nav || !pill || !springs) return;

    if (!isLiquidGlassPreset(document.documentElement.dataset.preset || '')) {
      hasMeasuredPillRef.current = false;
      springs.x.stop();
      springs.y.stop();
      springs.w.stop();
      springs.h.stop();
      pill.style.opacity = '0';
      return;
    }

    const item = nav.querySelector<HTMLElement>('[aria-current="page"]');
    if (!item || item.offsetWidth <= 0 || item.offsetHeight <= 0) {
      pill.style.opacity = '0';
      return;
    }

    pill.style.opacity = '1';
    const instant = forceInstant || !hasMeasuredPillRef.current;
    hasMeasuredPillRef.current = true;
    springs.x.set(item.offsetLeft, instant);
    springs.y.set(item.offsetTop, instant);
    springs.w.set(item.offsetWidth, instant);
    springs.h.set(item.offsetHeight, instant);
  }, []);

  useEffect(() => {
    const paintPill = () => {
      const pill = pillRef.current;
      const springs = pillSpringsRef.current;
      if (!pill || !springs) return;
      const x = springs.x.getValue();
      const y = springs.y.getValue();
      const w = springs.w.getValue();
      const h = springs.h.getValue();
      const vx = springs.x.getVelocity();
      const vy = springs.y.getVelocity();
      const scaleX = 1 + Math.min(Math.abs(vx) / 4200, 0.08);
      const scaleY = 1 + Math.min(Math.abs(vy) / 4200, 0.06);
      pill.style.transform = `translate3d(${x.toFixed(2)}px, ${y.toFixed(2)}px, 0) scale(${scaleX.toFixed(4)}, ${scaleY.toFixed(4)})`;
      pill.style.width = `${Math.max(0, w).toFixed(2)}px`;
      pill.style.height = `${Math.max(0, h).toFixed(2)}px`;
    };

    const x = createSpring(0, 1024, 58.9, paintPill);
    const y = createSpring(0, 1024, 58.9, paintPill);
    const w = createSpring(0, 1024, 58.9, paintPill);
    const h = createSpring(0, 1024, 58.9, paintPill);
    pillSpringsRef.current = { x, y, w, h };
    syncPill(true);

    const mutationObserver = new MutationObserver(() => {
      const activePreset = document.documentElement.dataset.preset || '';
      if (isLiquidGlassPreset(activePreset)) {
        syncPill(!hasMeasuredPillRef.current);
      } else {
        hasMeasuredPillRef.current = false;
        x.stop();
        y.stop();
        w.stop();
        h.stop();
        if (pillRef.current) {
          pillRef.current.style.opacity = '0';
        }
      }
    });
    mutationObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['data-preset'],
    });

    return () => {
      mutationObserver.disconnect();
      x.stop();
      y.stop();
      w.stop();
      h.stop();
      pillSpringsRef.current = null;
      hasMeasuredPillRef.current = false;
    };
  }, [syncPill]);

  useEffect(() => {
    const nav = navigation.current;
    if (!nav) return;

    const layoutChanged =
      prevLayoutRef.current.variant !== variant ||
      prevLayoutRef.current.collapsed !== collapsed;
    prevLayoutRef.current = { variant, collapsed };

    const reveal = () => {
      if (variant !== 'dock') return;
      const item = nav.querySelector<HTMLElement>('[aria-current="page"]');
      if (!item) return;
      const box = item.getBoundingClientRect();
      const bounds = nav.getBoundingClientRect();
      if (box.left < bounds.left || box.right > bounds.right) {
        nav.scrollLeft +=
          box.left - bounds.left - (bounds.width - box.width) / 2;
      }
    };

    reveal();
    syncPill(layoutChanged);

    const observer = new ResizeObserver(() => {
      reveal();
      syncPill(false);
    });
    observer.observe(nav);
    const activeItem = nav.querySelector<HTMLElement>('[aria-current="page"]');
    if (activeItem) observer.observe(activeItem);
    return () => observer.disconnect();
  }, [
    active,
    order,
    variant,
    collapsed,
    pendingCount,
    hasUpdate,
    hasSettingsAlert,
    isRunning,
    syncPill,
  ]);

  function move(id: NavigationView, target: NavigationView) {
    if (id === target) return;
    const next = order.filter((value) => value !== id);
    next.splice(order.indexOf(target), 0, id);
    save(next);
  }

  const showSettingsDot = hasSettingsAlert || hasUpdate;

  return (
    <div
      className={`navigation-group is-${variant}${collapsed && variant === 'rail' ? ' is-collapsed' : ''}`}
    >
      <nav
        ref={navigation}
        aria-label="主导航"
        className={`app-nav app-nav--${variant}${collapsed && variant === 'rail' ? ' is-collapsed' : ''}`}
      >
        <span ref={pillRef} className="nav-glass-pill" aria-hidden="true" />
        {order.map((id, index) => {
          const entry = NAV_ITEMS.find(([value]) => value === id);
          if (!entry) return null;
          const [, label, Icon] = entry;
          return (
            <button
              key={id}
              type="button"
              data-testid={`nav-${id}`}
              className={`nav-item ${active === id ? 'active' : ''}`}
              aria-current={active === id ? 'page' : undefined}
              aria-label={label}
              title={collapsed && variant === 'rail' ? label : undefined}
              draggable
              onDragStart={(event) => {
                dragged.current = id;
                event.dataTransfer.setData('text/plain', id);
                event.dataTransfer.effectAllowed = 'move';
              }}
              onDragOver={(event) => {
                if (dragged.current) event.preventDefault();
              }}
              onDrop={(event) => {
                event.preventDefault();
                if (dragged.current) move(dragged.current, id);
                dragged.current = null;
              }}
              onDragEnd={() => {
                dragged.current = null;
              }}
              onKeyDown={(event) => {
                if (
                  !event.altKey ||
                  !['ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight'].includes(
                    event.key,
                  )
                ) {
                  return;
                }
                event.preventDefault();
                const delta =
                  event.key === 'ArrowUp' || event.key === 'ArrowLeft' ? -1 : 1;
                const target = index + delta;
                if (target >= 0 && target < order.length) {
                  move(id, order[target]!);
                }
              }}
              onClick={() => change(id)}
            >
              <Icon aria-hidden="true" />
              <span className="nav-label">{label}</span>
              {id === 'inbox' && pendingCount > 0 && (
                <span className="nav-count">{pendingCount}</span>
              )}
              {id === 'logs' && isRunning && (
                <span
                  className="nav-dot is-live"
                  aria-label="任务运行中"
                />
              )}
              {id === 'settings' && showSettingsDot && (
                <span
                  className="nav-dot"
                  aria-label="有设置提醒或可用更新"
                />
              )}
            </button>
          );
        })}
      </nav>
      <div id="navigation-order" popover="auto" className="navigation-order">
        <div className="navigation-order-heading">
          <strong>导航顺序</strong>
          <button
            type="button"
            className="icon-button"
            aria-label="关闭导航排序"
            popoverTarget="navigation-order"
            popoverTargetAction="hide"
          >
            <X aria-hidden="true" />
          </button>
        </div>
        <ol ref={listRef} className={draggingKey ? 'reordering' : undefined}>
          {order.map((id, index) => {
            const entry = NAV_ITEMS.find(([value]) => value === id);
            if (!entry) return null;
            const [, label, Icon] = entry;
            const isCurrent = active === id;
            return (
              <li
                key={id}
                data-reorder-key={id}
                data-nav-id={id}
                tabIndex={0}
                aria-label={`${label}，第 ${index + 1} 项`}
                className={[
                  draggingKey === id ? 'dragging' : '',
                  isCurrent ? 'current' : '',
                ]
                  .filter(Boolean)
                  .join(' ')}
                onPointerDown={(event) => startDrag(id, event)}
                onKeyDown={(event) => {
                  if (event.key === 'ArrowUp') {
                    event.preventDefault();
                    moveByDelta(id, -1);
                  } else if (event.key === 'ArrowDown') {
                    event.preventDefault();
                    moveByDelta(id, 1);
                  }
                }}
              >
                <Icon aria-hidden="true" />
                <span>{label}</span>
                <small className="navigation-order-index" aria-hidden="true">
                  {index + 1}
                </small>
                <GripVertical
                  className="navigation-order-grip"
                  aria-hidden="true"
                />
              </li>
            );
          })}
        </ol>
        <button
          type="button"
          className="secondary navigation-order-reset"
          onClick={() => save(DEFAULT_ORDER)}
        >
          <RotateCcw size={14} aria-hidden="true" />
          恢复默认顺序
        </button>
      </div>
    </div>
  );
}
