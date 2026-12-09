import { Search, X } from 'lucide-react';
import { Chip, Segmented, Button } from '../../components/ui';
import type { InboxTab, QueueStatusFilter, RouteFilter } from './types';

export interface InboxToolbarProps {
  activeTab: InboxTab;
  onTabChange: (tab: InboxTab) => void;
  browseCount: number;
  pendingCount: number;
  routeFilter: RouteFilter;
  onClearRouteFilter: () => void;
  showDismissed: boolean;
  onShowDismissedChange: (show: boolean) => void;
  dismissedCount: number;
  queueStatus: QueueStatusFilter;
  onQueueStatusChange: (status: QueueStatusFilter) => void;
  queueScanning: boolean;
  onScanAll: () => void;
  engineRunning: boolean;
  query: string;
  onQueryChange: (value: string) => void;
}

const ROUTE_LABEL: Record<RouteFilter, string> = {
  all: '全部来源',
  mixed: '混合收件箱',
  jav: '日区收件箱',
  cn: '国产收件箱',
};

const QUEUE_STATUS_OPTIONS: readonly { value: QueueStatusFilter; label: string }[] = [
  { value: 'pending', label: '待确认' },
  { value: 'approved', label: '已批准' },
  { value: 'dismissed', label: '已忽略' },
  { value: 'all', label: '全部' },
];

/** 列表面板顶部工具条：视图切换（收件箱 / 待确认队列）、搜索、状态筛选 */
export function InboxToolbar({
  activeTab,
  onTabChange,
  browseCount,
  pendingCount,
  routeFilter,
  onClearRouteFilter,
  showDismissed,
  onShowDismissedChange,
  dismissedCount,
  queueStatus,
  onQueueStatusChange,
  queueScanning,
  onScanAll,
  engineRunning,
  query,
  onQueryChange,
}: InboxToolbarProps) {
  return (
    <div
      className="toolbar"
      role="toolbar"
      aria-label="待整理列表工具条"
      style={{ borderBottom: '1px solid var(--line-soft)' }}
    >
      <div className="filters">
        <Segmented<InboxTab>
          ariaLabel="视图切换"
          value={activeTab}
          onChange={onTabChange}
          options={[
            { value: 'browse', label: `收件箱 ${browseCount}` },
            { value: 'queue', label: `待确认 ${pendingCount}` },
          ]}
        />
        {activeTab === 'browse' ? (
          <>
            {routeFilter !== 'all' ? (
              <Chip active onClick={onClearRouteFilter} title="点击取消来源筛选">
                {ROUTE_LABEL[routeFilter]} <X size={11} aria-hidden="true" style={{ verticalAlign: '-1px' }} />
              </Chip>
            ) : null}
            <Chip active={showDismissed} onClick={() => onShowDismissedChange(!showDismissed)}>
              已忽略{dismissedCount > 0 ? ` ${dismissedCount}` : ''}
            </Chip>
          </>
        ) : (
          <>
            <select
              className="input"
              style={{ height: '1.875rem', width: '6.5rem' }}
              value={queueStatus}
              aria-label="按队列状态筛选"
              onChange={(e) => onQueueStatusChange(e.target.value as QueueStatusFilter)}
            >
              {QUEUE_STATUS_OPTIONS.map((o) => (
                <option key={o.value} value={o.value}>
                  {o.label}
                </option>
              ))}
            </select>
            <Button size="sm" loading={queueScanning} disabled={engineRunning} onClick={onScanAll}>
              扫描全部
            </Button>
          </>
        )}
      </div>

      <div style={{ position: 'relative', display: 'inline-flex', alignItems: 'center' }}>
        <Search
          size={14}
          aria-hidden="true"
          style={{ position: 'absolute', left: '0.625rem', color: 'var(--muted)', pointerEvents: 'none' }}
        />
        <input
          className="input"
          type="text"
          style={{ height: '1.875rem', width: '14rem', paddingLeft: '2rem', paddingRight: query ? '1.75rem' : undefined }}
          value={query}
          onChange={(e) => onQueryChange(e.target.value)}
          placeholder={activeTab === 'browse' ? '搜索名称、番号或洗名…' : '搜索文件名、番号或片名…'}
          aria-label={activeTab === 'browse' ? '搜索收件箱条目' : '搜索待确认队列'}
        />
        {query ? (
          <button
            type="button"
            className="btn btn-ghost btn-icon btn-sm"
            aria-label="清空搜索"
            style={{ position: 'absolute', right: '0.125rem', height: '1.5rem', width: '1.5rem' }}
            onClick={() => onQueryChange('')}
          >
            <X aria-hidden="true" />
          </button>
        ) : null}
      </div>
    </div>
  );
}
