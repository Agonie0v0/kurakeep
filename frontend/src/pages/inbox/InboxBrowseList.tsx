import type { RefObject } from 'react';
import { Inbox } from 'lucide-react';
import { Button, EmptyState, Skeleton } from '../../components/ui';
import type { InboxEntry } from '../../types/api';
import { InboxBrowseRow } from './InboxBrowseRow';
import type { ChildCacheEntry, RouteFilter } from './types';

export interface InboxBrowseListProps {
  loading: boolean;
  refreshing: boolean;
  hasData: boolean;
  items: InboxEntry[];
  totalCount: number;
  dismissedCount: number;
  showDismissed: boolean;
  routeFilter: RouteFilter;
  typeFiltered: boolean;
  query: string;
  activeKey: string | null;
  selectedKeys: Set<string>;
  allSelected: boolean;
  selectAllRef: RefObject<HTMLInputElement | null>;
  expandedDirs: Record<string, boolean>;
  childrenCache: Record<string, ChildCacheEntry>;
  entryBusyMap: Record<string, string>;
  batchBusy: boolean;
  engineRunning: boolean;
  onSelectRow: (sourceKey: string, reveal?: boolean) => void;
  onClearFilters: () => void;
  onShowDismissed: () => void;
  onRefresh: () => void;
  onToggleSelectAll: () => void;
  onToggleSelect: (sourceKey: string) => void;
  onClearSelection: () => void;
  onToggleDir: (entry: InboxEntry) => void;
  onRetryChildren: (dirId: string) => void;
  onPrepareOne: (entry: InboxEntry) => void;
  onLiveOrganizeOne: (entry: InboxEntry) => void;
  onDismissOne: (entry: InboxEntry) => void;
  onRestoreOne: (entry: InboxEntry) => void;
}

export function InboxBrowseList(props: InboxBrowseListProps) {
  const {
    loading, refreshing, hasData, items, totalCount, dismissedCount,
    showDismissed, routeFilter, typeFiltered, query, activeKey,
    selectedKeys, allSelected, selectAllRef,
    expandedDirs, childrenCache, entryBusyMap,
    batchBusy, engineRunning, onSelectRow, onClearFilters, onShowDismissed, onRefresh,
    onToggleSelectAll, onToggleSelect, onClearSelection, onToggleDir, onRetryChildren,
    onPrepareOne, onLiveOrganizeOne, onDismissOne, onRestoreOne,
  } = props;

  if (loading && !hasData) {
    return (
      <div className="list">
        {[0, 1, 2, 3].map((idx) => (
          <div key={idx} className="row">
            <Skeleton style={{ width: '55%', height: '2.25rem' }} />
            <Skeleton style={{ width: '9rem', height: '1.75rem' }} />
          </div>
        ))}
      </div>
    );
  }

  if (items.length === 0) {
    const filtered = Boolean(query) || routeFilter !== 'all' || typeFiltered;
    const onlyDismissedHidden = totalCount > 0 && !showDismissed && dismissedCount > 0;
    return (
      <div style={{ padding: '1rem' }}>
        <EmptyState
          compact
          icon={<Inbox size={20} />}
          title={
            filtered
              ? '没有匹配的收件箱条目'
              : onlyDismissedHidden
                ? '当前条目均已忽略'
                : '收件箱为空'
          }
          actions={
            <>
              {onlyDismissedHidden ? (
                <Button size="sm" onClick={onShowDismissed}>
                  显示已忽略 ({dismissedCount})
                </Button>
              ) : null}
              {filtered ? (
                <Button size="sm" onClick={onClearFilters}>
                  清除筛选
                </Button>
              ) : null}
              <Button size="sm" variant="primary" loading={refreshing} onClick={onRefresh}>
                重新扫描
              </Button>
            </>
          }
        />
      </div>
    );
  }

  return (
    <div className="list">
      <div className="row" style={{ paddingBlock: '0.5rem' }}>
        <label className="row-lead" style={{ gap: '0.625rem', cursor: 'pointer' }}>
          <input
            ref={selectAllRef}
            type="checkbox"
            checked={allSelected}
            onChange={onToggleSelectAll}
            aria-label="全选当前收件箱条目"
          />
          <span className="t-meta">
            {allSelected ? '取消全选' : '全选'} ({items.length})
          </span>
        </label>
        {selectedKeys.size > 0 ? (
          <Button size="sm" variant="ghost" onClick={onClearSelection}>
            清空选择 ({selectedKeys.size})
          </Button>
        ) : null}
      </div>

      {items.map((entry) => (
        <InboxBrowseRow
          key={entry.source_key}
          entry={entry}
          isActive={entry.source_key === activeKey}
          isSelected={selectedKeys.has(entry.source_key)}
          isExpanded={Boolean(expandedDirs[entry.source_id])}
          childState={childrenCache[entry.source_id]}
          rowBusy={entryBusyMap[entry.source_key]}
          batchBusy={batchBusy}
          engineRunning={engineRunning}
          onSelectRow={onSelectRow}
          onToggleSelect={onToggleSelect}
          onToggleDir={onToggleDir}
          onRetryChildren={onRetryChildren}
          onPrepareOne={onPrepareOne}
          onLiveOrganizeOne={onLiveOrganizeOne}
          onDismissOne={onDismissOne}
          onRestoreOne={onRestoreOne}
        />
      ))}
    </div>
  );
}
