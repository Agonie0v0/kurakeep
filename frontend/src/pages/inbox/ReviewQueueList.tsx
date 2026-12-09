import type { RefObject } from 'react';
import { Inbox } from 'lucide-react';
import { Badge, Button, EmptyState, Skeleton } from '../../components/ui';
import { isTruthyFlag, normalizeReviewItem, routeHintLabel, formatBytes } from '../../lib/format';
import type { ReviewItem } from '../../types/api';
import { compactSuffixBadge } from './InboxPreviewPanel';
import { TypeBadge } from './shared';
import type { QueueStatusFilter } from './types';

export interface ReviewQueueListProps {
  loading: boolean;
  scanning: boolean;
  items: ReviewItem[];
  selectableIds: number[];
  queueStatus: QueueStatusFilter;
  query: string;
  typeFiltered: boolean;
  activeId: number | null;
  selectedIds: Set<number>;
  allSelected: boolean;
  selectAllRef: RefObject<HTMLInputElement | null>;
  reviewBusyMap: Record<number, string>;
  batchBusy: boolean;
  engineRunning: boolean;
  onSelectReview: (id: number, reveal?: boolean) => void;
  onSwitchToBrowse: () => void;
  onScanAll: () => void;
  onClearQuery: () => void;
  onToggleSelectAll: () => void;
  onToggleSelect: (id: number) => void;
  onClearSelection: () => void;
  onLiveApproveOne: (item: ReviewItem) => void;
  onDismissOne: (item: ReviewItem) => void;
  onRestoreOne: (item: ReviewItem) => void;
}

const STATUS_TEXT: Record<string, { text: string; cls: string }> = {
  pending: { text: '待确认', cls: 'b-warn' },
  approved: { text: '已批准', cls: 'b-ok' },
  dismissed: { text: '已忽略', cls: '' },
};

export function ReviewQueueList(props: ReviewQueueListProps) {
  const {
    loading, scanning, items, selectableIds, queueStatus, query, typeFiltered,
    activeId, selectedIds, allSelected, selectAllRef, reviewBusyMap, batchBusy, engineRunning,
    onSelectReview, onSwitchToBrowse, onScanAll, onClearQuery, onToggleSelectAll,
    onToggleSelect, onClearSelection, onLiveApproveOne, onDismissOne, onRestoreOne,
  } = props;

  if (loading && items.length === 0) {
    return (
      <div className="list">
        {[0, 1, 2].map((idx) => (
          <div key={idx} className="row">
            <Skeleton style={{ width: '55%', height: '2.25rem' }} />
            <Skeleton style={{ width: '9rem', height: '1.75rem' }} />
          </div>
        ))}
      </div>
    );
  }

  if (items.length === 0) {
    return (
      <div style={{ padding: '1rem' }}>
        <EmptyState
          compact
          icon={<Inbox size={20} />}
          title={
            query || typeFiltered
              ? '未找到匹配项目'
              : queueStatus === 'pending'
                ? '待确认队列为空'
                : '暂无记录'
          }
          actions={
            <>
              <Button size="sm" variant="primary" onClick={onSwitchToBrowse}>
                浏览收件箱
              </Button>
              <Button size="sm" loading={scanning} disabled={engineRunning} onClick={onScanAll}>
                扫描全部
              </Button>
              {query ? (
                <Button size="sm" variant="ghost" onClick={onClearQuery}>
                  清除搜索
                </Button>
              ) : null}
            </>
          }
        />
      </div>
    );
  }

  return (
    <div className="list">
      {selectableIds.length > 0 ? (
        <div className="row" style={{ paddingBlock: '0.5rem' }}>
          <label className="row-lead" style={{ gap: '0.625rem', cursor: 'pointer' }}>
            <input
              ref={selectAllRef}
              type="checkbox"
              checked={allSelected}
              onChange={onToggleSelectAll}
              aria-label="全选待确认项目"
            />
            <span className="t-meta">
              {allSelected ? '取消全选' : '全选'} ({selectableIds.length})
            </span>
          </label>
          {selectedIds.size > 0 ? (
            <Button size="sm" variant="ghost" onClick={onClearSelection}>
              清空选择 ({selectedIds.size})
            </Button>
          ) : null}
        </div>
      ) : null}

      {items.map((item) => {
        const norm = normalizeReviewItem(item);
        const rowBusy = reviewBusyMap[item.id];
        const isPending = item.status === 'pending';
        const isDismissed = item.status === 'dismissed';
        const isDir = isTruthyFlag(item.is_dir);
        const suffix = compactSuffixBadge(item.jav_suffix);
        const size = norm.files.reduce((sum, f) => sum + (f.size ?? 0), 0);
        const statusInfo = STATUS_TEXT[item.status] ?? STATUS_TEXT.dismissed!;
        const sub = [
          routeHintLabel(item.route_hint),
          size > 0 ? formatBytes(size) : isDir ? '文件夹' : '',
          item.reason || statusInfo.text,
        ]
          .filter(Boolean)
          .join(' · ');
        const busy = Boolean(rowBusy) || batchBusy;

        return (
          <div
            key={item.id}
            data-testid="inbox-row"
            className={`row${item.id === activeId ? ' sel' : ''}`}
            style={{ cursor: 'pointer', opacity: isDismissed ? 0.62 : undefined }}
            onClick={() => onSelectReview(item.id)}
          >
            <div className="row-lead" style={{ flex: '1 1 0', gap: '0.625rem' }}>
              {isPending ? (
                <input
                  type="checkbox"
                  checked={selectedIds.has(item.id)}
                  onClick={(e) => e.stopPropagation()}
                  onChange={() => onToggleSelect(item.id)}
                  aria-label={`选择 ${item.source_name}`}
                />
              ) : (
                <span style={{ width: '1rem', flexShrink: 0 }} aria-hidden="true" />
              )}
              <div className="row-main" style={{ flex: 1 }}>
                <div className="row-title">
                  <TypeBadge type={norm.effectiveType} />
                  {norm.effectiveNumber ? (
                    <span className="badge mono">{norm.effectiveNumber}</span>
                  ) : null}
                  {suffix ? (
                    <Badge variant={suffix.variant} className="mono">
                      <span title={suffix.title}>{suffix.text}</span>
                    </Badge>
                  ) : null}
                  {norm.partBadges.map((p) => (
                    <Badge key={p} variant="brand">
                      {p}
                    </Badge>
                  ))}
                  <span className="t-item trunc" title={item.source_name}>
                    {item.source_name}
                  </span>
                </div>
                <div className="t-meta trunc" title={sub}>
                  {sub}
                </div>
              </div>
            </div>

            <div className="row-act" onClick={(e) => e.stopPropagation()}>
              {isDismissed ? (
                <Button
                  size="sm"
                  loading={rowBusy === 'restore'}
                  disabled={busy}
                  onClick={() => onRestoreOne(item)}
                >
                  恢复
                </Button>
              ) : isPending ? (
                <>
                  <Button size="sm" onClick={() => onSelectReview(item.id, true)}>
                    预览
                  </Button>
                  <Button
                    size="sm"
                    variant="primary"
                    loading={rowBusy === 'live'}
                    disabled={busy || engineRunning}
                    onClick={() => onLiveApproveOne(item)}
                  >
                    入库
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    loading={rowBusy === 'dismiss'}
                    disabled={busy}
                    onClick={() => onDismissOne(item)}
                  >
                    忽略
                  </Button>
                </>
              ) : (
                <>
                  <span className={`badge ${statusInfo.cls}`}>{statusInfo.text}</span>
                  <Button size="sm" onClick={() => onSelectReview(item.id, true)}>
                    预览
                  </Button>
                </>
              )}
            </div>
          </div>
        );
      })}
    </div>
  );
}
