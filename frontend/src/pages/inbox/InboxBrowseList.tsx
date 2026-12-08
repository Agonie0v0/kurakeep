import type { RefObject } from 'react';
import { Inbox, RefreshCw } from 'lucide-react';
import { Button, EmptyState, Skeleton } from '../../components/ui';
import type { InboxEntry, ReviewItem } from '../../types/api';
import { InboxBrowseRow } from './InboxBrowseRow';
import type { ChildCacheEntry, DraftEdit, RouteFilter } from './types';

export interface InboxBrowseListProps {
  loading: boolean;
  refreshing: boolean;
  hasData: boolean;
  items: InboxEntry[];
  totalCount: number;
  dismissedCount: number;
  showDismissed: boolean;
  routeFilter: RouteFilter;
  query: string;
  splitMode?: boolean;
  activeKey?: string | null;
  selectedKeys: Set<string>;
  allSelected: boolean;
  selectAllRef: RefObject<HTMLInputElement | null>;
  expandedDirs: Record<string, boolean>;
  childrenCache: Record<string, ChildCacheEntry>;
  expandedPreviews: Record<string, boolean>;
  entryBusyMap: Record<string, string>;
  reviewBusyMap: Record<number, string>;
  batchBusy: boolean;
  engineRunning: boolean;
  drafts: Record<number, DraftEdit>;
  onSelectRow?: (sourceKey: string) => void;
  onClearFilters: () => void;
  onShowDismissed: () => void;
  onRefresh: () => void;
  onToggleSelectAll: () => void;
  onToggleSelect: (sourceKey: string) => void;
  onClearSelection: () => void;
  onToggleDir: (entry: InboxEntry) => void;
  onRetryChildren: (dirId: string) => void;
  onTogglePreview: (sourceKey: string) => void;
  onPrepareOne: (entry: InboxEntry) => void;
  onDryRunOne: (entry: InboxEntry) => void;
  onLiveOrganizeOne: (entry: InboxEntry) => void;
  onDismissOne: (entry: InboxEntry) => void;
  onRestoreOne: (entry: InboxEntry) => void;
  onDraftChange: (id: number, patch: Partial<DraftEdit>, fallback: DraftEdit) => void;
  onRescrape: (
    review: ReviewItem,
    override?: { provider?: string; movie_id?: string },
    browseKey?: string,
  ) => void;
}

export function InboxBrowseList(props: InboxBrowseListProps) {
  const {
    loading, refreshing, hasData, items, totalCount, dismissedCount,
    showDismissed, routeFilter, query, splitMode = false, activeKey = null,
    selectedKeys, allSelected, selectAllRef,
    expandedDirs, childrenCache, expandedPreviews, entryBusyMap, reviewBusyMap,
    batchBusy, engineRunning, drafts, onSelectRow, onClearFilters, onShowDismissed, onRefresh,
    onToggleSelectAll, onToggleSelect, onClearSelection, onToggleDir, onRetryChildren,
    onTogglePreview, onPrepareOne, onDryRunOne, onLiveOrganizeOne, onDismissOne,
    onRestoreOne, onDraftChange, onRescrape,
  } = props;

  if (loading && !hasData) {
    return (
      <div className={splitMode ? undefined : 'kk-list'}>
        {[0, 1, 2, 3, 4].map((idx) => (
          <div key={idx} className="kk-list-row">
            <Skeleton style={{ width: 16, height: 16 }} />
            <Skeleton style={{ width: 26, height: 26, borderRadius: 8 }} />
            <Skeleton style={{ width: '46%', height: 16 }} />
            <div className="kk-bar-spacer" />
            <Skeleton style={{ width: 120, height: 24 }} />
          </div>
        ))}
      </div>
    );
  }

  if (items.length === 0) {
    const onlyDismissedHidden = totalCount > 0 && !showDismissed && dismissedCount > 0;
    return (
      <div style={splitMode ? { padding: 16 } : undefined}>
        <EmptyState
          icon={<Inbox size={20} />}
          title={
            query || routeFilter !== 'all'
              ? '没有匹配的收件箱条目'
              : onlyDismissedHidden
                ? '当前条目均已忽略'
                : '收件箱为空'
          }
          actions={
            <>
              {onlyDismissedHidden ? (
                <Button size="sm" variant="secondary" onClick={onShowDismissed}>
                  显示已忽略 ({dismissedCount})
                </Button>
              ) : null}
              {query || routeFilter !== 'all' ? (
                <Button size="sm" variant="secondary" onClick={onClearFilters}>
                  清除筛选
                </Button>
              ) : null}
              <Button size="sm" variant="primary" loading={refreshing} onClick={onRefresh}>
                <RefreshCw size={14} aria-hidden="true" />
                刷新
              </Button>
            </>
          }
        />
      </div>
    );
  }

  return (
    <div className={splitMode ? undefined : 'kk-list'}>
      <div className="kk-list-row">
        <input
          ref={selectAllRef}
          type="checkbox"
          checked={allSelected}
          onChange={onToggleSelectAll}
          aria-label="全选当前收件箱条目"
        />
        <span className="kk-bar-meta">
          {allSelected ? '取消全选' : '全选'} ({items.length})
        </span>
        <div className="kk-bar-spacer" />
        {selectedKeys.size > 0 ? (
          <Button size="xs" variant="ghost" onClick={onClearSelection}>
            清空 ({selectedKeys.size})
          </Button>
        ) : null}
      </div>

      {items.map((entry) => (
        <InboxBrowseRow
          key={entry.source_key}
          entry={entry}
          splitMode={splitMode}
          isActive={entry.source_key === activeKey}
          isSelected={selectedKeys.has(entry.source_key)}
          isExpanded={Boolean(expandedDirs[entry.source_id])}
          childState={childrenCache[entry.source_id]}
          isPreviewOpen={Boolean(expandedPreviews[entry.source_key])}
          rowBusy={entryBusyMap[entry.source_key]}
          reviewBusy={entry.review ? reviewBusyMap[entry.review.id] : undefined}
          batchBusy={batchBusy}
          engineRunning={engineRunning}
          drafts={drafts}
          onSelectRow={onSelectRow}
          onToggleSelect={onToggleSelect}
          onToggleDir={onToggleDir}
          onRetryChildren={onRetryChildren}
          onTogglePreview={onTogglePreview}
          onPrepareOne={onPrepareOne}
          onDryRunOne={onDryRunOne}
          onLiveOrganizeOne={onLiveOrganizeOne}
          onDismissOne={onDismissOne}
          onRestoreOne={onRestoreOne}
          onDraftChange={onDraftChange}
          onRescrape={onRescrape}
        />
      ))}
    </div>
  );
}
