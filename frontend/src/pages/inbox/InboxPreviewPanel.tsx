import {
  AlertTriangle,
  ArrowRight,
  Building2,
  Calendar,
  Check,
  Clock,
  File as FileIcon,
  Film,
  Folder,
  FolderOpen,
  FolderSearch,
  RefreshCw,
  RotateCcw,
  Sparkles,
  TestTube2,
  Trash2,
  Users,
  X,
} from 'lucide-react';
import { CoverThumb } from '../../components/CoverThumb';
import { Badge, Button, IconChip, Skeleton } from '../../components/ui';
import {
  formatBytes,
  formatShortTime,
  normalizeReviewItem,
  routeShortLabel,
  suffixBadgeInfo,
} from '../../lib/format';
import type { InboxEntry, ReviewItem } from '../../types/api';
import { routeBadgeVariant, type ChildCacheEntry, type DraftEdit } from './types';

export function EntryTypeChip({
  isDir,
  mediaType,
}: {
  isDir: boolean;
  mediaType: string;
}) {
  const isJav = mediaType === 'jav';
  if (isDir) {
    return (
      <IconChip
        icon={<Folder size={14} />}
        tone={isJav ? 'coral' : 'brand'}
        size="sm"
      />
    );
  }
  if (isJav) {
    return <IconChip icon={<Film size={14} />} tone="coral" size="sm" />;
  }
  return <IconChip icon={<Sparkles size={14} />} tone="brand" size="sm" />;
}

export function compactSuffixBadge(
  suffix: string | undefined | null,
): { text: string; title: string; variant: 'warn-solid' | 'ok-solid' } | null {
  const upper = (suffix || '').trim().toUpperCase();
  if (!upper) return null;
  if (upper.includes('U') && upper.includes('C')) {
    return { text: '-UC', title: '无码破解 + 中文字幕', variant: 'warn-solid' };
  }
  if (upper.includes('U')) {
    return { text: '-U', title: '无码破解', variant: 'warn-solid' };
  }
  if (upper.includes('C')) {
    return { text: '-C', title: '中文字幕', variant: 'ok-solid' };
  }
  return null;
}

export interface InboxPreviewPanelProps {
  review: ReviewItem;
  draft: DraftEdit;
  busyAction?: string;
  engineRunning: boolean;
  layout?: 'inline' | 'inspector';
  onDraftChange: (patch: Partial<DraftEdit>, fallback: DraftEdit) => void;
  onRescrape: (override?: { provider?: string; movie_id?: string }) => void;
  onDryRun: () => void;
  onLiveOrganize: () => void;
  onDismiss: () => void;
  onRestore?: () => void;
}

export function InboxPreviewPanel({
  review,
  draft,
  busyAction,
  engineRunning,
  layout = 'inline',
  onDraftChange,
  onRescrape,
  onDryRun,
  onLiveOrganize,
  onDismiss,
  onRestore,
}: InboxPreviewPanelProps) {
  const norm = normalizeReviewItem(review);
  const currentKey =
    norm.movie?.provider && norm.movie?.id
      ? `${norm.movie.provider}::${norm.movie.id}`
      : '';
  const suffixInfo = suffixBadgeInfo(review.jav_suffix);
  const isBusy = Boolean(busyAction);
  const isPending = review.status === 'pending';
  const studio = (norm.movie?.maker || norm.movie?.label || '').trim();
  const actors = (norm.movie?.actors ?? []).filter(Boolean);
  const releaseYear = (norm.movie?.release_date || '').trim();
  const isInspector = layout === 'inspector';
  const fallbackTag = norm.effectiveNumber || (norm.effectiveType === 'jav' ? 'JAV' : 'CN');

  const metaSection = (
    <div className="kk-stack">
      {isInspector ? (
        <>
          <div className="cinema-hero-banner">
            <CoverThumb
              provider={norm.effectiveType === 'jav' ? norm.movie?.provider : undefined}
              movieId={norm.effectiveType === 'jav' ? norm.movie?.id : undefined}
              kind="thumb"
              alt={
                norm.effectiveType === 'jav'
                  ? norm.movie?.title || review.source_name
                  : review.source_name
              }
              fallbackLabel={fallbackTag}
            />
            <div className="cinema-hero-overlay">
              <div className="kk-bar-group" style={{ gap: 6 }}>
                <Badge
                  variant={
                    norm.effectiveType === 'jav' ? 'coral-solid' : 'brand-solid'
                  }
                >
                  {norm.effectiveType === 'jav' ? '日区 JAV' : '国产洗名'}
                </Badge>
                {norm.effectiveNumber ? (
                  <Badge variant="neutral" className="kk-mono">
                    {norm.effectiveNumber}
                  </Badge>
                ) : null}
                {suffixInfo ? (
                  <Badge variant={suffixInfo.variant}>{suffixInfo.text}</Badge>
                ) : null}
                {norm.partBadges.map((p) => (
                  <Badge key={p} variant="brand-solid">
                    {p}
                  </Badge>
                ))}
                {norm.movie?.provider ? (
                  <Badge variant="neutral">{norm.movie.provider}</Badge>
                ) : null}
              </div>

              <div className="cinema-hero-title">
                {norm.effectiveType === 'jav'
                  ? norm.movie?.title || '未匹配标题'
                  : review.source_name}
              </div>

              {actors.length > 0 || studio || releaseYear || norm.movie?.runtime ? (
                <div className="cinema-hero-meta">
                  {actors.length > 0 ? (
                    <span className="kk-bar-group" style={{ gap: 4 }}>
                      <Users size={12} aria-hidden="true" />
                      <span>
                        {actors.slice(0, 3).join('、')}
                        {actors.length > 3 ? ` +${actors.length - 3}` : ''}
                      </span>
                    </span>
                  ) : null}
                  {studio ? (
                    <span className="kk-bar-group" style={{ gap: 4 }}>
                      <Building2 size={12} aria-hidden="true" />
                      <span>{studio}</span>
                    </span>
                  ) : null}
                  {releaseYear ? (
                    <span className="kk-bar-group tabular-nums" style={{ gap: 4 }}>
                      <Calendar size={12} aria-hidden="true" />
                      <span>{releaseYear}</span>
                    </span>
                  ) : null}
                  {norm.movie?.runtime ? (
                    <span className="kk-bar-group tabular-nums" style={{ gap: 4 }}>
                      <Clock size={12} aria-hidden="true" />
                      <span>{norm.movie.runtime}m</span>
                    </span>
                  ) : null}
                </div>
              ) : null}
            </div>
          </div>

          {review.reason ? (
            <div>
              <Badge variant="warn">
                <AlertTriangle size={11} aria-hidden="true" />
                {review.reason}
              </Badge>
            </div>
          ) : null}
        </>
      ) : (
        <div className="inbox-preview-head" style={{ flexWrap: 'wrap' }}>
          {norm.effectiveType === 'jav' ? (
            <div
              className="history-poster-media"
              style={{
                width: 156,
                flexShrink: 0,
                borderRadius: 12,
                border: '1px solid var(--line-soft)',
              }}
            >
              <CoverThumb
                provider={norm.movie?.provider}
                movieId={norm.movie?.id}
                kind="thumb"
                alt={norm.movie?.title || review.source_name}
                fallbackLabel={fallbackTag}
              />
            </div>
          ) : (
            <IconChip icon={<Sparkles size={20} />} tone="brand" size="lg" />
          )}

          <div className="kk-stack" style={{ minWidth: 180, flex: '1 1 190px', gap: 8 }}>
            <div className="kk-bar-group">
              <Badge
                variant={
                  norm.effectiveType === 'jav' ? 'coral-solid' : 'brand-solid'
                }
              >
                {norm.effectiveType === 'jav' ? '日区 JAV' : '国产洗名'}
              </Badge>
              {norm.effectiveNumber ? (
                <Badge variant="coral" className="kk-mono">
                  {norm.effectiveNumber}
                </Badge>
              ) : null}
              {suffixInfo ? (
                <Badge variant={suffixInfo.variant}>{suffixInfo.text}</Badge>
              ) : null}
              {norm.partBadges.map((p) => (
                <Badge key={p} variant="info">
                  {p}
                </Badge>
              ))}
              {norm.movie?.provider ? (
                <Badge variant="brand">{norm.movie.provider}</Badge>
              ) : null}
            </div>

            {norm.effectiveType === 'jav' ? (
              <strong className="inbox-row-title">
                {norm.movie?.title || '未匹配标题'}
              </strong>
            ) : null}

            <div className="kk-bar-group">
              {actors.length > 0 ? (
                <Badge variant="neutral">
                  <Users size={11} aria-hidden="true" />
                  {actors.slice(0, 3).join('、')}
                  {actors.length > 3 ? ` +${actors.length - 3}` : ''}
                </Badge>
              ) : null}
              {studio ? (
                <Badge variant="neutral">
                  <Building2 size={11} aria-hidden="true" />
                  {studio}
                </Badge>
              ) : null}
              {releaseYear ? (
                <Badge variant="neutral" className="tabular-nums">
                  <Calendar size={11} aria-hidden="true" />
                  {releaseYear}
                </Badge>
              ) : null}
              {norm.movie?.runtime ? (
                <Badge variant="neutral" className="tabular-nums">
                  <Clock size={11} aria-hidden="true" />
                  {norm.movie.runtime}m
                </Badge>
              ) : null}
            </div>

            {review.reason ? (
              <Badge variant="warn">
                <AlertTriangle size={11} aria-hidden="true" />
                {review.reason}
              </Badge>
            ) : null}
          </div>
        </div>
      )}

      {norm.candidates.length > 0 ? (
        <div
          className="inbox-candidate-strip"
          role="group"
          aria-label="MetaTube 匹配候选"
          style={{
            display: 'flex',
            gap: 8,
            overflowX: 'auto',
            paddingBottom: 2,
          }}
        >
          {norm.candidates.map((cand) => {
            const key = `${cand.provider}::${cand.id}`;
            const isCurrent = key === currentKey;
            return (
              <button
                key={key}
                type="button"
                disabled={isBusy}
                aria-pressed={isCurrent}
                onClick={() =>
                  onRescrape({ provider: cand.provider, movie_id: cand.id })
                }
                className="rule-token-btn"
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  gap: 8,
                  flex: '0 0 auto',
                  maxWidth: 260,
                  textAlign: 'left',
                  padding: 6,
                  borderColor: isCurrent ? 'var(--accent)' : undefined,
                  background: isCurrent ? 'var(--soft)' : undefined,
                }}
              >
                <div
                  className="history-poster-media"
                  style={{
                    width: 72,
                    flexShrink: 0,
                    borderRadius: 6,
                    borderBottom: 0,
                  }}
                >
                  <CoverThumb
                    src={cand.thumb_url || cand.cover_url || undefined}
                    provider={cand.provider}
                    movieId={cand.id}
                    kind="thumb"
                    alt={cand.title || cand.number}
                    fallbackLabel={cand.number || 'JAV'}
                  />
                </div>
                <div
                  style={{
                    minWidth: 0,
                    display: 'grid',
                    gap: 2,
                  }}
                >
                  <div className="kk-bar-group" style={{ gap: 4 }}>
                    <Badge variant={isCurrent ? 'brand-solid' : 'neutral'}>
                      {cand.provider}
                    </Badge>
                    <span className="kk-mono" style={{ fontWeight: 650 }}>
                      {cand.number}
                    </span>
                  </div>
                  <span className="kk-truncate" style={{ fontSize: 11.5 }}>
                    {cand.title}
                  </span>
                </div>
              </button>
            );
          })}
        </div>
      ) : null}

      <div className="inbox-rescrape-bar">
        <select
          value={draft.type}
          disabled={isBusy}
          aria-label="媒体分类"
          className="kk-select"
          onChange={(e) =>
            onDraftChange({ type: e.target.value as 'jav' | 'cn' }, draft)
          }
        >
          <option value="jav">日区 JAV</option>
          <option value="cn">国产洗名</option>
        </select>
        <input
          type="text"
          value={draft.number}
          disabled={isBusy}
          onChange={(e) => onDraftChange({ number: e.target.value }, draft)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && !isBusy) onRescrape();
          }}
          placeholder={draft.type === 'jav' ? '番号，如 ABP-123' : '标题关键字'}
          aria-label="手动番号或关键字"
          className="kk-input kk-mono"
          style={{ flex: '1 1 140px', width: 'auto' }}
        />
        <Button
          size="sm"
          variant="secondary"
          loading={busyAction === 'rescrape'}
          disabled={isBusy}
          onClick={() => onRescrape()}
        >
          <RefreshCw size={12} aria-hidden="true" />
          重刮
        </Button>
      </div>
    </div>
  );

  const filesAndActionsSection = (
    <div className="kk-stack">
      <div className="inbox-preview-files">
        <div className="kk-file-pill kk-bar-group kk-mono">
          <ArrowRight size={13} aria-hidden="true" />
          <span className="kk-truncate" title={review.preview_target_dir}>
            {review.preview_target_dir || '—'}
          </span>
        </div>

        {norm.previewFiles.length > 0 ? (
          <div className="kk-file-list">
            {norm.previewFiles.map((pf, idx) => (
              <div key={`${pf}-${idx}`} className="kk-file-pill kk-mono">
                {pf}
              </div>
            ))}
          </div>
        ) : norm.files.length > 0 ? (
          <div className="kk-file-list">
            {norm.files.slice(0, 6).map((f, idx) => (
              <div key={`${f.name}-${idx}`} className="kk-file-pill kk-bar">
                <span className="kk-truncate">{f.name}</span>
                <span className="kk-bar-meta tabular-nums">
                  {formatBytes(f.size)}
                </span>
              </div>
            ))}
          </div>
        ) : null}
      </div>

      {norm.deletedFiles.length > 0 ? (
        <div className="kk-file-list">
          <div className="kk-bar-group">
            <Badge variant="danger">
              <Trash2 size={11} aria-hidden="true" />
              清理 ({norm.deletedFiles.length})
            </Badge>
          </div>
          {norm.deletedFiles.map((df, idx) => (
            <div key={`${df}-${idx}`} className="kk-file-pill kk-mono">
              {df}
            </div>
          ))}
        </div>
      ) : null}

      <div className="kk-bar-group">
        {isPending ? (
          <>
            <Button
              size={isInspector ? 'sm' : 'xs'}
              variant="secondary"
              loading={busyAction === 'dry'}
              disabled={isBusy || engineRunning}
              onClick={onDryRun}
            >
              <TestTube2 size={13} aria-hidden="true" />
              干跑
            </Button>
            <Button
              size={isInspector ? 'sm' : 'xs'}
              variant="primary"
              loading={busyAction === 'live'}
              disabled={isBusy || engineRunning}
              onClick={onLiveOrganize}
            >
              <Check size={13} aria-hidden="true" />
              正式入库
            </Button>
            <Button
              size={isInspector ? 'sm' : 'xs'}
              variant="ghost"
              loading={busyAction === 'dismiss'}
              disabled={isBusy}
              onClick={onDismiss}
            >
              <X size={13} aria-hidden="true" />
              忽略
            </Button>
          </>
        ) : review.status === 'dismissed' && onRestore ? (
          <Button
            size={isInspector ? 'sm' : 'xs'}
            variant="secondary"
            loading={busyAction === 'restore'}
            disabled={isBusy}
            onClick={onRestore}
          >
            <RotateCcw size={13} aria-hidden="true" />
            恢复待确认
          </Button>
        ) : null}
      </div>
    </div>
  );

  if (isInspector) {
    return (
      <div className="kk-stack" style={{ gap: 14 }}>
        {metaSection}
        {filesAndActionsSection}
      </div>
    );
  }

  return (
    <div className="inbox-preview-panel" style={{ flex: 1, marginTop: 0 }}>
      <div className="kk-split-2">
        {metaSection}
        {filesAndActionsSection}
      </div>
    </div>
  );
}

export interface InboxUnscrapedInspectorProps {
  entry: InboxEntry;
  draft: DraftEdit;
  busyAction?: string;
  engineRunning: boolean;
  childState?: ChildCacheEntry;
  onDraftChange: (patch: Partial<DraftEdit>, fallback: DraftEdit) => void;
  onPrepare: () => void;
  onDryRun: () => void;
  onLiveOrganize: () => void;
  onDismiss: () => void;
  onRestore: () => void;
  onInspectChildren?: (entry: InboxEntry) => void;
}

export function InboxUnscrapedInspector({
  entry,
  draft,
  busyAction,
  engineRunning,
  childState,
  onDraftChange,
  onPrepare,
  onDryRun,
  onLiveOrganize,
  onDismiss,
  onRestore,
  onInspectChildren,
}: InboxUnscrapedInspectorProps) {
  const isBusy = Boolean(busyAction);
  const isJav = entry.guess_type === 'jav';
  const isDismissed = entry.review_status === 'dismissed';
  const guessSuffix = compactSuffixBadge(entry.guess_suffix);
  const guessLabel = entry.guess_number || (isJav ? 'JAV' : 'CN');
  const routeTone = routeBadgeVariant(entry.route_hint);
  const overlayRouteVariant =
    routeTone === 'coral'
      ? 'coral-solid'
      : routeTone === 'brand'
        ? 'brand-solid'
        : 'neutral';

  return (
    <div className="kk-stack" style={{ gap: 14 }}>
      <div className="cinema-hero-banner">
        <CoverThumb alt={entry.source_name} fallbackLabel={guessLabel} />
        <div className="cinema-hero-overlay">
          <div className="kk-bar-group" style={{ gap: 6 }}>
            <Badge variant={overlayRouteVariant}>
              {routeShortLabel(entry.route_hint)}
            </Badge>
            <Badge variant={isJav ? 'coral-solid' : 'brand-solid'}>
              {isJav ? '日区 JAV' : '国产洗名'}
            </Badge>
            {entry.guess_number ? (
              <Badge variant="neutral" className="kk-mono">
                {entry.guess_number}
              </Badge>
            ) : null}
            {guessSuffix ? (
              <Badge variant={guessSuffix.variant} className="kk-mono">
                <span title={guessSuffix.title}>{guessSuffix.text}</span>
              </Badge>
            ) : null}
            <Badge variant="neutral">
              {entry.is_dir ? '文件夹' : formatBytes(entry.size)}
            </Badge>
            {entry.settling ? (
              <Badge variant="warn-solid">
                <Clock size={11} aria-hidden="true" />
                静置中
              </Badge>
            ) : null}
          </div>

          <div className="cinema-hero-title">
            {entry.guess_clean_title || entry.source_name}
          </div>

          <div className="cinema-hero-meta">
            <span className="kk-truncate" title={entry.source_name}>
              {entry.source_name}
            </span>
            {entry.mtime > 0 ? (
              <span className="tabular-nums">· {formatShortTime(entry.mtime)}</span>
            ) : null}
          </div>
        </div>
      </div>

      <div className="inbox-preview-files">
        <div className="kk-file-pill kk-bar-group kk-mono" title={entry.inbox_ref}>
          <Folder size={13} aria-hidden="true" />
          <span className="kk-truncate">{entry.inbox_ref || '—'}</span>
        </div>

        {entry.is_dir ? (
          childState?.loading ? (
            <Skeleton style={{ height: 28, width: '75%' }} />
          ) : childState?.error ? (
            <div className="kk-bar-group">
              <span className="kk-bar-meta">{childState.error}</span>
              {onInspectChildren ? (
                <Button size="xs" variant="secondary" onClick={() => onInspectChildren(entry)}>
                  重试
                </Button>
              ) : null}
            </div>
          ) : childState ? (
            childState.items.length === 0 ? (
              <span className="kk-bar-meta">空目录</span>
            ) : (
              <div className="kk-file-list">
                {childState.items.slice(0, 6).map((child) => (
                  <div key={child.id || child.name} className="kk-file-pill kk-bar">
                    <span className="kk-bar-group" style={{ minWidth: 0, flexWrap: 'nowrap' }}>
                      {child.is_dir ? (
                        <Folder size={13} aria-hidden="true" />
                      ) : (
                        <FileIcon size={13} aria-hidden="true" />
                      )}
                      <span className="kk-truncate">{child.name}</span>
                    </span>
                    <span className="kk-bar-meta tabular-nums">
                      {child.is_dir ? '目录' : formatBytes(child.size)}
                    </span>
                  </div>
                ))}
              </div>
            )
          ) : onInspectChildren ? (
            <div>
              <Button size="xs" variant="ghost" onClick={() => onInspectChildren(entry)}>
                <FolderOpen size={12} aria-hidden="true" />
                读取目录内容
              </Button>
            </div>
          ) : null
        ) : null}
      </div>

      <div className="inbox-rescrape-bar">
        <select
          value={draft.type}
          disabled={isBusy}
          aria-label="媒体分类"
          className="kk-select"
          onChange={(e) =>
            onDraftChange({ type: e.target.value as 'jav' | 'cn' }, draft)
          }
        >
          <option value="jav">日区 JAV</option>
          <option value="cn">国产洗名</option>
        </select>
        <input
          type="text"
          value={draft.number}
          disabled={isBusy}
          onChange={(e) => onDraftChange({ number: e.target.value }, draft)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && !isBusy && !isDismissed) onPrepare();
          }}
          placeholder={draft.type === 'jav' ? '番号，如 ABP-123' : '标题关键字'}
          aria-label="手动番号或关键字"
          className="kk-input kk-mono"
          style={{ flex: '1 1 140px', width: 'auto' }}
        />
      </div>

      <div className="kk-bar-group">
        {isDismissed ? (
          <Button
            size="sm"
            variant="secondary"
            loading={busyAction === 'restore'}
            disabled={isBusy}
            onClick={onRestore}
          >
            <RotateCcw size={13} aria-hidden="true" />
            恢复待确认
          </Button>
        ) : (
          <>
            <Button
              size="sm"
              variant="primary"
              loading={busyAction === 'prepare'}
              disabled={isBusy}
              onClick={onPrepare}
            >
              <FolderSearch size={13} aria-hidden="true" />
              刮削预览
            </Button>
            <Button
              size="sm"
              variant="secondary"
              loading={busyAction === 'dry'}
              disabled={isBusy || engineRunning}
              onClick={onDryRun}
            >
              <TestTube2 size={13} aria-hidden="true" />
              干跑
            </Button>
            <Button
              size="sm"
              variant="secondary"
              loading={busyAction === 'live'}
              disabled={isBusy || engineRunning}
              onClick={onLiveOrganize}
            >
              <Check size={13} aria-hidden="true" />
              正式入库
            </Button>
            <Button
              size="sm"
              variant="ghost"
              loading={busyAction === 'dismiss'}
              disabled={isBusy}
              onClick={onDismiss}
            >
              <X size={13} aria-hidden="true" />
              忽略
            </Button>
          </>
        )}
      </div>
    </div>
  );
}
