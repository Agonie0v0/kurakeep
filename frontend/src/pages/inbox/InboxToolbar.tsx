import { Button, Chip, FilterBar, SearchInput, Segmented } from '../../components/ui';
import { useCategories } from '../../lib/categories';
import type { InboxTab, QueueStatusFilter, RouteFilter, TypeFilter } from './types';

export interface InboxToolbarProps {
  activeTab: InboxTab;
  onTabChange?: (tab: InboxTab) => void;
  browseCount?: number;
  pendingCount?: number;
  routeFilter: RouteFilter;
  routeCounts?: Record<RouteFilter, number>;
  onRouteFilterChange?: (route: RouteFilter) => void;
  onClearRouteFilter: () => void;
  typeFilter?: TypeFilter;
  onTypeFilterChange?: (type: TypeFilter) => void;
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

const QUEUE_STATUS_OPTIONS: readonly { value: QueueStatusFilter; label: string }[] = [
  { value: 'pending', label: '待确认' },
  { value: 'approved', label: '已批准' },
  { value: 'dismissed', label: '已忽略' },
  { value: 'all', label: '全部' },
];

/** 列表面板顶部工具条：收件箱按路由分流 + 已忽略 + 搜索 */
export function InboxToolbar({
  activeTab,
  routeFilter,
  routeCounts,
  onRouteFilterChange,
  onClearRouteFilter,
  typeFilter = 'all',
  onTypeFilterChange,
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
  const { categories, getMeta } = useCategories();

  const routeOptions: { value: RouteFilter; label: string }[] = [
    {
      value: 'all',
      label: routeCounts ? `全部 ${routeCounts.all ?? 0}` : '全部',
    },
  ];
  const seenRoutes = new Set<string>(['all']);
  if (!routeCounts || 'mixed' in routeCounts || routeFilter === 'mixed') {
    seenRoutes.add('mixed');
    routeOptions.push({
      value: 'mixed',
      label: routeCounts ? `混合 ${routeCounts.mixed ?? 0}` : '混合',
    });
  }
  for (const cat of categories) {
    if (cat.enabled || (routeCounts?.[cat.id] ?? 0) > 0 || routeFilter === cat.id) {
      seenRoutes.add(cat.id);
      routeOptions.push({
        value: cat.id,
        label: routeCounts ? `${cat.name} ${routeCounts[cat.id] ?? 0}` : cat.name,
      });
    }
  }
  if (routeCounts) {
    for (const key of Object.keys(routeCounts)) {
      if (seenRoutes.has(key)) continue;
      seenRoutes.add(key);
      const meta = getMeta(key);
      routeOptions.push({
        value: key,
        label: `${meta.name} ${routeCounts[key] ?? 0}`,
      });
    }
  }

  return (
    <FilterBar
      border="bottom"
      ariaLabel="待整理列表工具条"
      filters={
        activeTab === 'browse' ? (
          <>
            <Segmented<RouteFilter>
              ariaLabel="按收件箱分区筛选"
              value={routeFilter}
              onChange={(next) => {
                if (onRouteFilterChange) onRouteFilterChange(next);
                else if (next === 'all') onClearRouteFilter();
              }}
              options={routeOptions}
            />
            {onTypeFilterChange ? (
              <select
                className="input is-sm u-ctl-sm"
                value={typeFilter}
                aria-label="按媒体类型筛选"
                onChange={(e) => onTypeFilterChange(e.target.value as TypeFilter)}
              >
                <option value="all">全部类型</option>
                <option value="unclassified">待分类</option>
                {categories.map((cat) => (
                  <option key={cat.id} value={cat.id}>
                    {cat.name}
                    {cat.enabled ? '' : ' (已停用)'}
                  </option>
                ))}
              </select>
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
        )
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
