import { Ban, CheckCircle2, FolderOpen, RotateCw, Trash2 } from 'lucide-react';
import { Badge, Button, Cluster, InlineRow, Skeleton, Stack } from '../../components/ui';
import {
  formatRouteLabel,
  getCategoryMeta,
  useCategories,
} from '../../lib/categories';
import {
  formatBytes,
  formatShortTime,
  normalizeReviewItem,
} from '../../lib/format';
import type { CategoryConfig, InboxEntry, ReviewItem } from '../../types/api';
import { CoverArt, TypeBadge } from './shared';
import {
  computeReviewConfidence,
  normalizeSuffixChip,
  type ChildCacheEntry,
  type DraftEdit,
  type SuffixValue,
} from './types';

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

const SUFFIX_OPTIONS: readonly { value: SuffixValue; label: string }[] = [
  { value: '', label: '无' },
  { value: '-U', label: '-U' },
  { value: '-C', label: '-C' },
  { value: '-UC', label: '-UC' },
];

function computePreviewTargetPath(
  review: ReviewItem,
  draft: DraftEdit,
  savedNumber: string,
  savedSuffix: SuffixValue,
  primaryFile: string,
  categories: readonly CategoryConfig[],
): { targetPath: string; dirty: boolean } {
  const baseDir = (review.preview_target_dir || '').trim();
  const baseFile = primaryFile || review.source_name;
  const catMeta = getCategoryMeta(categories, draft.type);
  const isUnclassified = !draft.type.trim();
  const isScrape = !isUnclassified && catMeta.pipeline === 'scrape';
  const isMetatube = isScrape && catMeta.scraper === 'metatube';
  const draftSuffix = isMetatube ? draft.suffix ?? savedSuffix : '';
  const draftNum = draft.number.trim();
  const savedType = (review.manual_type || review.detected_type || '').trim().toLowerCase();

  const dirty =
    draft.type !== savedType ||
    (isMetatube && (draftNum !== savedNumber || draftSuffix !== savedSuffix)) ||
    (!isMetatube &&
      draft.title.trim() !== '' &&
      draft.title.trim() !== (review.manual_title || '').trim());

  if (!baseDir) {
    if (isUnclassified) {
      const folder = draft.title.trim() || review.source_name.replace(/\.[^.]+$/, '');
      return { targetPath: `/待分类/${folder}/${baseFile}`, dirty };
    }
    if (isMetatube) {
      const codeWithSuf = `${draftNum || '未识别'}${draftSuffix}`;
      return { targetPath: `/${catMeta.name}/${codeWithSuf}/${codeWithSuf}.mp4`, dirty };
    }
    const folder = draft.title.trim() || review.source_name.replace(/\.[^.]+$/, '');
    return { targetPath: `/${catMeta.name}/${folder}/${baseFile}`, dirty };
  }

  let dirDisplay = baseDir.replace(/\/+$/, '');
  let fileDisplay = baseFile;
  if (isMetatube && savedNumber) {
    const oldToken = `${savedNumber}${savedSuffix}`;
    const newToken = `${draftNum || savedNumber}${draftSuffix}`;
    if (oldToken && newToken !== oldToken) {
      dirDisplay = dirDisplay.split(oldToken).join(newToken);
      fileDisplay = fileDisplay.split(oldToken).join(newToken);
    }
  }
  return {
    targetPath: fileDisplay ? `${dirDisplay}/${fileDisplay}` : dirDisplay,
    dirty,
  };
}

export interface InboxPreviewPanelProps {
  review: ReviewItem;
  draft: DraftEdit;
  busyAction?: string;
  engineRunning: boolean;
  mode?: 'review' | 'browse';
  onDraftChange: (patch: Partial<DraftEdit>, fallback: DraftEdit) => void;
  onRescrape: (override?: { provider?: string; movie_id?: string; number?: string }) => void;
  onDryRun: () => void;
  onLiveOrganize: () => void;
  onDismiss: () => void;
  onBlockSource?: () => void;
  onRestore?: () => void;
}

/** 详情面板：MetaTube 预览卡 / 候选切换 / 3 列覆盖表单 + 后缀标记 / 整理路径 Diff / 底部动作 */
export function InboxPreviewPanel({
  review,
  draft,
  busyAction,
  engineRunning,
  mode = 'browse',
  onDraftChange,
  onRescrape,
  onDryRun,
  onLiveOrganize,
  onDismiss,
  onBlockSource,
  onRestore,
}: InboxPreviewPanelProps) {
  const { categories, getMeta } = useCategories();
  const norm = normalizeReviewItem(review);
  const currentKey =
    norm.movie?.provider && norm.movie?.id ? `${norm.movie.provider}::${norm.movie.id}` : '';
  const savedSuffix = normalizeSuffixChip(review.jav_suffix);
  const activeSuffix = draft.suffix ?? savedSuffix;
  const isBusy = Boolean(busyAction);
  const isPending = review.status === 'pending';
  const catMeta = getMeta(draft.type);
  const isUnclassified = !draft.type.trim();
  const isScrape = !isUnclassified && catMeta.pipeline === 'scrape';
  const isMetatube = isScrape && catMeta.scraper === 'metatube';
  const isTpdb = isScrape && catMeta.scraper === 'tpdb';
  const isCleanOrArchive = !isUnclassified && !isScrape;
  const movie = norm.movie;
  const hasScrapeInfo = isScrape || Boolean(movie);
  const actors = (movie?.actors ?? []).filter(Boolean);
  const studio = (movie?.maker || movie?.label || '').trim();
  const totalSize = norm.files.reduce((sum, f) => sum + (f.size ?? 0), 0);
  const targetFiles =
    norm.previewFiles.length > 0 ? norm.previewFiles : norm.files.map((f) => f.name);
  const conf = computeReviewConfidence(review);

  const oldPath = review.source_dir
    ? `${review.source_dir.replace(/\/+$/, '')}/${review.source_name}`
    : review.source_name;
  const { targetPath, dirty } = computePreviewTargetPath(
    review,
    draft,
    norm.effectiveNumber,
    savedSuffix,
    targetFiles[0] || review.source_name,
    categories,
  );

  const displayCode = isMetatube
    ? `${draft.number.trim() || norm.effectiveNumber || '待识别'}${activeSuffix}`
    : isTpdb
      ? (movie?.number || studio || '').trim()
      : '';
  const displayTitle = isScrape
    ? movie?.title || draft.title.trim() || (isTpdb ? '未匹配 TPDB 场景' : '未匹配 MetaTube 片名')
    : draft.title.trim() || movie?.title || review.manual_title || review.source_name;
  const candidateLabel =
    isTpdb || movie?.provider?.toUpperCase() === 'TPDB'
      ? 'TPDB 候选源（点击切换）'
      : isMetatube
        ? 'MetaTube 候选源（点击切换）'
        : '刮削候选源（点击切换）';

  const bodyContent = (
    <>
      {/* 1. Scrape / Media Preview Card */}
      <div className="stitch-metatube-card">
        <div className="stitch-metatube-poster">
          <CoverArt
            variant="banner"
            src={movie?.cover_url || undefined}
            provider={hasScrapeInfo ? movie?.provider : undefined}
            movieId={hasScrapeInfo ? movie?.id : undefined}
            kind="primary"
            code={
              isMetatube
                ? norm.effectiveNumber || catMeta.name
                : isTpdb
                  ? movie?.number || catMeta.name
                  : catMeta.name
            }
            seed={norm.effectiveNumber || movie?.title || review.source_name}
            alt={displayTitle}
          />
        </div>

        <div className="stitch-metatube-info">
          <div className="u-grid u-gap-1">
            <div className="u-flex u-items-center u-justify-between u-gap-2 u-wrap">
              <div className="u-flex u-items-center u-gap-2">
                {displayCode ? (
                  <span className="stitch-pill is-brand mono">{displayCode}</span>
                ) : null}
                <TypeBadge type={draft.type} />
                {norm.partBadges.map((p) => (
                  <Badge key={p} variant="brand">
                    {p}
                  </Badge>
                ))}
              </div>
              {hasScrapeInfo ? (
                <span className="t-meta">
                  刮削源：<strong className="u-ink">{movie?.provider || '未匹配'}</strong>
                  {conf.scorePct ? ` · ${conf.scorePct}%` : ''}
                </span>
              ) : null}
            </div>

            <div className="t-section u-break-word" title={displayTitle}>
              {displayTitle}
            </div>
            <div className="t-meta mono trunc" title={review.source_name}>
              {review.source_name}
            </div>
          </div>

          {hasScrapeInfo ? (
            <div className="stitch-metatube-meta-grid">
              <div>
                <div className="t-label">演员</div>
                <div className="t-item trunc" title={actors.join('、')}>
                  {actors.length > 0 ? actors.slice(0, 3).join('、') : '—'}
                </div>
              </div>
              <div>
                <div className="t-label">发行日期 / 片商</div>
                <div className="t-item tnum trunc">
                  {[movie?.release_date, studio].filter(Boolean).join(' · ') || '—'}
                </div>
              </div>
            </div>
          ) : null}
        </div>
      </div>

      {review.reason ? (
        <div className="u-flex u-items-center u-gap-2">
          <Badge variant="warn">{review.reason}</Badge>
        </div>
      ) : null}

      {/* 2. Candidate Selector */}
      {norm.candidates.length > 0 ? (
        <Stack gap="2">
          <span className="t-label">{candidateLabel}</span>
          <div
            role="group"
            aria-label="MetaTube 匹配候选"
            className="u-grid-auto u-gap-2"
          >
            {norm.candidates.map((cand) => {
              const key = `${cand.provider}::${cand.id}`;
              const isCurrent = key === currentKey;
              return (
                <button
                  key={key}
                  type="button"
                  className={`kv u-left${isCurrent ? ' is-picked' : ''}`}
                  disabled={isBusy}
                  aria-pressed={isCurrent}
                  onClick={() =>
                    onRescrape({
                      provider: cand.provider,
                      movie_id: cand.id,
                      number: cand.number,
                    })
                  }
                >
                  <InlineRow gap="2" justify="between">
                    <span className="badge b-accent">{cand.provider}</span>
                    <span className="mono t-meta">
                      {cand.score !== undefined && cand.score !== null
                        ? Number(cand.score).toFixed(1)
                        : cand.number}
                    </span>
                  </InlineRow>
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
        </Stack>
      ) : null}

      {/* 3. Dynamic Override Form */}
      <div className="u-grid u-gap-3">
        <div className={isMetatube ? 'stitch-review-form-3' : 'stitch-review-form-2'}>
          <label className="kk-field">
            <span className="t-label">目标类型</span>
            <select
              className="input"
              value={draft.type}
              disabled={isBusy}
              aria-label="目标类型"
              onChange={(e) => onDraftChange({ type: e.target.value }, draft)}
            >
              <option value="">待分类（未指定）</option>
              {categories.map((cat) => (
                <option key={cat.id} value={cat.id}>
                  {cat.name}
                  {cat.enabled ? '' : ' (已停用)'}
                </option>
              ))}
              {draft.type && !categories.some((c) => c.id === draft.type) ? (
                <option value={draft.type}>{draft.type}</option>
              ) : null}
            </select>
          </label>

          {isMetatube ? (
            <>
              <label className="kk-field">
                <span className="t-label">番号</span>
                <input
                  type="text"
                  className="input mono"
                  value={draft.number}
                  disabled={isBusy}
                  placeholder="如 IPZZ-938"
                  aria-label="番号"
                  onChange={(e) => onDraftChange({ number: e.target.value }, draft)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && !isBusy) onRescrape();
                  }}
                />
              </label>

              <div className="kk-field">
                <span className="t-label">后缀标记</span>
                <div className="stitch-suffix-group" role="group" aria-label="后缀标记">
                  {SUFFIX_OPTIONS.map((opt) => {
                    const pressed = activeSuffix === opt.value;
                    return (
                      <button
                        key={opt.label}
                        type="button"
                        className="stitch-suffix-chip"
                        aria-pressed={pressed}
                        disabled={isBusy}
                        onClick={() => onDraftChange({ suffix: opt.value }, draft)}
                      >
                        {opt.label}
                      </button>
                    );
                  })}
                </div>
              </div>
            </>
          ) : (
            <label className="kk-field">
              <span className="t-label">
                {isTpdb ? '标题 / 搜索关键词' : isCleanOrArchive ? '整理标题' : '关键词 / 标题（选填）'}
              </span>
              <input
                type="text"
                className="input"
                value={draft.title}
                disabled={isBusy}
                placeholder={
                  isTpdb
                    ? '输入 TPDB 场景标题或关键词…'
                    : isCleanOrArchive
                      ? `输入${catMeta.name}整理标题…`
                      : '先选择目标类型，或输入标题关键词…'
                }
                aria-label={isTpdb ? 'TPDB 搜索标题' : '片名微调'}
                onChange={(e) => onDraftChange({ title: e.target.value }, draft)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && !isBusy) onRescrape();
                }}
              />
            </label>
          )}
        </div>

        {isScrape ? (
          <label className="kk-field">
            <span className="t-label">片名预览</span>
            <input
              type="text"
              className="input"
              value={movie?.title || ''}
              readOnly
              placeholder={isTpdb ? '等待 TPDB 场景匹配结果' : '等待 MetaTube 刮削片名'}
              aria-label="片名预览"
            />
          </label>
        ) : null}
      </div>

      {/* 4. Before / After Move Path Diff */}
      <div className="stitch-diff-box" data-testid="review-path-diff">
        <div className="u-flex u-items-center u-justify-between u-gap-2">
          <span className="t-label">整理路径预览</span>
          {dirty ? <span className="stitch-pill is-warn">修改待重刮更新</span> : null}
        </div>
        <div className="stitch-diff-row">
          <span className="stitch-diff-tag is-old">原路径</span>
          <span className="stitch-diff-path" title={oldPath}>
            {oldPath}
          </span>
        </div>
        <div className="stitch-diff-row">
          <span className="stitch-diff-tag is-new">目标路径</span>
          <span className="stitch-diff-path" title={targetPath}>
            {targetPath}
          </span>
        </div>

        <div className="stitch-diff-summary">
          <span className="u-inline-flex u-items-center u-gap-1 u-accent" title={targetFiles.join('\n')}>
            <CheckCircle2 size={14} aria-hidden="true" />
            保留文件 {targetFiles.length} 项
            {totalSize > 0 ? ` (${formatBytes(totalSize)})` : ''}
          </span>
          {norm.deletedFiles.length > 0 ? (
            <span
              className="u-inline-flex u-items-center u-gap-1 u-danger"
              title={norm.deletedFiles.join('\n')}
            >
              <Trash2 size={14} aria-hidden="true" />
              清理广告/冗余 ({norm.deletedFiles.length} 项)
            </span>
          ) : (
            <span className="t-meta">无冗余文件</span>
          )}
        </div>
      </div>
    </>
  );

  const footerActions = (
    <>
      <div className="u-flex u-items-center u-gap-2 u-wrap">
        {isPending && onBlockSource ? (
          <Button
            size="sm"
            className="btn-danger"
            loading={busyAction === 'block'}
            disabled={isBusy}
            onClick={onBlockSource}
          >
            <Ban size={13} aria-hidden="true" />
            屏蔽来源
          </Button>
        ) : null}
        {isPending ? (
          <Button
            size="sm"
            loading={busyAction === 'dismiss'}
            disabled={isBusy}
            onClick={onDismiss}
          >
            忽略
          </Button>
        ) : null}
      </div>

      <div className="u-flex u-items-center u-gap-2 u-wrap">
        {isPending ? (
          <>
            <Button
              size="sm"
              loading={busyAction === 'dry'}
              disabled={isBusy || engineRunning}
              onClick={onDryRun}
            >
              试运行
            </Button>
            <Button
              size="sm"
              loading={busyAction === 'rescrape'}
              disabled={isBusy}
              onClick={() => onRescrape()}
            >
              <RotateCw size={13} aria-hidden="true" />
              {isCleanOrArchive ? '应用标题' : isTpdb ? '搜索 / 重刮' : '重新刮削'}
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={busyAction === 'live'}
              disabled={isBusy || engineRunning}
              data-testid="review-confirm-btn"
              onClick={onLiveOrganize}
            >
              确认入库
            </Button>
          </>
        ) : review.status === 'dismissed' && onRestore ? (
          <Button
            size="sm"
            loading={busyAction === 'restore'}
            disabled={isBusy}
            onClick={onRestore}
          >
            恢复待确认
          </Button>
        ) : null}
      </div>
    </>
  );

  if (mode === 'review') {
    return (
      <>
        <div className="stitch-review-detail-body">{bodyContent}</div>
        <footer className="stitch-review-detail-foot">{footerActions}</footer>
      </>
    );
  }

  return (
    <div className="panel-body">
      {bodyContent}
      <InlineRow gap="2" justify="between" wrap className="u-pt-3 u-border-t">
        {footerActions}
      </InlineRow>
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
  const { categories, getMeta } = useCategories();
  const isBusy = Boolean(busyAction);
  const catMeta = getMeta(draft.type);
  const isUnclassified = !draft.type.trim();
  const isScrape = !isUnclassified && catMeta.pipeline === 'scrape';
  const isMetatube = isScrape && catMeta.scraper === 'metatube';
  const isTpdb = isScrape && catMeta.scraper === 'tpdb';
  const isDismissed = entry.review_status === 'dismissed';
  const guessSuffix = isMetatube ? compactSuffixBadge(entry.guess_suffix) : null;
  const code = entry.guess_number || (isMetatube ? '待识别' : catMeta.name);

  return (
    <div className="panel-body">
      <CoverArt
        variant="banner"
        code={code}
        seed={entry.guess_number || entry.source_name}
        alt={entry.source_name}
        top={
          <>
            <span className="chip-on-art">{formatRouteLabel(categories, entry.route_hint)}</span>
            <span className="chip-on-art">
              {entry.is_dir ? '文件夹' : formatBytes(entry.size)}
            </span>
          </>
        }
      />

      <Stack gap="1">
        {guessSuffix || entry.settling ? (
          <div className="row-title u-wrap">
            {guessSuffix ? (
              <Badge variant={guessSuffix.variant}>
                <span title={guessSuffix.title}>{guessSuffix.text}</span>
              </Badge>
            ) : null}
            {entry.settling ? <Badge variant="warn">静置中</Badge> : null}
          </div>
        ) : null}
        <div className="t-item u-break-word">
          {entry.guess_clean_title || entry.source_name}
        </div>
        <div className="t-meta mono trunc" title={entry.source_name}>
          {entry.source_name}
          {entry.mtime > 0 ? ` · ${formatShortTime(entry.mtime)}` : ''}
        </div>
      </Stack>

      <div className={isDismissed ? 'stitch-review-form-2' : 'stitch-review-form-3'}>
        <label className="kk-field">
          <span className="t-label">目标类型</span>
          <select
            className="input"
            value={draft.type}
            disabled={isBusy}
            aria-label="媒体分类"
            onChange={(e) => onDraftChange({ type: e.target.value }, draft)}
          >
            <option value="">待分类（未指定）</option>
            {categories.map((cat) => (
              <option key={cat.id} value={cat.id}>
                {cat.name}
                {cat.enabled ? '' : ' (已停用)'}
              </option>
            ))}
            {draft.type && !categories.some((c) => c.id === draft.type) ? (
              <option value={draft.type}>{draft.type}</option>
            ) : null}
          </select>
        </label>

        <label className="kk-field">
          <span className="t-label">
            {isMetatube ? '番号' : isTpdb ? '标题 / 搜索关键词' : '整理标题'}
          </span>
          {isMetatube ? (
            <input
              className="input mono"
              type="text"
              value={draft.number}
              disabled={isBusy}
              placeholder="如 ABP-123"
              aria-label="手动番号"
              onChange={(e) => onDraftChange({ number: e.target.value }, draft)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && !isBusy && !isDismissed) onPrepare();
              }}
            />
          ) : (
            <input
              className="input"
              type="text"
              value={draft.title}
              disabled={isBusy}
              placeholder={
                isTpdb
                  ? '输入 TPDB 场景关键词'
                  : isUnclassified
                    ? '先选择目标分类或输入标题…'
                    : `输入${catMeta.name}标题`
              }
              aria-label="手动标题"
              onChange={(e) => onDraftChange({ title: e.target.value }, draft)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && !isBusy && !isDismissed) onPrepare();
              }}
            />
          )}
        </label>

        {!isDismissed ? (
          <div className="stitch-review-form-action">
            <Button
              className="u-w-full"
              loading={busyAction === 'prepare'}
              disabled={isBusy}
              onClick={onPrepare}
            >
              刮削预览
            </Button>
          </div>
        ) : null}
      </div>

      <div className="kv">
        <span className="t-label">{entry.is_dir ? '文件夹内容' : '来源位置'}</span>
        <span className="kv-v mono">{entry.inbox_ref || '—'}</span>
        {entry.is_dir ? (
          childState?.loading ? (
            <Skeleton size="title" width="70" />
          ) : childState?.error ? (
            <div className="t-meta">
              {childState.error}{' '}
              {onInspectChildren ? (
                <button
                  type="button"
                  className="text-button"
                  onClick={() => onInspectChildren(entry)}
                >
                  重试
                </button>
              ) : null}
            </div>
          ) : childState ? (
            childState.items.length === 0 ? (
              <span className="t-meta">空目录</span>
            ) : (
              <Cluster gap="2" className="u-mt-1">
                {childState.items.slice(0, 8).map((child) => (
                  <span
                    className="badge mono u-max-w-full"
                    key={child.id || child.name}
                    title={child.name}
                  >
                    <span className="trunc">{child.name}</span>
                  </span>
                ))}
                {childState.items.length > 8 ? (
                  <span className="badge">+{childState.items.length - 8}</span>
                ) : null}
              </Cluster>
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

      <InlineRow gap="2" justify="end" wrap className="u-mt-1">
        {isDismissed ? (
          <Button loading={busyAction === 'restore'} disabled={isBusy} onClick={onRestore}>
            恢复待确认
          </Button>
        ) : (
          <>
            <Button
              loading={busyAction === 'dry'}
              disabled={isBusy || engineRunning}
              onClick={onDryRun}
            >
              试运行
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
              确认入库
            </Button>
          </>
        )}
      </InlineRow>
    </div>
  );
}
