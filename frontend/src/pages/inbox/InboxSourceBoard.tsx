import type { ReactNode } from 'react';
import { AlertTriangle, Film, Layers, Sparkles } from 'lucide-react';
import { Badge, IconChip, type AccentTone } from '../../components/ui';
import { routeHintLabel } from '../../lib/format';
import type { InboxInfo } from '../../types/api';
import type { RouteFilter } from './types';

export interface InboxSourceBoardProps {
  inboxes: InboxInfo[];
  routeFilter: RouteFilter;
  onSelectRoute: (route: RouteFilter) => void;
}

function isRouteFilter(route: string): route is Exclude<RouteFilter, 'all'> {
  return route === 'mixed' || route === 'jav' || route === 'cn';
}

function routeVisual(route: string): { tone: AccentTone; icon: ReactNode } {
  if (route === 'jav') {
    return { tone: 'coral', icon: <Film size={15} /> };
  }
  if (route === 'cn') {
    return { tone: 'brand', icon: <Sparkles size={15} /> };
  }
  return { tone: 'violet', icon: <Layers size={15} /> };
}

function shortPathTail(ref: string): string {
  const normalized = ref.trim().replace(/\\/g, '/');
  if (!normalized) return '—';
  const parts = normalized.split('/').filter(Boolean);
  if (parts.length <= 2) return normalized;
  return `…/${parts.slice(-2).join('/')}`;
}

export function InboxSourceBoard({
  inboxes,
  routeFilter,
  onSelectRoute,
}: InboxSourceBoardProps) {
  if (inboxes.length === 0) return null;

  return (
    <section
      className="inbox-source-grid"
      aria-label="收件箱来源看板"
      style={{ flexShrink: 0 }}
    >
      {inboxes.map((box, idx) => {
        const clickableRoute = isRouteFilter(box.route) ? box.route : null;
        const isActive = clickableRoute !== null && routeFilter === clickableRoute;
        const hasError = Boolean(box.error);
        const visual = routeVisual(box.route);

        return (
          <button
            key={`${box.route}-${box.id || box.ref}-${idx}`}
            type="button"
            aria-pressed={isActive}
            className={`inbox-source-card${isActive ? ' is-active' : ''}${hasError ? ' is-error' : ''}`}
            onClick={() => {
              if (!clickableRoute) return;
              onSelectRoute(isActive ? 'all' : clickableRoute);
            }}
          >
            <IconChip icon={visual.icon} tone={visual.tone} size="md" />
            <div style={{ flex: '1 1 auto', minWidth: 0, display: 'grid', gap: 2 }}>
              <div className="kk-bar-group" style={{ gap: 6 }}>
                <strong>{routeHintLabel(box.route)}</strong>
                {hasError ? (
                  <AlertTriangle
                    size={13}
                    style={{ color: 'var(--danger)' }}
                    aria-label="路径异常"
                  />
                ) : null}
              </div>
              <div
                className="inbox-source-path"
                title={box.error ? `${box.ref} · ${box.error}` : box.ref}
              >
                {box.error || shortPathTail(box.ref)}
              </div>
            </div>
            <Badge
              variant={isActive ? 'brand-solid' : hasError ? 'danger' : 'neutral'}
              className="tabular-nums"
            >
              {box.count}
            </Badge>
          </button>
        );
      })}
    </section>
  );
}
