import { FolderSearch, Inbox, ListChecks, RefreshCw, Search, X } from 'lucide-react';
import { Button, Toggle } from '../../components/ui';
import type { InboxTab, QueueStatusFilter, RouteFilter } from './types';

export interface InboxToolbarProps {
  activeTab: InboxTab;
  onTabChange: (tab: InboxTab) => void;
  pendingCount: number;
  routeFilter: RouteFilter;
  onRouteFilterChange: (route: RouteFilter) => void;
  routeCounts: Record<RouteFilter, number>;
  routeErrors: Record<RouteFilter, boolean>;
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
  refreshing: boolean;
  refreshDisabled: boolean;
  onRefresh: () => void;
}

const ROUTE_OPTIONS: readonly [RouteFilter, string][] = [
  ['all', '全部'],
  ['mixed', '混合'],
  ['jav', '日区'],
  ['cn', '国产'],
];

const QUEUE_STATUS_OPTIONS: readonly [QueueStatusFilter, string][] = [
  ['pending', '待确认'],
  ['approved', '已批准'],
  ['dismissed', '已忽略'],
  ['all', '全部'],
];

export function InboxToolbar({
  activeTab,
  onTabChange,
  pendingCount,
  routeFilter,
  onRouteFilterChange,
  routeCounts,
  routeErrors,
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
  refreshing,
  refreshDisabled,
  onRefresh,
}: InboxToolbarProps) {
  return (
    <div
      className="kk-bar"
      role="toolbar"
      aria-label="收件箱工作台操作栏"
      style={{ flexShrink: 0 }}
    >
      <div className="kk-bar-group">
        <div className="kk-pill-group" role="tablist" aria-label="视图切换">
          <button
            type="button"
            role="tab"
            id="inbox-workspace-tab-browse"
            aria-selected={activeTab === 'browse'}
            className={`kk-pill${activeTab === 'browse' ? ' active' : ''}`}
            onClick={() => onTabChange('browse')}
          >
            <Inbox size={13} aria-hidden="true" />
            <span>收件箱</span>
          </button>
          <button
            type="button"
            role="tab"
            id="inbox-workspace-tab-queue"
            aria-selected={activeTab === 'queue'}
            className={`kk-pill${activeTab === 'queue' ? ' active' : ''}`}
            onClick={() => onTabChange('queue')}
          >
            <ListChecks size={13} aria-hidden="true" />
            <span>待确认</span>
            <span className="kk-bar-meta tabular-nums">{pendingCount}</span>
          </button>
        </div>

        {activeTab === 'browse' ? (
          <div className="kk-pill-group" role="group" aria-label="按路由筛选">
            {ROUTE_OPTIONS.map(([key, label]) => (
              <button
                key={key}
                type="button"
                className={`kk-pill${routeFilter === key ? ' active' : ''}`}
                aria-pressed={routeFilter === key}
                onClick={() => onRouteFilterChange(key)}
              >
                {routeErrors[key] ? (
                  <span
                    className="kk-health-dot is-error"
                    title="该路由存在读取异常"
                    aria-hidden="true"
                  />
                ) : null}
                <span>{label}</span>
                <span className="kk-bar-meta tabular-nums">{routeCounts[key]}</span>
              </button>
            ))}
          </div>
        ) : (
          <>
            <div className="kk-pill-group" role="group" aria-label="按队列状态筛选">
              {QUEUE_STATUS_OPTIONS.map(([key, label]) => (
                <button
                  key={key}
                  type="button"
                  className={`kk-pill${queueStatus === key ? ' active' : ''}`}
                  aria-pressed={queueStatus === key}
                  onClick={() => onQueueStatusChange(key)}
                >
                  {label}
                </button>
              ))}
            </div>
            <Button
              size="sm"
              variant="secondary"
              loading={queueScanning}
              disabled={engineRunning}
              onClick={onScanAll}
            >
              <FolderSearch size={14} aria-hidden="true" />
              扫描全部
            </Button>
          </>
        )}
      </div>

      <div className="kk-bar-spacer" />

      <div className="kk-bar-group">
        <div className="kk-search">
          <Search aria-hidden="true" />
          <input
            type="text"
            value={query}
            onChange={(e) => onQueryChange(e.target.value)}
            placeholder={
              activeTab === 'browse' ? '搜索名称、番号或洗名…' : '搜索文件名、番号或片名…'
            }
            aria-label={activeTab === 'browse' ? '搜索收件箱条目' : '搜索待确认队列'}
          />
          {query ? (
            <button
              type="button"
              className="icon-button kk-btn-xs"
              aria-label="清空搜索"
              onClick={() => onQueryChange('')}
            >
              <X size={13} aria-hidden="true" />
            </button>
          ) : null}
        </div>

        {activeTab === 'browse' ? (
          <Toggle
            checked={showDismissed}
            onChange={onShowDismissedChange}
            label={dismissedCount > 0 ? `已忽略(${dismissedCount})` : '已忽略'}
            ariaLabel="显示已忽略条目"
          />
        ) : null}

        <Button
          variant="secondary"
          data-testid="inbox-refresh"
          loading={refreshing}
          disabled={refreshDisabled}
          onClick={onRefresh}
        >
          <RefreshCw
            size={14}
            className={refreshing ? 'kk-spin' : undefined}
            aria-hidden="true"
          />
          刷新
        </Button>
      </div>
    </div>
  );
}
