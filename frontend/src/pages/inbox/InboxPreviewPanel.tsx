import type { CSSProperties, ReactNode } from 'react';
import { Ban, FolderOpen } from 'lucide-react';
import { Badge, Button, Skeleton } from '../../components/ui';
import {
  formatBytes,
  formatShortTime,
  normalizeReviewItem,
  routeHintLabel,
  suffixBadgeInfo,
} from '../../lib/format';
import type { InboxEntry, ReviewItem } from '../../types/api';
import { CoverArt } from './shared';
import type { ChildCacheEntry, DraftEdit } from './types';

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

const FLEX_ROW: CSSProperties = { display: 'flex', gap: '0.5rem' };
const FOOTER: CSSProperties = {
  display: 'flex',
  justifyContent: 'flex-end',
  flexWrap: 'wrap',
  gap: '0.5rem',
  paddingTop: '0.25rem',
};
const BADGE_WRAP: CSSProperties = {
  display: 'flex',
  flexWrap: 'wrap',
  gap: '0.375rem',
  marginTop: '0.25rem',
};

function DraftBar({
  draft,
  disabled,
  onDraftChange,
  onSubmit,
  action,
  isReviewPanel = false,
}: {
  draft: DraftEdit;
  disabled: boolean;
  onDraftChange: (patch: Partial<DraftEdit>, fallback: DraftEdit) => void;
  onSubmit: () => void;
  action: ReactNode;
  isReviewPanel?: boolean;
}) {
  const isCn = draft.type === 'cn';
  return (
    <div style={{ display: 'grid', gap: '0.375rem' }}>
      <div style={FLEX_ROW}>
        <select
          className="input"
          style={{ width: '7.5rem', flexShrink: 0 }}
          value={draft.type}
          disabled={disabled}
          aria-label="媒体分类"
          onChange={(e) => onDraftChange({ type: e.target.value as 'jav' | 'cn' }, draft)}
        >
          <option value="jav">日区 JAV</option>
          <option value="cn">国产</option>
        </select>
        {isCn ? (
          <input
            className="input"
            style={{ flex: 1 }}
            type="text"
            value={draft.title}
            disabled={disabled}
            placeholder="手动输入国产归档标题"
            aria-label="国产手动标题"
            onChange={(e) => onDraftChange({ title: e.target.value }, draft)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !disabled) onSubmit();
            }}
          />
        ) : (
          <input
            className="input mono"
            style={{ flex: 1 }}
            type="text"
            value={draft.number}
            disabled={disabled}
            placeholder="手动输入番号，如 ABP-123"
            aria-label="手动番号"
            onChange={(e) => onDraftChange({ number: e.target.value }, draft)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !disabled) onSubmit();
            }}
          />
        )}
        {action}
      </div>
      {isReviewPanel && isCn ? (
        <span className="t-meta">
          应用标题更新归档预览；批准入库后，手动删减的垃圾词将自动沉淀至「修正学习建议」。
        </span>
      ) : null}
    </div>
  );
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
  onBlockSource?: () => void;
  onRestore?: () => void;
}

/** 核验面板主体：封面横幅 / 候选卡片 / 类型+番号+重刮 / 目标目录 / 底部操作 */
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
  onBlockSource,
  onRestore,
}: InboxPreviewPanelProps) {
  const norm = normalizeReviewItem(review);
  const currentKey =
    norm.movie?.provider && norm.movie?.id ? `${norm.movie.provider}::${norm.movie.id}` : '';
  const suffixInfo = suffixBadgeInfo(review.jav_suffix);
  const isBusy = Boolean(busyAction);
  const isPending = review.status === 'pending';
  const isJav = norm.effectiveType === 'jav';
  const movie = norm.movie;
  const actors = (movie?.actors ?? []).filter(Boolean);
  const studio = (movie?.maker || movie?.label || '').trim();
  const totalSize = norm.files.reduce((sum, f) => sum + (f.size ?? 0), 0);
  const metaLine = [
    actors.length > 0
      ? `${actors.slice(0, 3).join('、')}${actors.length > 3 ? ` +${actors.length - 3}` : ''}`
      : '',
    studio,
    (movie?.release_date || '').trim(),
    movie?.runtime ? `${movie.runtime} 分钟` : '',
  ]
    .filter(Boolean)
    .join(' · ');
  const targetFiles = norm.previewFiles.length > 0 ? norm.previewFiles : norm.files.map((f) => f.name);

  return (
    <div className="panel-body">
      <CoverArt
        variant="banner"
        provider={isJav ? movie?.provider : undefined}
        movieId={isJav ? movie?.id : undefined}
        kind="thumb"
        code={norm.effectiveNumber || (isJav ? '待识别' : '国产清洗')}
        seed={norm.effectiveNumber || review.source_name}
        alt={movie?.title || review.source_name}
        top={
          <>
            <span className="chip-on-art">{routeHintLabel(review.route_hint)}</span>
            {totalSize > 0 ? <span className="chip-on-art">{formatBytes(totalSize)}</span> : null}
          </>
        }
      />

      <div style={{ display: 'grid', gap: '0.375rem', minWidth: 0 }}>
        <div className="row-title" style={{ flexWrap: 'wrap' }}>
          {suffixInfo ? <Badge variant={suffixInfo.variant}>{suffixInfo.text}</Badge> : null}
          {norm.partBadges.map((p) => (
            <Badge key={p} variant="brand">
              {p}
            </Badge>
          ))}
          {review.reason ? <Badge variant="warn">{review.reason}</Badge> : null}
        </div>
        <div className="t-item" style={{ wordBreak: 'break-word' }}>
          {isJav ? movie?.title || '未匹配标题' : review.source_name}
        </div>
        {metaLine ? <div className="t-meta">{metaLine}</div> : null}
        <div className="t-meta mono trunc" title={review.source_name}>
          {review.source_name}
        </div>
      </div>

      {norm.candidates.length > 0 ? (
        <div style={{ display: 'grid', gap: '0.5rem' }}>
          <span className="t-label">MetaTube 候选源（点击切换）</span>
          <div
            role="group"
            aria-label="MetaTube 匹配候选"
            style={{
              display: 'grid',
              gridTemplateColumns: 'repeat(auto-fit, minmax(11rem, 1fr))',
              gap: '0.5rem',
            }}
          >
            {norm.candidates.map((cand) => {
              const key = `${cand.provider}::${cand.id}`;
              const isCurrent = key === currentKey;
              return (
                <button
                  key={key}
                  type="button"
                  className="kv"
                  disabled={isBusy}
                  aria-pressed={isCurrent}
                  style={{
                    textAlign: 'left',
                    ...(isCurrent
                      ? { outline: '1.5px solid var(--accent-line)', background: 'var(--accent-soft)' }
                      : null),
                  }}
                  onClick={() => onRescrape({ provider: cand.provider, movie_id: cand.id })}
                >
                  <div style={{ display: 'flex', justifyContent: 'space-between', gap: '0.5rem' }}>
                    <span className="badge b-accent">{cand.provider}</span>
                    <span className="mono t-meta">
                      {cand.score !== undefined && cand.score !== null
                        ? Number(cand.score).toFixed(1)
                        : cand.number}
                    </span>
                  </div>
                  <span className="t-item trunc" title={cand.title}>
                    {cand.title || cand.number}
                  </span>
                  <span className="t-meta trunc">
                    {[(cand.actors ?? []).slice(0, 2).join('、'), cand.release_date]
                      .filter(Boolean)
                      .join(' · ') || cand.number}
                  </span>
                </button>
              );
            })}
          </div>
        </div>
      ) : null}

      <DraftBar
        draft={draft}
        disabled={isBusy}
        onDraftChange={onDraftChange}
        onSubmit={() => onRescrape()}
        isReviewPanel
        action={
          <Button
            variant={draft.type === 'cn' ? 'primary' : 'secondary'}
            loading={busyAction === 'rescrape'}
            disabled={isBusy}
            onClick={() => onRescrape()}
          >
            {draft.type === 'cn' ? '应用标题' : '重刮'}
          </Button>
        }
      />

      <div className="kv">
        <span className="t-label">目标目录</span>
        <span className="kv-v mono">{review.preview_target_dir || '—'}</span>
        {targetFiles.length > 0 ? (
          <div style={BADGE_WRAP}>
            {targetFiles.slice(0, 8).map((f, idx) => (
              <span className="badge mono" key={`${f}-${idx}`} title={f} style={{ maxWidth: '100%' }}>
                <span className="trunc">{f}</span>
              </span>
            ))}
            {targetFiles.length > 8 ? (
              <span className="badge">+{targetFiles.length - 8}</span>
            ) : null}
          </div>
        ) : null}
        {norm.deletedFiles.length > 0 ? (
          <div style={BADGE_WRAP}>
            <span className="badge b-danger">清理 {norm.deletedFiles.length}</span>
            {norm.deletedFiles.slice(0, 4).map((f, idx) => (
              <span className="badge mono" key={`${f}-${idx}`} title={f} style={{ maxWidth: '100%' }}>
                <span className="trunc">{f}</span>
              </span>
            ))}
          </div>
        ) : null}
      </div>

      <div style={FOOTER}>
        {isPending ? (
          <>
            <Button loading={busyAction === 'dry'} disabled={isBusy || engineRunning} onClick={onDryRun}>
              干跑
            </Button>
            <Button
              className="btn-danger"
              loading={busyAction === 'dismiss'}
              disabled={isBusy}
              onClick={onDismiss}
            >
              忽略
            </Button>
            {onBlockSource ? (
              <Button
                className="btn-danger"
                loading={busyAction === 'block'}
                disabled={isBusy}
                onClick={onBlockSource}
              >
                <Ban size={13} aria-hidden="true" />
                忽略并拉黑来源
              </Button>
            ) : null}
            <Button
              variant="primary"
              loading={busyAction === 'live'}
              disabled={isBusy || engineRunning}
              onClick={onLiveOrganize}
            >
              批准入库
            </Button>
          </>
        ) : review.status === 'dismissed' && onRestore ? (
          <Button loading={busyAction === 'restore'} disabled={isBusy} onClick={onRestore}>
            恢复待确认
          </Button>
        ) : null}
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

/** 尚未刮削的收件箱条目：同款核验版式，主操作为「刮削预览」 */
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
  const code = entry.guess_number || (isJav ? '待识别' : '待洗名');

  return (
    <div className="panel-body">
      <CoverArt
        variant="banner"
        code={code}
        seed={entry.guess_number || entry.source_name}
        alt={entry.source_name}
        top={
          <>
            <span className="chip-on-art">{routeHintLabel(entry.route_hint)}</span>
            <span className="chip-on-art">{entry.is_dir ? '文件夹' : formatBytes(entry.size)}</span>
          </>
        }
      />

      <div style={{ display: 'grid', gap: '0.375rem', minWidth: 0 }}>
        <div className="row-title" style={{ flexWrap: 'wrap' }}>
          <Badge variant="warn">未刮削</Badge>
          {guessSuffix ? (
            <Badge variant={guessSuffix.variant}>
              <span title={guessSuffix.title}>{guessSuffix.text}</span>
            </Badge>
          ) : null}
          {entry.settling ? <Badge variant="warn">静置中</Badge> : null}
        </div>
        <div className="t-item" style={{ wordBreak: 'break-word' }}>
          {entry.guess_clean_title || entry.source_name}
        </div>
        <div className="t-meta mono trunc" title={entry.source_name}>
          {entry.source_name}
          {entry.mtime > 0 ? ` · ${formatShortTime(entry.mtime)}` : ''}
        </div>
      </div>

      <DraftBar
        draft={draft}
        disabled={isBusy}
        onDraftChange={onDraftChange}
        onSubmit={() => {
          if (!isDismissed) onPrepare();
        }}
        action={
          isDismissed ? null : (
            <Button loading={busyAction === 'prepare'} disabled={isBusy} onClick={onPrepare}>
              刮削预览
            </Button>
          )
        }
      />

      <div className="kv">
        <span className="t-label">{entry.is_dir ? '文件夹内容' : '来源位置'}</span>
        <span className="kv-v mono">{entry.inbox_ref || '—'}</span>
        {entry.is_dir ? (
          childState?.loading ? (
            <Skeleton style={{ height: '1.5rem', width: '70%' }} />
          ) : childState?.error ? (
            <div className="t-meta">
              {childState.error}{' '}
              {onInspectChildren ? (
                <button type="button" className="text-button" onClick={() => onInspectChildren(entry)}>
                  重试
                </button>
              ) : null}
            </div>
          ) : childState ? (
            childState.items.length === 0 ? (
              <span className="t-meta">空目录</span>
            ) : (
              <div style={BADGE_WRAP}>
                {childState.items.slice(0, 8).map((child) => (
                  <span
                    className="badge mono"
                    key={child.id || child.name}
                    title={child.name}
                    style={{ maxWidth: '100%' }}
                  >
                    <span className="trunc">{child.name}</span>
                  </span>
                ))}
                {childState.items.length > 8 ? (
                  <span className="badge">+{childState.items.length - 8}</span>
                ) : null}
              </div>
            )
          ) : onInspectChildren ? (
            <div>
              <Button size="sm" variant="ghost" onClick={() => onInspectChildren(entry)}>
                <FolderOpen aria-hidden="true" />
                读取目录内容
              </Button>
            </div>
          ) : null
        ) : null}
      </div>

      <div style={FOOTER}>
        {isDismissed ? (
          <Button loading={busyAction === 'restore'} disabled={isBusy} onClick={onRestore}>
            恢复待确认
          </Button>
        ) : (
          <>
            <Button loading={busyAction === 'dry'} disabled={isBusy || engineRunning} onClick={onDryRun}>
              干跑
            </Button>
            <Button
              className="btn-danger"
              loading={busyAction === 'dismiss'}
              disabled={isBusy}
              onClick={onDismiss}
            >
              忽略
            </Button>
            <Button
              variant="primary"
              loading={busyAction === 'live'}
              disabled={isBusy || engineRunning}
              onClick={onLiveOrganize}
            >
              正式入库
            </Button>
          </>
        )}
      </div>
    </div>
  );
}
