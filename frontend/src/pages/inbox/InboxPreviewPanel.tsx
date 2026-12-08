import {
  AlertTriangle,
  ArrowRight,
  Check,
  RefreshCw,
  RotateCcw,
  TestTube2,
  Trash2,
  X,
} from 'lucide-react';
import { CoverThumb } from '../../components/CoverThumb';
import { Badge, Button } from '../../components/ui';
import { formatBytes, normalizeReviewItem, suffixBadgeInfo } from '../../lib/format';
import type { ReviewItem } from '../../types/api';
import type { DraftEdit } from './types';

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
  const currentKey = norm.movie?.provider && norm.movie?.id
    ? `${norm.movie.provider}::${norm.movie.id}`
    : '';
  const suffixInfo = suffixBadgeInfo(review.jav_suffix);
  const isBusy = Boolean(busyAction);
  const isPending = review.status === 'pending';

  return (
    <div className="inbox-preview-panel" style={{ flex: 1, marginTop: 0 }}>
      <div className="kk-split-2">
        <div className="kk-stack">
          <div className="inbox-preview-head">
            {norm.effectiveType === 'jav' ? (
              <CoverThumb provider={norm.movie?.provider} movieId={norm.movie?.id} kind="thumb" />
            ) : null}

            <div className="kk-stack">
              <div className="kk-bar-group">
                <Badge variant={norm.effectiveType === 'jav' ? 'coral-solid' : 'brand-solid'}>
                  {norm.effectiveType === 'jav' ? '日区 JAV' : '国产洗名'}
                </Badge>
                {norm.effectiveNumber ? <Badge variant="coral">{norm.effectiveNumber}</Badge> : null}
                {suffixInfo ? <Badge variant={suffixInfo.variant}>{suffixInfo.text}</Badge> : null}
                {norm.partBadges.map((p) => <Badge key={p} variant="info">{p}</Badge>)}
                {norm.movie?.provider ? <Badge variant="brand">{norm.movie.provider}</Badge> : null}
                {norm.movie?.release_date ? <span className="kk-bar-meta tabular-nums">{norm.movie.release_date}</span> : null}
              </div>

              {norm.effectiveType === 'jav' ? (
                <div>
                  <strong className="inbox-row-title">{norm.movie?.title || '未匹配标题'}</strong>
                  <div className="kk-bar-meta">
                    {norm.movie?.actors?.length ? norm.movie.actors.join('、') : '演员未知'}
                  </div>
                </div>
              ) : null}

              {review.reason ? (
                <Badge variant="warn"><AlertTriangle size={11} aria-hidden="true" />{review.reason}</Badge>
              ) : null}
            </div>
          </div>

          {norm.candidates.length > 0 ? (
            <div className="rule-token-list" role="group" aria-label="MetaTube 匹配候选">
              {norm.candidates.map((cand) => {
                const key = `${cand.provider}::${cand.id}`;
                const isCurrent = key === currentKey;
                return (
                  <button
                    key={key} type="button" disabled={isBusy} aria-pressed={isCurrent}
                    onClick={() => onRescrape({ provider: cand.provider, movie_id: cand.id })}
                    className="rule-token-btn"
                    style={isCurrent ? { borderColor: 'var(--accent)', background: 'var(--soft)', color: 'var(--accent)', fontWeight: 650 } : undefined}
                  >
                    [{cand.provider}] {cand.number} · {cand.title}
                    {cand.actors?.length ? ` (${cand.actors.slice(0, 2).join('/')})` : ''}
                  </button>
                );
              })}
            </div>
          ) : null}

          <div className="inbox-rescrape-bar">
            <select
              value={draft.type} disabled={isBusy} aria-label="媒体分类" className="kk-select"
              onChange={(e) => onDraftChange({ type: e.target.value as 'jav' | 'cn' }, draft)}
            >
              <option value="jav">日区 JAV</option>
              <option value="cn">国产洗名</option>
            </select>
            <input
              type="text" value={draft.number} disabled={isBusy}
              onChange={(e) => onDraftChange({ number: e.target.value }, draft)}
              onKeyDown={(e) => { if (e.key === 'Enter' && !isBusy) onRescrape(); }}
              placeholder={draft.type === 'jav' ? '番号，如 ABP-123' : '标题关键字'}
              aria-label="手动番号或关键字" className="kk-input kk-mono"
              style={{ flex: '1 1 160px', width: 'auto' }}
            />
            <Button size="sm" variant="secondary" loading={busyAction === 'rescrape'} disabled={isBusy} onClick={() => onRescrape()}>
              <RefreshCw size={12} aria-hidden="true" />重刮
            </Button>
          </div>
        </div>

        <div className="kk-stack">
          <div className="inbox-preview-files">
            <div className="kk-bar-group kk-mono">
              <ArrowRight size={13} aria-hidden="true" />
              <span>{review.preview_target_dir || '（暂无预览路径）'}</span>
            </div>

            {norm.previewFiles.length > 0 ? (
              <div className="kk-file-list">
                {norm.previewFiles.map((pf, idx) => (
                  <div key={`${pf}-${idx}`} className="kk-file-pill kk-mono">{pf}</div>
                ))}
              </div>
            ) : norm.files.length > 0 ? (
              <div className="kk-file-list">
                {norm.files.slice(0, 6).map((f, idx) => (
                  <div key={`${f.name}-${idx}`} className="kk-file-pill kk-bar">
                    <span className="kk-truncate">{f.name}</span>
                    <span className="kk-bar-meta tabular-nums">{formatBytes(f.size)}</span>
                  </div>
                ))}
              </div>
            ) : null}
          </div>

          {norm.deletedFiles.length > 0 ? (
            <div className="kk-file-list">
              <div className="kk-bar-group">
                <Badge variant="danger"><Trash2 size={11} aria-hidden="true" />清理垃圾 ({norm.deletedFiles.length})</Badge>
              </div>
              {norm.deletedFiles.map((df, idx) => (
                <div key={`${df}-${idx}`} className="kk-file-pill kk-mono">{df}</div>
              ))}
            </div>
          ) : null}

          <div className="kk-bar-group">
            {isPending ? (
              <>
                <Button size="xs" variant="secondary" loading={busyAction === 'dry'} disabled={isBusy || engineRunning} onClick={onDryRun}>
                  <TestTube2 size={13} aria-hidden="true" />干跑
                </Button>
                <Button size="xs" variant="primary" loading={busyAction === 'live'} disabled={isBusy || engineRunning} onClick={onLiveOrganize}>
                  <Check size={13} aria-hidden="true" />正式入库
                </Button>
                <Button size="xs" variant="ghost" loading={busyAction === 'dismiss'} disabled={isBusy} onClick={onDismiss}>
                  <X size={13} aria-hidden="true" />忽略
                </Button>
              </>
            ) : review.status === 'dismissed' && onRestore ? (
              <Button size="xs" variant="secondary" loading={busyAction === 'restore'} disabled={isBusy} onClick={onRestore}>
                <RotateCcw size={13} aria-hidden="true" />恢复待确认
              </Button>
            ) : null}
          </div>
        </div>
      </div>
    </div>
  );
}
