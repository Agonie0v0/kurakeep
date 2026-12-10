import { X } from 'lucide-react';
import { Button, Chip, FilterBar, SearchInput, Segmented } from '../../components/ui';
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
    <FilterBar
      border="bottom"
      ariaLabel="待整理列表工具条"
      filters={
        <>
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
                <Chip
                  active
                  className="u-inline-flex u-items-center u-gap-1"
                  onClick={onClearRouteFilter}
                  title="点击取消来源筛选"
                >
                  {ROUTE_LABEL[routeFilter]} <X size={11} aria-hidden="true" />
                </Chip>
              ) : null}
              <Chip active={showDismissed} onClick={() => onShowDismissedChange(!showDismissed)}>
                已忽略{dismissedCount > 0 ? ` ${dismissedCount}` : ''}
              </Chip>
            </>
          ) : (
            <>
              <select
                className="input is-sm u-ctl-sm"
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
        </>
      }
    >
      <SearchInput
        size="sm"
        className="u-ctl-lg"
        inputClassName="u-w-full"
        value={query}
        onChange={onQueryChange}
        placeholder={activeTab === 'browse' ? '搜索名称、番号或洗名…' : '搜索文件名、番号或片名…'}
        aria-label={activeTab === 'browse' ? '搜索收件箱条目' : '搜索待确认队列'}
      />
    </FilterBar>
  );
}
