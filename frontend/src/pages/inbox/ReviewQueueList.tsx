import { Fragment, type RefObject } from 'react';
import {
  Check, ChevronDown, ChevronRight, Eye, FolderSearch, Inbox, RefreshCw, RotateCcw, X,
} from 'lucide-react';
import { Badge, Button, EmptyState, Skeleton } from '../../components/ui';
import { isTruthyFlag, normalizeReviewItem } from '../../lib/format';
import type { ReviewItem } from '../../types/api';
import { compactSuffixBadge, EntryTypeChip, InboxPreviewPanel } from './InboxPreviewPanel';
import { getDraftForReview, type DraftEdit, type QueueStatusFilter } from './types';

export interface ReviewQueueListProps {
  loading: boolean;
  scanning: boolean;
  items: ReviewItem[];
  selectableIds: number[];
  queueStatus: QueueStatusFilter;
  query: string;
  selectedIds: Set<number>;
  allSelected: boolean;
  selectAllRef: RefObject<HTMLInputElement | null>;
  expandedMap: Record<number, boolean>;
  reviewBusyMap: Record<number, string>;
  batchBusy: boolean;
  engineRunning: boolean;
  drafts: Record<number, DraftEdit>;
  onSwitchToBrowse: () => void;
  onScanAll: () => void;
  onClearQuery: () => void;
  onToggleSelectAll: () => void;
  onToggleSelect: (id: number) => void;
  onClearSelection: () => void;
  onSetExpanded: (id: number, open: boolean) => void;
  onDraftChange: (id: number, patch: Partial<DraftEdit>, fallback: DraftEdit) => void;
  onRescrape: (item: ReviewItem, override?: { provider?: string; movie_id?: string }) => void;
  onDryRunOne: (item: ReviewItem) => void;
  onLiveApproveOne: (item: ReviewItem) => void;
  onDismissOne: (item: ReviewItem) => void;
  onRestoreOne: (item: ReviewItem) => void;
}

export function ReviewQueueList(props: ReviewQueueListProps) {
  const {
    loading, scanning, items, selectableIds, queueStatus, query, selectedIds,
    allSelected, selectAllRef, expandedMap, reviewBusyMap, batchBusy, engineRunning,
    drafts, onSwitchToBrowse, onScanAll, onClearQuery, onToggleSelectAll,
    onToggleSelect, onClearSelection, onSetExpanded, onDraftChange, onRescrape,
    onDryRunOne, onLiveApproveOne, onDismissOne, onRestoreOne,
  } = props;

  if (loading && items.length === 0) {
    return (
      <div className="kk-list">
        {[0, 1, 2].map((idx) => (
          <div key={idx} className="kk-list-row">
            <Skeleton style={{ width: 16, height: 16 }} />
            <Skeleton style={{ width: '54%', height: 16 }} />
            <div className="kk-bar-spacer" />
            <Skeleton style={{ width: 120, height: 24 }} />
          </div>
        ))}
      </div>
    );
  }

  if (items.length === 0) {
    return (
      <EmptyState
        icon={<Inbox size={20} />}
        title={query ? '未找到匹配项目' : queueStatus === 'pending' ? '待确认队列为空' : '暂无记录'}
        actions={
          <>
            <Button size="sm" variant="primary" onClick={onSwitchToBrowse}>浏览收件箱</Button>
            <Button size="sm" variant="secondary" loading={scanning} disabled={engineRunning} onClick={onScanAll}>
              <FolderSearch size={14} aria-hidden="true" />
              扫描全部
            </Button>
            {query ? <Button size="sm" variant="ghost" onClick={onClearQuery}>清除搜索</Button> : null}
          </>
        }
      />
    );
  }

  return (
    <div className="kk-list">
      {selectableIds.length > 0 ? (
        <div className="kk-list-row">
          <input ref={selectAllRef} type="checkbox" checked={allSelected} onChange={onToggleSelectAll} aria-label="全选待确认项目" />
          <span className="kk-bar-meta">{allSelected ? '取消全选' : '全选'} ({selectableIds.length})</span>
          <div className="kk-bar-spacer" />
          {selectedIds.size > 0 ? <Button size="xs" variant="ghost" onClick={onClearSelection}>清空 ({selectedIds.size})</Button> : null}
        </div>
      ) : null}

      {items.map((item) => {
        const norm = normalizeReviewItem(item);
        const draft = getDraftForReview(drafts, item);
        const rowBusy = reviewBusyMap[item.id];
        const isPending = item.status === 'pending';
        const isDismissed = item.status === 'dismissed';
        const checked = selectedIds.has(item.id);
        const suffixInfo = compactSuffixBadge(item.jav_suffix);
        const isExpanded = expandedMap[item.id] ?? isPending;
        const isDir = isTruthyFlag(item.is_dir);
        const statusCls = item.status === 'pending' ? 'is-pending' : item.status === 'approved' ? 'is-approved' : 'is-dismissed';
        const statusText = item.status === 'pending' ? '待确认' : item.status === 'approved' ? '已批准' : '已忽略';

        return (
          <Fragment key={item.id}>
            <div data-testid="inbox-row" className={`kk-list-row${checked ? ' is-active' : ''}${isDismissed ? ' is-dim' : ''}`}>
              {isPending ? (
                <input type="checkbox" checked={checked} onChange={() => onToggleSelect(item.id)} aria-label={`选择 ${item.source_name}`} />
              ) : null}

              <button
                type="button"
                className="icon-button kk-btn-xs"
                aria-expanded={isExpanded}
                aria-label={isExpanded ? '收起预览' : '展开预览'}
                onClick={() => onSetExpanded(item.id, !isExpanded)}
              >
                {isExpanded ? <ChevronDown size={14} aria-hidden="true" /> : <ChevronRight size={14} aria-hidden="true" />}
              </button>

              <EntryTypeChip isDir={isDir} mediaType={norm.effectiveType} />

              <span className="inbox-row-title kk-truncate" title={item.source_name}>{item.source_name}</span>

              <Badge
                variant={norm.effectiveType === 'jav' ? (norm.effectiveNumber ? 'coral-solid' : 'coral') : 'brand'}
                className={norm.effectiveNumber ? 'kk-mono' : undefined}
              >
                {norm.effectiveNumber || (norm.effectiveType === 'jav' ? '日区 JAV' : '国产洗名')}
              </Badge>
              {suffixInfo ? (
                <Badge variant={suffixInfo.variant} className="kk-mono">
                  <span title={suffixInfo.title}>{suffixInfo.text}</span>
                </Badge>
              ) : null}
              {norm.partBadges.map((p) => <Badge key={p} variant="info">{p}</Badge>)}

              <span className={`status-dot-label ${statusCls}`}>
                <span className="status-dot" aria-hidden="true" />
                {statusText}
              </span>

              <div className="kk-bar-spacer" />

              <div className="inbox-row-actions">
                {isDismissed ? (
                  <Button size="xs" variant="secondary" loading={rowBusy === 'restore'} disabled={Boolean(rowBusy) || batchBusy} onClick={() => onRestoreOne(item)}>
                    <RotateCcw size={12} aria-hidden="true" />
                    恢复
                  </Button>
                ) : isPending ? (
                  <>
                    <Button
                      size="xs"
                      variant="ghost"
                      loading={rowBusy === 'rescrape'}
                      disabled={Boolean(rowBusy) || batchBusy}
                      onClick={() => {
                        onSetExpanded(item.id, true);
                        onRescrape(item);
                      }}
                    >
                      <RefreshCw size={12} aria-hidden="true" />
                      重刮
                    </Button>
                    <Button size="xs" variant="primary" loading={rowBusy === 'live'} disabled={Boolean(rowBusy) || batchBusy || engineRunning} onClick={() => onLiveApproveOne(item)}>
                      <Check size={12} aria-hidden="true" />
                      入库
                    </Button>
                    <Button size="xs" variant="ghost" loading={rowBusy === 'dismiss'} disabled={Boolean(rowBusy) || batchBusy} onClick={() => onDismissOne(item)}>
                      <X size={12} aria-hidden="true" />
                      忽略
                    </Button>
                  </>
                ) : (
                  <Button size="xs" variant="ghost" onClick={() => onSetExpanded(item.id, !isExpanded)}>
                    <Eye size={12} aria-hidden="true" />
                    {isExpanded ? '收起' : '预览'}
                  </Button>
                )}
              </div>
            </div>

            {isExpanded ? (
              <div className="kk-list-row">
                <InboxPreviewPanel
                  review={item}
                  draft={draft}
                  busyAction={rowBusy}
                  engineRunning={engineRunning}
                  onDraftChange={(patch, fallback) => onDraftChange(item.id, patch, fallback)}
                  onRescrape={(override) => onRescrape(item, override)}
                  onDryRun={() => onDryRunOne(item)}
                  onLiveOrganize={() => onLiveApproveOne(item)}
                  onDismiss={() => onDismissOne(item)}
                  onRestore={() => onRestoreOne(item)}
                />
              </div>
            ) : null}
          </Fragment>
        );
      })}
    </div>
  );
}
