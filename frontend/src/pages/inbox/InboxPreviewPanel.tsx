import {
  AlertTriangle,
  ArrowRight,
  Building2,
  Calendar,
  Check,
  Clock,
  Film,
  Folder,
  RefreshCw,
  RotateCcw,
  Sparkles,
  TestTube2,
  Trash2,
  Users,
  X,
} from 'lucide-react';
import { CoverThumb } from '../../components/CoverThumb';
import { Badge, Button, IconChip } from '../../components/ui';
import { formatBytes, normalizeReviewItem, suffixBadgeInfo } from '../../lib/format';
import type { ReviewItem } from '../../types/api';
import type { DraftEdit } from './types';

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

  return (
    <div className="inbox-preview-panel" style={{ flex: 1, marginTop: 0 }}>
      <div className="kk-split-2">
        <div className="kk-stack">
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
                />
              </div>
            ) : (
              <IconChip icon={<Sparkles size={20} />} tone="brand" size="lg" />
            )}

            <div className="kk-stack" style={{ minWidth: 180, flex: '1 1 200px', gap: 8 }}>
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
              style={{ flex: '1 1 160px', width: 'auto' }}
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
                  size="xs"
                  variant="secondary"
                  loading={busyAction === 'dry'}
                  disabled={isBusy || engineRunning}
                  onClick={onDryRun}
                >
                  <TestTube2 size={13} aria-hidden="true" />
                  干跑
                </Button>
                <Button
                  size="xs"
                  variant="primary"
                  loading={busyAction === 'live'}
                  disabled={isBusy || engineRunning}
                  onClick={onLiveOrganize}
                >
                  <Check size={13} aria-hidden="true" />
                  正式入库
                </Button>
                <Button
                  size="xs"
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
                size="xs"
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
      </div>
    </div>
  );
}
