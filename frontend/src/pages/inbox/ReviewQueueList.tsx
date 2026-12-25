import { useCallback, useEffect, useRef, useState, type RefObject } from 'react';
import { ArrowUp, Crosshair, Inbox } from 'lucide-react';
import { Badge, Button, EmptyState, Skeleton } from '../../components/ui';
import { formatRouteLabel, useCategories } from '../../lib/categories';
import { formatBytes, isTruthyFlag, normalizeReviewItem } from '../../lib/format';
import type { ReviewItem } from '../../types/api';
import { compactSuffixBadge } from './InboxPreviewPanel';
import { CoverArt } from './shared';
import {
  categorizeReviewFiles,
  computeReviewConfidence,
  isNumberScrapeCategory,
  parseReviewScrapedExtras,
  type QueueStatusFilter,
} from './types';

export interface ReviewQueueListProps {
  loading: boolean;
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
  onSelectReview: (id: number, reveal?: boolean) => void;
  onSwitchToBrowse: () => void;
  onClearQuery: () => void;
  onResetFilters?: () => void;
  onToggleSelectAll: () => void;
  onToggleSelect: (id: number) => void;
  onClearSelection: () => void;
  onLiveApproveOne: (item: ReviewItem) => void;
  onDismissOne: (item: ReviewItem) => void;
  onRestoreOne: (item: ReviewItem) => void;
}

export function ReviewQueueList(props: ReviewQueueListProps) {
  const {
    loading,
    items,
    selectableIds,
    queueStatus,
    query,
    typeFiltered,
    activeId,
    selectedIds,
    allSelected,
    selectAllRef,
    reviewBusyMap,
    batchBusy,
    onSelectReview,
    onSwitchToBrowse,
    onClearQuery,
    onResetFilters,
    onToggleSelectAll,
    onToggleSelect,
    onClearSelection,
    onRestoreOne,
  } = props;
  const { categories, getMeta } = useCategories();
  const scrollContainerRef = useRef<HTMLDivElement | null>(null);
  const [showBackToTop, setShowBackToTop] = useState(false);
  const [activeOutOfView, setActiveOutOfView] = useState(false);

  const syncScrollIndicators = useCallback(() => {
    const el = scrollContainerRef.current;
    if (!el) {
      setShowBackToTop(false);
      setActiveOutOfView(false);
      return;
    }
    const nextBackToTop = el.scrollTop > 240;
    setShowBackToTop((prev) => (prev === nextBackToTop ? prev : nextBackToTop));

    if (items.length >= 20 && activeId !== null) {
      const activeEl = el.querySelector<HTMLElement>(`[data-review-id="${activeId}"]`);
      if (activeEl) {
        const top = activeEl.offsetTop;
        const bottom = top + activeEl.offsetHeight;
        const viewTop = el.scrollTop;
        const viewBottom = viewTop + el.clientHeight;
        const out = bottom < viewTop + 12 || top > viewBottom - 12;
        setActiveOutOfView((prev) => (prev === out ? prev : out));
      } else {
        setActiveOutOfView(false);
      }
    } else {
      setActiveOutOfView(false);
    }
  }, [items.length, activeId]);

  useEffect(() => {
    syncScrollIndicators();
  }, [syncScrollIndicators, items]);

  const scrollToTop = () => {
    scrollContainerRef.current?.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const scrollToActive = () => {
    if (activeId === null) return;
    const activeEl = scrollContainerRef.current?.querySelector<HTMLElement>(
      `[data-review-id="${activeId}"]`,
    );
    activeEl?.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
  };

  if (loading && items.length === 0) {
    return (
      <div className="stitch-review-queue-col">
        {[0, 1, 2].map((idx) => (
          <div key={idx} className="stitch-review-card">
            <Skeleton size="row" width="80" />
            <Skeleton size="sm" width="55" />
          </div>
        ))}
      </div>
    );
  }

  if (items.length === 0) {
    return (
      <div className="stitch-card stitch-card-pad">
        <EmptyState
          compact
          icon={<Inbox size={20} />}
          title={
            query || typeFiltered
              ? '未找到匹配项目'
              : queueStatus === 'pending'
                ? '暂无待确认项目'
                : '暂无记录'
          }
          actions={
            <>
              <Button size="sm" variant="primary" onClick={onSwitchToBrowse}>
                查看收件箱
              </Button>
              {query || typeFiltered ? (
                <Button size="sm" variant="ghost" onClick={onResetFilters ?? onClearQuery}>
                  {query && !typeFiltered ? '清除搜索' : '重置筛选'}
                </Button>
              ) : null}
            </>
          }
        />
      </div>
    );
  }

  const showToolbar = selectableIds.length > 0 || showBackToTop || activeOutOfView;

  return (
    <div className="stitch-review-queue-col">
      {showToolbar ? (
        <div className="stitch-review-queue-toolbar">
          {selectableIds.length > 0 ? (
            <label className="u-flex u-items-center u-gap-2 u-pointer">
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
          ) : (
            <span className="t-meta tnum">共 {items.length} 条</span>
          )}
          <div className="u-flex u-items-center u-gap-1">
            {selectedIds.size > 0 ? (
              <Button size="xs" variant="ghost" onClick={onClearSelection}>
                清空已选 ({selectedIds.size})
              </Button>
            ) : null}
            {activeOutOfView && items.length >= 20 ? (
              <Button
                size="xs"
                variant="ghost"
                title="定位当前选中条目"
                onClick={scrollToActive}
              >
                <Crosshair size={13} aria-hidden="true" />
                定位
              </Button>
            ) : null}
            {showBackToTop ? (
              <Button
                size="xs"
                variant="ghost"
                title="回到列表顶部"
                onClick={scrollToTop}
              >
                <ArrowUp size={13} aria-hidden="true" />
                顶部
              </Button>
            ) : null}
          </div>
        </div>
      ) : null}

      <div
        ref={scrollContainerRef}
        className="stitch-review-queue-scroll"
        onScroll={syncScrollIndicators}
      >
      {items.map((item) => {
        const norm = normalizeReviewItem(item);
        const extras = parseReviewScrapedExtras(item);
        const filesMeta = categorizeReviewFiles(item);
        const meta = getMeta(norm.effectiveType);
        const isNumberScrape = isNumberScrapeCategory(meta);
        const rowBusy = reviewBusyMap[item.id];
        const isPending = item.status === 'pending';
        const isDismissed = item.status === 'dismissed';
        const isDir = isTruthyFlag(item.is_dir);
        const suffix = isNumberScrape ? compactSuffixBadge(item.jav_suffix) : null;
        const size = norm.files.reduce((sum, f) => sum + (f.size ?? 0), 0);
        const conf = computeReviewConfidence(item);
        const isSelected = item.id === activeId;
        const busy = Boolean(rowBusy) || batchBusy;
        const matchedTitle = norm.movie?.title?.trim() || '';
        const thumbSrc =
          extras.posterUrl ||
          extras.hdPosterUrl ||
          norm.movie?.thumb_url ||
          norm.movie?.cover_url ||
          undefined;
        const showThumb = Boolean(thumbSrc || (norm.movie?.provider && norm.movie?.id));

        return (
          <div
            key={item.id}
            role="option"
            tabIndex={0}
            aria-selected={isSelected}
            data-testid="inbox-row"
            data-review-id={item.id}
            className={`stitch-review-card${isSelected ? ' is-selected' : ''}${
              isDismissed ? ' is-dim' : ''
            }`}
            onClick={() => onSelectReview(item.id, true)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault();
                onSelectReview(item.id, true);
              }
            }}
          >
            <div className="stitch-review-card-top">
              <div className="stitch-review-card-lead">
                {isPending ? (
                  <input
                    type="checkbox"
                    checked={selectedIds.has(item.id)}
                    onClick={(e) => e.stopPropagation()}
                    onChange={() => onToggleSelect(item.id)}
                    aria-label={`选择 ${item.source_name}`}
                  />
                ) : null}
                {showThumb ? (
                  <div className="prism-review-thumb" aria-hidden="true">
                    <CoverArt
                      variant="thumb"
                      miniVeil
                      src={thumbSrc}
                      provider={norm.movie?.provider}
                      movieId={norm.movie?.id}
                      kind="thumb"
                      code={norm.effectiveNumber || meta.name}
                      seed={norm.effectiveNumber || matchedTitle || item.source_name}
                      alt={matchedTitle || item.source_name}
                    />
                  </div>
                ) : null}
                <div className="u-grid u-gap-1 u-min-w-0 u-flex-1">
                  <div className="stitch-review-card-title" title={item.source_name}>
                    {item.source_name}
                  </div>
                  {matchedTitle ? (
                    <div
                      className="t-meta trunc"
                      title={
                        extras.originalTitle && extras.originalTitle !== matchedTitle
                          ? `${matchedTitle}（原题：${extras.originalTitle}）`
                          : matchedTitle
                      }
                    >
                      {matchedTitle}
                    </div>
                  ) : null}
                  {norm.effectiveNumber ||
                  suffix ||
                  norm.partBadges.length > 0 ||
                  norm.movie?.provider ||
                  extras.hasConflict ||
                  extras.warnings.length > 0 ||
                  extras.lockedFields.length > 0 ||
                  filesMeta.protectedFiles.length > 0 ? (
                    <div className="u-flex u-items-center u-gap-1 u-wrap">
                      {norm.effectiveNumber ? (
                        <span className="badge mono">{norm.effectiveNumber}</span>
                      ) : null}
                      {suffix ? (
                        <Badge variant={suffix.variant} className="mono">
                          <span title={suffix.title}>{suffix.text}</span>
                        </Badge>
                      ) : null}
                      {norm.movie?.provider ? (
                        <Badge variant="brand" className="mono">
                          {norm.movie.provider}
                        </Badge>
                      ) : null}
                      {norm.partBadges.map((p) => (
                        <Badge key={p} variant="brand">
                          {p}
                        </Badge>
                      ))}
                      {extras.hasConflict ? (
                        <Badge variant="danger">候选冲突</Badge>
                      ) : null}
                      {extras.warnings.length > 0 ? (
                        <Badge variant="warn">告警 {extras.warnings.length}</Badge>
                      ) : null}
                      {extras.lockedFields.length > 0 ? (
                        <Badge variant="neutral">锁定 {extras.lockedFields.length}</Badge>
                      ) : null}
                      {filesMeta.protectedFiles.length > 0 ? (
                        <Badge variant="warn">受保护文件 {filesMeta.protectedFiles.length}</Badge>
                      ) : null}
                    </div>
                  ) : null}
                </div>
              </div>

              {!(isPending && !norm.movie && conf.text === '待确认') ? (
                <span className={`stitch-pill is-${conf.tone} tnum`}>{conf.text}</span>
              ) : null}
            </div>

            <div className="stitch-review-card-foot">
              <span className="u-flex u-items-center u-gap-2 u-min-w-0">
                <span
                  className="stitch-review-route-dot"
                  style={{ background: meta.colorMeta.dot }}
                  aria-hidden="true"
                />
                <span className="trunc">
                  {formatRouteLabel(categories, item.route_hint)}
                  {meta.id && meta.id !== item.route_hint ? ` · ${meta.name}` : ''}
                  {item.reason ? ` · ${item.reason}` : ''}
                </span>
              </span>

              <div className="u-flex u-items-center u-gap-2 u-shrink-0" onClick={(e) => e.stopPropagation()}>
                <span className="u-ink-2">
                  {size > 0 ? formatBytes(size) : isDir ? '文件夹' : '—'}
                </span>
                {isDismissed ? (
                  <Button
                    size="sm"
                    loading={rowBusy === 'restore'}
                    disabled={busy}
                    onClick={() => onRestoreOne(item)}
                  >
                    恢复
                  </Button>
                ) : null}
              </div>
            </div>
          </div>
        );
      })}
      </div>
    </div>
  );
}
