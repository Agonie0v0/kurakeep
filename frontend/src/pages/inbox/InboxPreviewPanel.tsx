import { useEffect, useState, type MouseEvent } from 'react';
import {
  AlertTriangle,
  Ban,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  ExternalLink,
  FileArchive,
  FolderInput,
  FolderOpen,
  Link2,
  Lock,
  RotateCw,
  ShieldAlert,
  Trash2,
  Unlock,
  X,
} from 'lucide-react';
import { DirPickerDialog } from '../../components/DirPickerDialog';
import { Badge, Button, Callout, Cluster, InlineRow, Segmented, Skeleton, Stack } from '../../components/ui';
import {
  formatRouteLabel,
  getCategoryMeta,
  organizeModeLabel,
  useCategories,
} from '../../lib/categories';
import {
  countLogicalLockedFields,
  isFieldLocked,
  toggleFieldLock,
} from '../../lib/fieldLocks';
import {
  formatBytes,
  formatShortTime,
  normalizeReviewItem,
} from '../../lib/format';
import { safeExternalHref } from '../../lib/url';
import type { CategoryConfig, InboxEntry, ReviewItem, TargetDirMode } from '../../types/api';
import { CoverArt, SegmentedPath, TypeBadge } from './shared';
import {
  candidateMatchesNumber,
  categorizeReviewFiles,
  combineSuffixParts,
  computeReviewConfidence,
  fieldTraceLabel,
  formatFieldTraceReason,
  hasPendingReviewEdits,
  isNumberScrapeCategory,
  LOCKABLE_FIELD_OPTIONS,
  matchesRawSourceName,
  parseReviewScrapedExtras,
  reviewNeedsPlanBuild,
  splitSuffixParts,
  stripSourceExt,
  type ChildCacheEntry,
  type DraftEdit,
  type RescrapeOverride,
  type SuffixValue,
} from './types';

export interface ProviderOptionItem {
  id: string;
  name: string;
  enabled: boolean;
}

const FALLBACK_PROVIDERS: readonly ProviderOptionItem[] = [
  { id: 'FANZA', name: 'FANZA', enabled: true },
  { id: 'JAVDB', name: 'JAVDB', enabled: true },
  { id: 'JAVBUS', name: 'JAVBUS', enabled: true },
  { id: 'AVBASE', name: 'AVBASE', enabled: true },
  { id: 'FC2', name: 'FC2', enabled: true },
  { id: 'MGS', name: 'MGS', enabled: true },
  { id: '1PONDO', name: '1PONDO', enabled: true },
  { id: 'CARIBBEANCOM', name: 'CARIBBEANCOM', enabled: true },
  { id: 'HEYZO', name: 'HEYZO', enabled: true },
  { id: 'TPDB', name: 'TPDB', enabled: true },
  { id: 'STASHDB', name: 'STASHDB', enabled: true },
  { id: 'LOCAL_NFO', name: 'LOCAL_NFO', enabled: true },
];

export function compactSuffixBadge(
  suffix: string | undefined | null,
): { text: string; title: string; variant: 'warn-solid' | 'ok-solid' } | null {
  const { base, extra } = splitSuffixParts(suffix);
  const full = `${base}${extra}`;
  if (!full) return null;
  const parts: string[] = [];
  if (base === '-UC') parts.push('无码破解 + 中文字幕');
  else if (base === '-U') parts.push('无码破解');
  else if (base === '-C') parts.push('中文字幕');
  if (extra) parts.push(`附加后缀 ${extra}`);
  return {
    text: full,
    title: parts.join(' · '),
    variant: base.includes('U') ? 'warn-solid' : 'ok-solid',
  };
}

const SUFFIX_OPTIONS: readonly { value: SuffixValue; label: string }[] = [
  { value: '', label: '无' },
  { value: '-U', label: '-U' },
  { value: '-C', label: '-C' },
  { value: '-UC', label: '-UC' },
];

const PREVIEW_TARGET_DIR_MODE_OPTIONS: readonly { value: TargetDirMode; label: string }[] = [
  { value: 'direct', label: '直接放入' },
  { value: 'nested', label: '建子目录' },
];

function joinPreviewPath(dir: string, ...parts: string[]): string {
  const cleanDir = dir.trim().replace(/[\\/]+$/, '');
  const tail = parts.map((p) => p.trim().replace(/^[\\/]+|[\\/]+$/g, '')).filter(Boolean);
  if (!cleanDir) {
    return tail.length > 0 ? `/${tail.join('/')}` : '/';
  }
  return tail.length > 0 ? `${cleanDir}/${tail.join('/')}` : cleanDir;
}

function computePreviewTargetPath(
  review: ReviewItem,
  draft: DraftEdit,
  savedNumber: string,
  savedFullSuffix: string,
  hasMovie: boolean,
  primaryFile: string,
  categories: readonly CategoryConfig[],
): { targetPath: string; dirty: boolean } {
  const baseDir = (review.preview_target_dir || '').trim();
  const baseFile = primaryFile || review.source_name;
  const catMeta = getCategoryMeta(categories, draft.type);
  const isUnclassified = !draft.type.trim();
  const isNumberScrape = !isUnclassified && isNumberScrapeCategory(catMeta);
  const savedParts = splitSuffixParts(savedFullSuffix);
  const draftSuffix = isNumberScrape
    ? combineSuffixParts(
        draft.suffix ?? savedParts.base,
        draft.extra_suffix ?? savedParts.extra,
      )
    : '';
  const draftNum = draft.number.trim();
  const dirty = hasPendingReviewEdits(review, draft, categories);
  const customDir = (draft.target_dir ?? '').trim();
  const customMode: TargetDirMode = draft.target_dir_mode === 'nested' ? 'nested' : 'direct';
  const savedCustomDir = (review.manual_target_dir || '').trim();
  const savedCustomMode: TargetDirMode =
    review.manual_target_dir_mode === 'nested' ? 'nested' : 'direct';

  if (isNumberScrape && !draftNum && !savedNumber && !hasMovie) {
    return { targetPath: '', dirty };
  }

  let fileDisplay = baseFile;
  if (isNumberScrape && savedNumber) {
    const oldToken = `${savedNumber}${savedFullSuffix}`;
    const newToken = `${draftNum || savedNumber}${draftSuffix}`;
    if (oldToken && newToken !== oldToken) {
      fileDisplay = fileDisplay.split(oldToken).join(newToken);
    }
  }

  const customMatchesSaved =
    customDir === savedCustomDir &&
    (!customDir || customMode === savedCustomMode);

  if (customDir && (!baseDir || !customMatchesSaved)) {
    if (customMode === 'direct') {
      const directFile =
        isNumberScrape && !review.preview_files?.length && !fileDisplay.includes('.')
          ? `${draftNum || savedNumber || '未识别'}${draftSuffix}.mp4`
          : fileDisplay;
      return {
        targetPath: joinPreviewPath(customDir, directFile),
        dirty,
      };
    }
    if (isUnclassified) {
      const folder = draft.title.trim() || stripSourceExt(review.source_name) || review.source_name;
      return { targetPath: joinPreviewPath(customDir, folder, baseFile), dirty };
    }
    if (isNumberScrape) {
      const codeWithSuf = `${draftNum || savedNumber || '未识别'}${draftSuffix}`;
      const nestedFile = baseDir ? fileDisplay : `${codeWithSuf}.mp4`;
      return { targetPath: joinPreviewPath(customDir, codeWithSuf, nestedFile), dirty };
    }
    const folder = draft.title.trim() || stripSourceExt(review.source_name) || review.source_name;
    return { targetPath: joinPreviewPath(customDir, folder, baseFile), dirty };
  }

  if (!baseDir || (!customDir && savedCustomDir)) {
    if (isUnclassified) {
      const folder = draft.title.trim() || stripSourceExt(review.source_name) || review.source_name;
      return { targetPath: `/待分类/${folder}/${baseFile}`, dirty };
    }
    if (isNumberScrape) {
      const codeWithSuf = `${draftNum || savedNumber || '未识别'}${draftSuffix}`;
      return { targetPath: `/${catMeta.name}/${codeWithSuf}/${codeWithSuf}.mp4`, dirty };
    }
    const folder = draft.title.trim() || stripSourceExt(review.source_name) || review.source_name;
    return { targetPath: `/${catMeta.name}/${folder}/${baseFile}`, dirty };
  }

  let dirDisplay = baseDir.replace(/\/+$/, '');
  if (isNumberScrape && savedNumber) {
    const oldToken = `${savedNumber}${savedFullSuffix}`;
    const newToken = `${draftNum || savedNumber}${draftSuffix}`;
    if (oldToken && newToken !== oldToken) {
      dirDisplay = dirDisplay.split(oldToken).join(newToken);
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
  backend?: string;
  busyAction?: string;
  engineRunning: boolean;
  mode?: 'review' | 'browse';
  availableProviders?: readonly ProviderOptionItem[];
  onDraftChange: (patch: Partial<DraftEdit>, fallback: DraftEdit) => void;
  onRescrape: (override?: RescrapeOverride) => void;
  onNavigateSettings?: () => void;
  onDryRun: () => void;
  onLiveOrganize: (event?: MouseEvent<HTMLButtonElement>) => void;
  onDismiss: () => void;
  onBlockSource?: () => void;
  onRestore?: () => void;
}

/** 详情面板：多源刮削预览卡 / 候选切换 / FieldTraces 溯源与锁定 / 高级重刮 / 整理路径 Diff / 底部动作 */
export function InboxPreviewPanel({
  review,
  draft,
  backend,
  busyAction,
  engineRunning,
  availableProviders,
  onDraftChange,
  onRescrape,
  onNavigateSettings,
  onDryRun,
  onLiveOrganize,
  onDismiss,
  onBlockSource,
  onRestore,
}: InboxPreviewPanelProps) {
  const { categories, getMeta } = useCategories();
  const [showAdvancedRescrape, setShowAdvancedRescrape] = useState(false);
  const [showTraces, setShowTraces] = useState(false);
  const [showAllCandidates, setShowAllCandidates] = useState(false);
  const [showFileDetails, setShowFileDetails] = useState(false);
  const [targetPickerOpen, setTargetPickerOpen] = useState(false);

  useEffect(() => {
    setShowAllCandidates(false);
    setShowTraces(false);
    setTargetPickerOpen(false);
  }, [review.id]);

  const norm = normalizeReviewItem(review);
  const extras = parseReviewScrapedExtras(review);
  const filesMeta = categorizeReviewFiles(review);
  const currentKey =
    norm.movie?.provider && norm.movie?.id ? `${norm.movie.provider}::${norm.movie.id}` : '';
  const savedSuffixParts = splitSuffixParts(review.jav_suffix);
  const savedFullSuffix = combineSuffixParts(savedSuffixParts.base, savedSuffixParts.extra);
  const activeSuffix = draft.suffix ?? savedSuffixParts.base;
  const activeExtraSuffix = draft.extra_suffix ?? savedSuffixParts.extra;
  const activeFullSuffix = combineSuffixParts(activeSuffix, activeExtraSuffix);
  const isBusy = Boolean(busyAction);
  const isPending = review.status === 'pending';
  const catMeta = getMeta(draft.type);
  const isUnclassified = !draft.type.trim();
  const isScrape = !isUnclassified && catMeta.pipeline === 'scrape';
  const isNumberScrape = isScrape && isNumberScrapeCategory(catMeta);
  const isTpdb = isScrape && catMeta.scraper === 'tpdb';
  const isCleanOrArchive = !isUnclassified && !isScrape;
  const movie = norm.movie;
  const hasScrapeInfo = isScrape || Boolean(movie);
  const actors = (movie?.actors ?? []).filter(Boolean);
  const studio = (movie?.maker || movie?.label || '').trim();
  const totalSize = norm.files.reduce((sum, f) => sum + (f.size ?? 0), 0);
  const hasOrganizePlan = norm.previewFiles.length > 0;
  const keptSize = (() => {
    if (!hasOrganizePlan) return totalSize;
    const excludedCounts = new Map<string, number>();
    for (const name of norm.deletedFiles) {
      const key = name.trim().toLowerCase();
      if (key) excludedCounts.set(key, (excludedCounts.get(key) ?? 0) + 1);
    }
    for (const f of filesMeta.protectedFiles) {
      const key = f.name.trim().toLowerCase();
      if (key) excludedCounts.set(key, (excludedCounts.get(key) ?? 0) + 1);
    }
    let excludedBytes = 0;
    for (const f of norm.files) {
      if (f.is_dir) continue;
      const key = f.name.trim().toLowerCase();
      const count = excludedCounts.get(key) ?? 0;
      if (count > 0) {
        excludedBytes += f.size ?? 0;
        excludedCounts.set(key, count - 1);
      }
    }
    return Math.max(0, totalSize - excludedBytes);
  })();
  const targetFiles = hasOrganizePlan
    ? norm.previewFiles
    : norm.files.map((f) => f.name);
  const protectedHint = '受保护文件将原样保留在源目录，不会被移动或删除，以防误删';
  const protectedSummaryTitle =
    filesMeta.protectedFiles.length > 0
      ? [
          `${protectedHint}：`,
          ...filesMeta.protectedFiles.map(
            (f) => `${f.name}${f.size && f.size > 0 ? ` (${formatBytes(f.size)})` : ''}`,
          ),
        ].join('\n')
      : '';
  const conf = computeReviewConfidence(review);

  const selectedProviders = draft.providers ?? [];
  const lockedFields = draft.locked_fields ?? extras.lockedFields;
  const providerList =
    availableProviders && availableProviders.length > 0 ? availableProviders : FALLBACK_PROVIDERS;

  const savedType = (review.manual_type || review.detected_type || '').trim().toLowerCase();
  const savedCatMeta = getMeta(savedType);
  const savedIsNumberScrape =
    Boolean(savedType) &&
    savedCatMeta.pipeline === 'scrape' &&
    isNumberScrapeCategory(savedCatMeta);
  const savedUnidentifiedScrape =
    savedIsNumberScrape && !norm.effectiveNumber && !movie;
  const draftUnidentifiedScrape =
    isNumberScrape && !draft.number.trim() && !norm.effectiveNumber && !movie;
  const preferredAmateurCat =
    categories.find((c) => c.enabled && c.pipeline === 'clean' && c.id === 'jav_amateur') ??
    categories.find((c) => c.enabled && c.pipeline === 'clean' && c.translate_title === true) ??
    categories.find((c) => c.enabled && c.pipeline === 'clean' && c.id !== 'cn');

  const oldPath = review.source_dir
    ? `${review.source_dir.replace(/\/+$/, '')}/${review.source_name}`
    : review.source_name;
  const previewPrimaryFile = hasOrganizePlan
    ? norm.previewFiles[0] || review.source_name
    : filesMeta.videos[0] || filesMeta.subtitles[0] || review.source_name;
  const { targetPath, dirty } = computePreviewTargetPath(
    review,
    draft,
    norm.effectiveNumber,
    savedFullSuffix,
    Boolean(movie),
    previewPrimaryFile,
    categories,
  );
  const needsPlanBuild = reviewNeedsPlanBuild(review, draft, categories);
  const blockOrganizeWithoutNumber = !dirty && savedUnidentifiedScrape;
  const blockOrganizeUnclassified = !dirty && isUnclassified;
  const blockAction = blockOrganizeWithoutNumber || blockOrganizeUnclassified;

  const displayCode = isNumberScrape
    ? `${draft.number.trim() || norm.effectiveNumber || '待识别'}${activeFullSuffix}`
    : isTpdb
      ? (movie?.number || studio || '').trim()
      : '';
  const previewDirTitle = (review.preview_target_dir || '')
    .replace(/[\\/]+$/, '')
    .split(/[\\/]/)
    .filter(Boolean)
    .pop();
  const displayTitle = isScrape
    ? movie?.title || draft.title.trim() || (isTpdb ? '未匹配 TPDB 场景' : '未匹配多源刮削片名')
    : draft.title.trim() || movie?.title || previewDirTitle || review.manual_title || review.source_name;
  const candidateLabel =
    isTpdb || movie?.provider?.toUpperCase() === 'TPDB'
      ? 'TPDB 候选源（点击切换）'
      : isScrape
        ? '多源刮削候选（点击切换）'
        : '其他匹配';

  const previewPosterSrc =
    extras.hdPosterUrl ||
    extras.posterUrl ||
    movie?.cover_url ||
    movie?.thumb_url ||
    undefined;

  const toggleProvider = (providerId: string) => {
    const upper = providerId.toUpperCase();
    const cur = new Set(selectedProviders.map((p) => p.toUpperCase()));
    if (cur.has(upper)) cur.delete(upper);
    else cur.add(upper);
    onDraftChange({ providers: Array.from(cur) }, draft);
  };

  const toggleLockedField = (fieldId: string) => {
    onDraftChange({ locked_fields: toggleFieldLock(lockedFields, fieldId) }, draft);
  };

  const lockedFieldCount = countLogicalLockedFields(lockedFields);
  const customTargetDir = (draft.target_dir ?? review.manual_target_dir ?? '').trim();
  const customTargetDirMode: TargetDirMode =
    (draft.target_dir_mode ?? review.manual_target_dir_mode) === 'nested' ? 'nested' : 'direct';
  const targetPickerInitialRef =
    customTargetDir ||
    (review.preview_target_dir || '').trim() ||
    (catMeta.config?.library_dir || '').trim();

  const applyCustomTargetDir = (nextDir: string, nextMode: TargetDirMode) => {
    const clean = nextDir.trim();
    onDraftChange({ target_dir: clean, target_dir_mode: nextMode }, draft);
    if (!isUnclassified) {
      onRescrape({
        target_dir: clean,
        target_dir_mode: clean ? nextMode : '',
      });
    }
  };

  const clearCustomTargetDir = () => {
    onDraftChange({ target_dir: '', target_dir_mode: 'direct' }, draft);
    if (!isUnclassified) {
      onRescrape({ target_dir: '', target_dir_mode: '' });
    }
  };

  const { primaryCandidates, extraCandidates } = (() => {
    const all = norm.candidates;
    if (all.length === 0) {
      return { primaryCandidates: [] as typeof all, extraCandidates: [] as typeof all };
    }
    if (isNumberScrape && norm.effectiveNumber) {
      const matched: typeof all = [];
      const unmatched: typeof all = [];
      for (const c of all) {
        const key = `${c.provider}::${c.id}`;
        if (candidateMatchesNumber(c.number, norm.effectiveNumber) || key === currentKey) {
          matched.push(c);
        } else {
          unmatched.push(c);
        }
      }
      if (matched.length > 0) {
        return {
          primaryCandidates: matched.slice(0, 4),
          extraCandidates: [...matched.slice(4), ...unmatched],
        };
      }
    }
    return {
      primaryCandidates: all.slice(0, 4),
      extraCandidates: all.slice(4),
    };
  })();

  const hasRedundantSingleCandidate =
    primaryCandidates.length === 1 &&
    extraCandidates.length === 0 &&
    `${primaryCandidates[0]!.provider}::${primaryCandidates[0]!.id}` === currentKey;
  const shouldShowCandidates =
    (primaryCandidates.length > 0 || extraCandidates.length > 0) &&
    !hasRedundantSingleCandidate;
  const visibleCandidates = showAllCandidates
    ? [...primaryCandidates, ...extraCandidates]
    : primaryCandidates;

  const bodyContent = (
    <>
      {/* 1. Scrape / Media Preview Card */}
      <div className="stitch-scrape-card">
        <div className="stitch-scrape-poster">
          <CoverArt
            variant="banner"
            src={previewPosterSrc}
            provider={hasScrapeInfo ? movie?.provider : undefined}
            movieId={hasScrapeInfo ? movie?.id : undefined}
            kind="primary"
            code={
              isNumberScrape
                ? norm.effectiveNumber || catMeta.name
                : isTpdb
                  ? movie?.number || catMeta.name
                  : catMeta.name
            }
            seed={norm.effectiveNumber || movie?.title || review.source_name}
            alt={displayTitle}
          />
        </div>

        <div className="stitch-scrape-info">
          <div className="u-grid u-gap-1">
            <div className="u-flex u-items-center u-between u-gap-2 u-wrap">
              <div className="u-flex u-items-center u-gap-2 u-wrap">
                {displayCode ? (
                  <span className="stitch-pill is-brand mono">{displayCode}</span>
                ) : null}
                <TypeBadge type={draft.type} />
                {review.organize_mode && <Badge variant="brand">{organizeModeLabel(review.organize_mode)}</Badge>}
                {review.plan_status === 'draft' && <Badge variant="warn">待核对</Badge>}
                {norm.partBadges.map((p) => (
                  <Badge key={p} variant="brand">
                    {p}
                  </Badge>
                ))}
                {movie?.score && movie.score > 0 ? (
                  <Badge variant="ok" className="tnum">
                    ★ {Number(movie.score).toFixed(1)}
                  </Badge>
                ) : null}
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
            {extras.originalTitle && extras.originalTitle !== displayTitle ? (
              <div className="t-meta u-break-word" title={extras.originalTitle}>
                原标题：{extras.originalTitle}
              </div>
            ) : null}
            <div className="t-meta mono trunc" title={review.source_name}>
              {review.source_name}
            </div>
          </div>

          {hasScrapeInfo ? (
            <div className="stitch-scrape-meta-grid">
              <div>
                <div className="t-label">演员</div>
                <div className="t-item trunc" title={actors.join('、')}>
                  {actors.length > 0 ? actors.slice(0, 4).join('、') : '—'}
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

      {/* 冲突与告警提示 */}
      {isPending && draftUnidentifiedScrape ? (
        <Callout
          tone="warn"
          title="未识别出日区番号"
          actions={
            preferredAmateurCat ? (
              <Button
                size="xs"
                variant="primary"
                loading={busyAction === 'rescrape'}
                disabled={isBusy}
                data-testid="review-convert-amateur-btn"
                onClick={() =>
                  onRescrape({
                    type: preferredAmateurCat.id,
                    title: '',
                    number: '',
                  })
                }
              >
                转为「{preferredAmateurCat.name}」清洗并翻译
              </Button>
            ) : onNavigateSettings ? (
              <Button
                size="xs"
                variant="secondary"
                disabled={isBusy}
                data-testid="review-add-amateur-btn"
                onClick={onNavigateSettings}
              >
                前往添加「日区素人」分类
              </Button>
            ) : undefined
          }
        >
          <span>
            {preferredAmateurCat
              ? `无番号的日区素人 / 同人资源可直接转为「${preferredAmateurCat.name}」：自动去广告、翻译中文片名并抽帧生成封面与 NFO；若该片实际有番号，也可在下方手填番号或粘贴详情页链接重刮。`
              : '若为无番号的日区素人 / 同人资源，建议在「设置 → 目录与分类」一键添加「日区素人」预设分类（自动清洗 + 外语标题翻译 + 抽帧封面），或在下方切换为其他清洗分类。'}
          </span>
        </Callout>
      ) : review.reason ? (
        extras.hasConflict ? (
          <Callout tone="danger" title="候选冲突 / 需人工确认">
            <span>{review.reason}</span>
          </Callout>
        ) : (
          <div className="u-flex u-items-center u-gap-2 u-wrap">
            <Badge variant="warn">{review.reason}</Badge>
          </div>
        )
      ) : null}

      {extras.warnings.length > 0 ? (
        <Callout
          tone="warn"
          title={`刮削告警 (${extras.warnings.length})`}
          actions={
            isPending ? (
              <Button
                size="xs"
                variant="secondary"
                loading={busyAction === 'rescrape'}
                disabled={isBusy || isUnclassified}
                title={isUnclassified ? '请先在下方选择目标类型' : undefined}
                onClick={() => onRescrape()}
              >
                <RotateCw size={12} aria-hidden="true" />
                重试刮削
              </Button>
            ) : undefined
          }
        >
          <ul className="u-m-0 u-grid u-gap-1" style={{ paddingLeft: '1rem' }}>
            {extras.warnings.map((w, i) => (
              <li key={`${i}-${w}`} className="u-break-word">
                {w}
              </li>
            ))}
          </ul>
        </Callout>
      ) : null}

      {/* 简介与标签预览（译文 vs 原文） */}
      {extras.summary || extras.tags.length > 0 || (movie?.genres?.length ?? 0) > 0 ? (
        <Stack gap="2">
          {extras.summary ? (
            <div className="t-meta u-break-word">
              {extras.summary.length > 180
                ? `${extras.summary.slice(0, 180)}…`
                : extras.summary}
              {extras.originalSummary && extras.originalSummary !== extras.summary ? (
                <div className="u-muted u-mt-1" title={extras.originalSummary}>
                  原文：{extras.originalSummary.length > 120 ? `${extras.originalSummary.slice(0, 120)}…` : extras.originalSummary}
                </div>
              ) : null}
            </div>
          ) : null}
          {extras.tags.length > 0 || (movie?.genres?.length ?? 0) > 0 ? (
            <Cluster gap="1">
              {Array.from(new Set([...(movie?.genres ?? []), ...extras.tags]))
                .slice(0, 8)
                .map((tag) => (
                  <span key={tag} className="badge">
                    {tag}
                  </span>
                ))}
            </Cluster>
          ) : null}
        </Stack>
      ) : null}

      {/* 4. 精简后的多源刮削候选 */}
      {shouldShowCandidates ? (
        <Stack gap="2">
          <div className="u-flex u-items-center u-between u-gap-2">
            <span className="t-label">{candidateLabel}</span>
            {extraCandidates.length > 0 ? (
              <button
                type="button"
                className="stitch-link-btn"
                onClick={() => setShowAllCandidates((v) => !v)}
              >
                {showAllCandidates ? <ChevronUp size={13} /> : <ChevronDown size={13} />}
                {showAllCandidates ? '收起多余候选' : `展开其余 ${extraCandidates.length} 个候选`}
              </button>
            ) : null}
          </div>
          <div
            role="group"
            aria-label="多源刮削匹配候选"
            className="u-grid-auto u-gap-2"
          >
            {visibleCandidates.map((cand) => {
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

      {/* 5. 动态表单（目标类型 / 番号 / 后缀标记 / 片名预览） */}
      <div className="u-grid u-gap-3">
        <div className={isNumberScrape ? 'stitch-review-form-3' : 'stitch-review-form-2'}>
          <label className="kk-field">
            <span className="t-label">目标类型</span>
            <select
              className="input"
              value={draft.type}
              disabled={isBusy}
              aria-label="目标类型"
              onChange={(e) => {
                const nextType = e.target.value;
                const nextMeta = getMeta(nextType);
                const nextIsNumberScrape =
                  Boolean(nextType.trim()) && isNumberScrapeCategory(nextMeta);
                const nextIsCleanOrArchive =
                  Boolean(nextType.trim()) && nextMeta.pipeline !== 'scrape';
                const hasCustomManualTitle =
                  Boolean(review.manual_title?.trim()) &&
                  !matchesRawSourceName(review.manual_title, review.source_name);
                const shouldClearAutoTitle =
                  (nextIsNumberScrape || nextIsCleanOrArchive) &&
                  !hasCustomManualTitle &&
                  matchesRawSourceName(draft.title, review.source_name);
                onDraftChange(
                  shouldClearAutoTitle ? { type: nextType, title: '' } : { type: nextType },
                  draft,
                );
              }}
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

          {isNumberScrape ? (
            <>
              <label className="kk-field">
                <span className="t-label">番号</span>
                <input
                  type="text"
                  className="input mono"
                  value={draft.number}
                  disabled={isBusy}
                  placeholder="如 SONE-666 或 SONE-666-C-4K-LTX"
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

              <label className="kk-field">
                <span className="t-label">附加后缀（分辨率/自定义）</span>
                <input
                  type="text"
                  className="input mono"
                  value={activeExtraSuffix}
                  disabled={isBusy}
                  placeholder="如 -4K-LTX"
                  aria-label="附加后缀"
                  onChange={(e) => onDraftChange({ extra_suffix: e.target.value }, draft)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && !isBusy) onRescrape();
                  }}
                />
              </label>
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
                    : catMeta.pipeline === 'clean'
                      ? '留空自动清洗广告域名与片名，或输入自定义标题…'
                      : isCleanOrArchive
                        ? `输入${catMeta.name}整理标题…`
                        : '先选择目标类型，或输入标题关键词…'
                }
                aria-label={isTpdb ? 'TPDB 搜索标题' : '手动标题'}
                onChange={(e) => onDraftChange({ title: e.target.value }, draft)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && !isBusy && !isUnclassified) onRescrape();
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
              placeholder={isTpdb ? '等待 TPDB 场景匹配结果' : '等待多源刮削片名'}
              aria-label="片名预览"
            />
          </label>
        ) : null}
      </div>

      {/* 6. Before / After Move Path Diff + 文件保留/保护/清理明细 */}
      <div className="stitch-diff-box" data-testid="review-path-diff">
        <div className="u-flex u-items-center u-between u-gap-2 u-wrap">
          <div className="u-flex u-items-center u-gap-2 u-wrap">
            <span className="t-label">整理路径预览</span>
            {dirty ? (
              <span className="stitch-pill is-warn">修改待重刮更新</span>
            ) : needsPlanBuild ? (
              <span className="stitch-pill is-warn">待生成计划（预估路径）</span>
            ) : null}
          </div>
          {isPending ? (
            <div className="u-flex u-items-center u-gap-2 u-wrap">
              <Button
                size="xs"
                variant="secondary"
                disabled={isBusy}
                data-testid="review-target-dir-pick"
                onClick={() => setTargetPickerOpen(true)}
              >
                <FolderInput size={12} aria-hidden="true" />
                {customTargetDir ? '更换目标' : '指定目标文件夹'}
              </Button>
              {customTargetDir ? (
                <Button
                  size="xs"
                  variant="ghost"
                  disabled={isBusy}
                  data-testid="review-target-dir-reset"
                  onClick={clearCustomTargetDir}
                >
                  恢复默认
                </Button>
              ) : null}
            </div>
          ) : null}
        </div>

        {customTargetDir ? (
          <div className="stitch-diff-target-bar" data-testid="review-target-dir-bar">
            <div className="stitch-diff-target-info">
              <span className="stitch-pill is-brand">自定义目标</span>
              <span className="mono trunc" title={customTargetDir}>
                {customTargetDir}
              </span>
            </div>
            {isPending ? (
              <div className="stitch-diff-target-controls">
                <Segmented<TargetDirMode>
                  ariaLabel="自定义目标目录模式"
                  value={customTargetDirMode}
                  onChange={(nextMode) => {
                    if (nextMode === customTargetDirMode || isBusy) return;
                    applyCustomTargetDir(customTargetDir, nextMode);
                  }}
                  options={PREVIEW_TARGET_DIR_MODE_OPTIONS.map((opt) => ({
                    ...opt,
                    disabled: isBusy,
                  }))}
                />
                <Button
                  size="xs"
                  variant="ghost"
                  disabled={isBusy}
                  aria-label="清除自定义目标文件夹"
                  title="清除自定义目标文件夹，恢复按分类默认目标库"
                  data-testid="review-target-dir-clear"
                  onClick={clearCustomTargetDir}
                >
                  <X size={12} aria-hidden="true" />
                  清除
                </Button>
              </div>
            ) : (
              <Badge variant="brand">
                {customTargetDirMode === 'nested' ? '建子目录' : '直接放入'}
              </Badge>
            )}
          </div>
        ) : null}

        <div className="stitch-diff-row">
          <span className="stitch-diff-tag is-old">原路径</span>
          <span className="stitch-diff-path" title={oldPath}>
            {oldPath}
          </span>
        </div>
        <div className="stitch-diff-row">
          <span className="stitch-diff-tag is-new">目标路径</span>
          <span className="stitch-diff-path" title={targetPath || '待补充番号，或切换至清洗分类生成目标路径'}>
            {targetPath ? (
              <SegmentedPath path={targetPath} />
            ) : (
              <span className="u-muted">待补充番号，或切换至清洗分类生成目标路径</span>
            )}
          </span>
        </div>

        <div className="stitch-diff-summary">
          <span
            className="u-inline-flex u-items-center u-gap-2 u-wrap"
            title={targetFiles.join('\n')}
          >
            <span className="u-inline-flex u-items-center u-gap-1 u-accent">
              <CheckCircle2 size={14} aria-hidden="true" />
              {hasOrganizePlan ? '保留' : '源目录'} {filesMeta.videos.length} 视频
              {filesMeta.subtitles.length > 0 ? ` · ${filesMeta.subtitles.length} 字幕` : ''}
              {filesMeta.attachments.length > 0 ? ` · ${filesMeta.attachments.length} 附件` : ''}
              {keptSize > 0 ? ` (${formatBytes(keptSize)})` : ''}
            </span>
            {filesMeta.protectedFiles.length > 0 ? (
              <span
                className="u-inline-flex u-items-center u-gap-1 u-warn"
                title={protectedSummaryTitle}
              >
                <ShieldAlert size={14} aria-hidden="true" />
                受保护文件 {filesMeta.protectedFiles.length} 项
              </span>
            ) : null}
          </span>

          <span className="u-inline-flex u-items-center u-gap-2">
            {norm.deletedFiles.length > 0 ? (
              <span
                className="u-inline-flex u-items-center u-gap-1 u-danger"
                title={norm.deletedFiles.join('\n')}
              >
                <Trash2 size={14} aria-hidden="true" />
                清理冗余 {norm.deletedFiles.length} 项
              </span>
            ) : (
              <span className="t-meta">
                {hasOrganizePlan ? '无冗余文件' : '尚未生成整理计划'}
              </span>
            )}
            <button
              type="button"
              className="stitch-link-btn"
              onClick={() => setShowFileDetails((v) => !v)}
            >
              {showFileDetails ? '收起明细' : '文件明细'}
            </button>
          </span>
        </div>

        {showFileDetails || filesMeta.protectedFiles.length > 0 ? (
          <div className="stitch-file-buckets" data-testid="review-file-buckets">
            <div className="stitch-file-bucket">
              <span className="t-label u-accent">
                {hasOrganizePlan
                  ? `保留视频 / 字幕 / 附件 (${targetFiles.length})`
                  : `源目录全部文件 (${targetFiles.length}，尚未生成整理计划)`}
              </span>
              <ul className="stitch-file-list">
                {filesMeta.videos.map((f) => (
                  <li key={`v-${f}`} title={f}>
                    [视频] {f}
                  </li>
                ))}
                {filesMeta.subtitles.map((f) => (
                  <li key={`s-${f}`} title={f}>
                    [字幕] {f}
                  </li>
                ))}
                {filesMeta.attachments.map((f) => (
                  <li key={`a-${f}`} title={f}>
                    [附件] {f}
                  </li>
                ))}
                {targetFiles.length === 0 ? <li className="u-muted">—</li> : null}
              </ul>
            </div>

            {filesMeta.protectedFiles.length > 0 ? (
              <div className="stitch-file-bucket">
                <span className="t-label u-warn" title={protectedHint}>
                  受保护未知文件 ({filesMeta.protectedFiles.length})
                </span>
                <span className="t-meta">{protectedHint}</span>
                <ul className="stitch-file-list">
                  {filesMeta.protectedFiles.map((f, idx) => (
                    <li
                      key={`p-${f.name}-${idx}`}
                      className="u-flex u-items-center u-gap-1 u-min-w-0"
                      title={`${f.name}${f.size && f.size > 0 ? ` (${formatBytes(f.size)})` : ''} — ${protectedHint}`}
                    >
                      <span className="trunc">[保护] {f.name}</span>
                      {f.size && f.size > 0 ? (
                        <span className="u-shrink-0 u-muted">· {formatBytes(f.size)}</span>
                      ) : null}
                    </li>
                  ))}
                </ul>
              </div>
            ) : null}

            {filesMeta.deleted.length > 0 ? (
              <div className="stitch-file-bucket">
                <span className="t-label u-danger">
                  待清理广告/冗余 ({filesMeta.deleted.length})
                </span>
                <ul className="stitch-file-list">
                  {filesMeta.deleted.map((f) => (
                    <li key={`d-${f}`} title={f}>
                      [清理] {f}
                    </li>
                  ))}
                </ul>
              </div>
            ) : null}
          </div>
        ) : null}
      </div>

      {/* 7. 高级折叠区（精准重刮选项 + 字段来源溯源，均默认折叠） */}
      {isPending || extras.fieldTraces.length > 0 ? (
        <Stack gap="2">
          {isPending ? (
            <div>
              <button
                type="button"
                className="stitch-link-btn"
                data-testid="review-advanced-toggle"
                onClick={() => setShowAdvancedRescrape((v) => !v)}
              >
                {showAdvancedRescrape ? <ChevronUp size={13} /> : <ChevronDown size={13} />}
                精准重刮选项（指定详情页链接 / 勾选数据源 / 字段锁定）
                {selectedProviders.length > 0 ? ` · ${selectedProviders.length} 源` : ''}
                {lockedFieldCount > 0 ? ` · ${lockedFieldCount} 锁` : ''}
              </button>

              {showAdvancedRescrape ? (
                <div className="stitch-rescrape-advanced u-mt-2" data-testid="review-rescrape-advanced">
                  <label className="kk-field">
                    <span className="t-label u-inline-flex u-items-center u-gap-1">
                      <Link2 size={12} aria-hidden="true" />
                      指定详情页链接（可选，留空按番号/关键词刮削）
                    </span>
                    <div className="u-flex u-items-center u-gap-2">
                      <input
                        type="url"
                        className="input mono u-flex-1"
                        value={draft.url ?? ''}
                        disabled={isBusy}
                        placeholder="https://www.javbus.com/... 或 https://www.dmm.co.jp/..."
                        aria-label="指定详情页链接"
                        onChange={(e) => onDraftChange({ url: e.target.value }, draft)}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter' && !isBusy) onRescrape();
                        }}
                      />
                      {(draft.url ?? '').trim() ? (
                        <Button
                          size="sm"
                          disabled={isBusy}
                          onClick={() => onRescrape({ url: (draft.url ?? '').trim() })}
                        >
                          按链接刮削
                        </Button>
                      ) : null}
                    </div>
                  </label>

                  {isNumberScrape ? (
                    <label className="kk-field">
                      <span className="t-label">手动标题覆盖（可选）</span>
                      <input
                        type="text"
                        className="input"
                        value={draft.title}
                        disabled={isBusy}
                        placeholder="留空则使用刮削片名"
                        aria-label="手动标题覆盖"
                        onChange={(e) => onDraftChange({ title: e.target.value }, draft)}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter' && !isBusy) onRescrape();
                        }}
                      />
                    </label>
                  ) : null}

                  <div className="kk-field">
                    <div className="u-flex u-items-center u-between u-gap-2">
                      <span className="t-label">数据源勾选（留空使用全局优先级）</span>
                      {selectedProviders.length > 0 ? (
                        <button
                          type="button"
                          className="stitch-link-btn"
                          disabled={isBusy}
                          onClick={() => onDraftChange({ providers: [] }, draft)}
                        >
                          清空重选
                        </button>
                      ) : null}
                    </div>
                    <div className="stitch-provider-chips" role="group" aria-label="勾选刮削数据源">
                      {providerList.map((prov) => {
                        const pressed = selectedProviders.some(
                          (p) => p.toUpperCase() === prov.id.toUpperCase(),
                        );
                        return (
                          <button
                            key={prov.id}
                            type="button"
                            className="stitch-provider-chip"
                            aria-pressed={pressed}
                            disabled={isBusy}
                            title={prov.enabled ? `${prov.name}（已启用）` : `${prov.name}（全局未启用，勾选可强制本次使用）`}
                            onClick={() => toggleProvider(prov.id)}
                          >
                            {prov.name}
                            {!prov.enabled ? <span className="u-muted">*</span> : null}
                          </button>
                        );
                      })}
                    </div>
                  </div>

                  <div className="kk-field">
                    <div className="u-flex u-items-center u-between u-gap-2">
                      <span className="t-label">锁定字段（重刮时保留现有值不被覆盖）</span>
                      {lockedFieldCount > 0 ? (
                        <button
                          type="button"
                          className="stitch-link-btn"
                          disabled={isBusy}
                          onClick={() => onDraftChange({ locked_fields: [] }, draft)}
                        >
                          全部解锁
                        </button>
                      ) : null}
                    </div>
                    <div className="stitch-provider-chips" role="group" aria-label="锁定元数据字段">
                      {LOCKABLE_FIELD_OPTIONS.map((f) => {
                        const pressed = isFieldLocked(lockedFields, f.id);
                        return (
                          <button
                            key={f.id}
                            type="button"
                            className="stitch-lock-btn"
                            aria-pressed={pressed}
                            disabled={isBusy}
                            onClick={() => toggleLockedField(f.id)}
                          >
                            {pressed ? <Lock size={11} /> : <Unlock size={11} />}
                            {f.label}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                </div>
              ) : null}
            </div>
          ) : null}

          {extras.fieldTraces.length > 0 ? (
            <Stack gap="2">
              <div className="u-flex u-items-center u-between u-gap-2">
                <button
                  type="button"
                  className="stitch-link-btn"
                  onClick={() => setShowTraces((v) => !v)}
                >
                  {showTraces ? <ChevronUp size={13} /> : <ChevronDown size={13} />}
                  字段来源溯源 ({extras.fieldTraces.length})
                  {lockedFieldCount > 0 ? ` · 已锁定 ${lockedFieldCount}` : ''}
                </button>
                {extras.providerTraces.length > 0 ? (
                  <span className="t-meta tnum">
                    数据源响应 {extras.providerTraces.filter((t) => t.ok).length}/
                    {extras.providerTraces.length}
                  </span>
                ) : null}
              </div>

              {showTraces ? (
                <div className="stitch-trace-grid" data-testid="review-field-traces">
                  {extras.fieldTraces.map((trace) => {
                    const isLocked = isFieldLocked(lockedFields, trace.field);
                    const hasDiffTrans =
                      Boolean(trace.original_value) &&
                      Boolean(trace.translated_value) &&
                      trace.original_value !== trace.translated_value;
                    const reasonText = formatFieldTraceReason(trace.reason);
                    return (
                      <div key={trace.field} className="stitch-trace-card">
                        <div className="stitch-trace-head">
                          <span className="u-inline-flex u-items-center u-gap-1 u-min-w-0">
                            <strong className="t-label">{fieldTraceLabel(trace.field)}</strong>
                            {trace.provider ? (
                              <span className="badge b-accent mono">{trace.provider}</span>
                            ) : null}
                            {(() => {
                              const sourceHref = safeExternalHref(trace.source_url);
                              if (!sourceHref) return null;
                              return (
                                <a
                                  href={sourceHref}
                                  target="_blank"
                                  rel="noreferrer"
                                  className="t-meta"
                                  title={sourceHref}
                                  aria-label={`查看 ${fieldTraceLabel(trace.field)} 来源页面`}
                                >
                                  <ExternalLink size={12} aria-hidden="true" />
                                </a>
                              );
                            })()}
                          </span>
                          <button
                            type="button"
                            className="stitch-lock-btn"
                            aria-pressed={isLocked}
                            disabled={isBusy}
                            title={isLocked ? '点击解锁该字段，下次重刮将覆盖' : '点击锁定该字段，下次重刮保持不变'}
                            onClick={() => toggleLockedField(trace.field)}
                          >
                            {isLocked ? <Lock size={11} /> : <Unlock size={11} />}
                            {isLocked ? '已锁定' : '锁定'}
                          </button>
                        </div>

                        {hasDiffTrans ? (
                          <div className="t-meta u-grid u-gap-1">
                            <span className="trunc" title={trace.translated_value}>
                              译：{trace.translated_value}
                            </span>
                            <span className="trunc u-muted" title={trace.original_value}>
                              原：{trace.original_value}
                            </span>
                          </div>
                        ) : trace.original_value || trace.translated_value ? (
                          <div
                            className="t-meta trunc"
                            title={trace.translated_value || trace.original_value}
                          >
                            {trace.translated_value || trace.original_value}
                          </div>
                        ) : null}

                        {reasonText ? (
                          <div className="t-meta u-muted trunc" title={reasonText}>
                            {reasonText}
                          </div>
                        ) : null}

                        {trace.candidates && trace.candidates.length > 1 ? (
                          <div className="t-meta u-muted trunc" title={trace.candidates.map((c) => `${c.provider}: ${c.value}`).join('\n')}>
                            多源候选：{trace.candidates.map((c) => c.provider).join(' / ')}
                          </div>
                        ) : null}
                      </div>
                    );
                  })}
                </div>
              ) : null}
            </Stack>
          ) : null}
        </Stack>
      ) : null}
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
              disabled={isBusy || engineRunning || blockAction}
              title={
                blockOrganizeWithoutNumber
                  ? '未识别出日区番号，请先补充番号/详情页链接，或切换至清洗分类'
                  : blockOrganizeUnclassified
                    ? '请先选择目标类型后再执行试运行'
                    : needsPlanBuild || dirty
                      ? '将先按当前表单生成整理计划并执行单条试运行（无需勾选左侧列表）'
                      : '仅对当前条目执行单条试运行，不会移动或删除文件'
              }
              onClick={onDryRun}
            >
              试运行
            </Button>
            <Button
              size="sm"
              loading={busyAction === 'rescrape'}
              disabled={isBusy || isUnclassified}
              title={isUnclassified ? '请先在上方选择目标类型' : undefined}
              onClick={() => onRescrape()}
            >
              <RotateCw size={13} aria-hidden="true" />
              {isUnclassified
                ? '请先选分类'
                : isCleanOrArchive
                  ? '应用标题'
                  : isTpdb
                    ? '搜索 / 重刮'
                    : '重新刮削'}
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={busyAction === 'live'}
              disabled={isBusy || engineRunning || blockAction}
              data-testid="review-confirm-btn"
              title={
                blockOrganizeWithoutNumber
                  ? '未识别出日区番号，请先补充番号/详情页链接，或切换至清洗分类'
                  : blockOrganizeUnclassified
                    ? '请先选择目标类型后再执行整理'
                    : dirty
                      ? '检测到未应用的修改，点击将先更新预览'
                      : needsPlanBuild
                        ? '当前条目尚未生成可执行整理计划，点击将先生成并刷新预览'
                        : undefined
              }
              onClick={(e) => onLiveOrganize(e)}
            >
              {dirty ? '应用修改并预览' : needsPlanBuild ? '生成计划并预览' : '开始整理'}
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

  return (
    <>
      <div className="stitch-review-detail-body">{bodyContent}</div>
      <footer className="stitch-review-detail-foot">{footerActions}</footer>
      <DirPickerDialog
        open={targetPickerOpen}
        title="选择目标文件夹"
        initialRef={targetPickerInitialRef}
        backend={backend}
        onClose={() => setTargetPickerOpen(false)}
        onSelect={(picked) => {
          const clean = picked.trim();
          if (!clean) return;
          applyCustomTargetDir(clean, customTargetDirMode);
        }}
      />
    </>
  );
}

const ARCHIVE_ENTRY_NAME_RE =
  /\.(?:part\d+\.rar|7z\.\d{3}|zip\.\d{3}|rar\.\d{3}|zip|rar|7z|tar|gz|tgz|bz2|tbz2|xz|txz|iso|cab|r\d{2,3}|z\d{2,3}|\d{3})$/i;

/** 检测文件名是否为常见压缩包或分卷压缩包后缀（忽略大小写） */
export function isArchiveEntryName(name: string): boolean {
  const trimmed = name.trim();
  return trimmed.length > 0 && ARCHIVE_ENTRY_NAME_RE.test(trimmed);
}

export interface InboxUnscrapedInspectorProps {
  entry: InboxEntry;
  draft: DraftEdit;
  backend?: string;
  busyAction?: string;
  engineRunning: boolean;
  childState?: ChildCacheEntry;
  onDraftChange: (patch: Partial<DraftEdit>, fallback: DraftEdit) => void;
  onPrepare: () => void;
  onDryRun: () => void;
  onLiveOrganize: (event?: MouseEvent<HTMLButtonElement>) => void;
  onDismiss: () => void;
  onRestore: () => void;
  onInspectChildren?: (entry: InboxEntry) => void;
  onExtractArchive?: (target: {
    parentRef: string;
    itemId: string;
    itemName: string;
    isDir?: boolean;
    forceArchive?: boolean;
  }) => void;
}

/** 尚未刮削的收件箱条目：同款核验版式，主操作为「刮削预览」 */
export function InboxUnscrapedInspector({
  entry,
  draft,
  backend,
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
  onExtractArchive,
}: InboxUnscrapedInspectorProps) {
  const { categories, getMeta } = useCategories();
  const [targetPickerOpen, setTargetPickerOpen] = useState(false);
  const isBusy = Boolean(busyAction);
  const catMeta = getMeta(draft.type);
  const customTargetDir = (draft.target_dir ?? '').trim();
  const customTargetDirMode: TargetDirMode =
    draft.target_dir_mode === 'nested' ? 'nested' : 'direct';
  const pickerInitialRef =
    customTargetDir ||
    catMeta.config?.library_dir ||
    categories.find((c) => c.enabled && c.library_dir)?.library_dir ||
    '';
  const isUnclassified = !draft.type.trim();
  const isScrape = !isUnclassified && catMeta.pipeline === 'scrape';
  const isNumberScrape = isScrape && isNumberScrapeCategory(catMeta);
  const isTpdb = isScrape && catMeta.scraper === 'tpdb';
  const isDismissed = entry.review_status === 'dismissed';
  const guessSuffix = isNumberScrape ? compactSuffixBadge(entry.guess_suffix) : null;
  const code = entry.guess_number || (isNumberScrape ? '待识别' : catMeta.name);
  const isArchiveFile = !entry.is_dir && isArchiveEntryName(entry.source_name);
  const dirHasArchive = Boolean(
    entry.is_dir &&
      childState?.items.some((c) => !c.is_dir && isArchiveEntryName(c.name)),
  );

  return (
    <>
      <div className="stitch-review-detail-body">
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
          {isArchiveFile || dirHasArchive || guessSuffix || entry.settling ? (
            <div className="row-title u-wrap">
              {isArchiveFile ? (
                <Badge variant="brand">压缩包</Badge>
              ) : dirHasArchive ? (
                <Badge variant="brand">含压缩包</Badge>
              ) : null}
              {guessSuffix ? (
                <Badge variant={guessSuffix.variant}>
                  <span title={guessSuffix.title}>{guessSuffix.text}</span>
                </Badge>
              ) : null}
              {entry.settling ? (
                <Badge variant="warn">
                  <AlertTriangle size={11} aria-hidden="true" />
                  <span title="自动整理会等待静置期结束；手动预览与整理可直接操作">
                    静置中 · 手动可操作
                  </span>
                </Badge>
              ) : null}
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
              onChange={(e) => {
                const nextType = e.target.value;
                const nextMeta = getMeta(nextType);
                const nextIsUnclassified = !nextType.trim();
                const nextIsNumberScrape =
                  !nextIsUnclassified && isNumberScrapeCategory(nextMeta);
                const nextIsClean = !nextIsUnclassified && nextMeta.pipeline === 'clean';
                const autoTitle = (entry.guess_clean_title || '').trim();
                const isRawTitle = matchesRawSourceName(draft.title, entry.source_name);
                if (nextIsNumberScrape && (draft.title.trim() === autoTitle || isRawTitle)) {
                  onDraftChange({ type: nextType, title: '' }, draft);
                } else if (nextIsClean && isRawTitle) {
                  onDraftChange({ type: nextType, title: autoTitle }, draft);
                } else if (!nextIsUnclassified && !nextIsNumberScrape && !draft.title.trim() && autoTitle) {
                  onDraftChange({ type: nextType, title: autoTitle }, draft);
                } else {
                  onDraftChange({ type: nextType }, draft);
                }
              }}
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
              {isNumberScrape ? '番号' : isTpdb ? '标题 / 搜索关键词' : '整理标题'}
            </span>
            {isNumberScrape ? (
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
                      : catMeta.pipeline === 'clean'
                        ? '留空自动清洗广告域名与片名，或输入自定义标题…'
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
                预览
              </Button>
            </div>
          ) : null}
        </div>

        {!isDismissed ? (
          <div className="stitch-diff-box" data-testid="unscraped-target-dir-box">
            <div className="u-flex u-items-center u-between u-gap-2 u-wrap">
              <div className="u-flex u-items-center u-gap-2 u-wrap">
                <span className="t-label">目标文件夹</span>
                {!customTargetDir ? (
                  <span className="t-meta">按分类默认目标库</span>
                ) : null}
              </div>
              <div className="u-flex u-items-center u-gap-2 u-wrap">
                <Button
                  size="xs"
                  variant="secondary"
                  disabled={isBusy}
                  data-testid="unscraped-target-dir-pick"
                  onClick={() => setTargetPickerOpen(true)}
                >
                  <FolderInput size={12} aria-hidden="true" />
                  {customTargetDir ? '更换目标' : '选择目标文件夹'}
                </Button>
                {customTargetDir ? (
                  <Button
                    size="xs"
                    variant="ghost"
                    disabled={isBusy}
                    data-testid="unscraped-target-dir-reset"
                    onClick={() =>
                      onDraftChange({ target_dir: '', target_dir_mode: 'direct' }, draft)
                    }
                  >
                    恢复默认
                  </Button>
                ) : null}
              </div>
            </div>

            {customTargetDir ? (
              <div className="stitch-diff-target-bar" data-testid="unscraped-target-dir-bar">
                <div className="stitch-diff-target-info">
                  <span className="stitch-pill is-brand">自定义目标</span>
                  <span className="mono trunc" title={customTargetDir}>
                    {customTargetDir}
                  </span>
                </div>
                <div className="stitch-diff-target-controls">
                  <Segmented<TargetDirMode>
                    ariaLabel="自定义目标目录模式"
                    value={customTargetDirMode}
                    onChange={(nextMode) => {
                      if (nextMode === customTargetDirMode || isBusy) return;
                      onDraftChange(
                        { target_dir: customTargetDir, target_dir_mode: nextMode },
                        draft,
                      );
                    }}
                    options={PREVIEW_TARGET_DIR_MODE_OPTIONS}
                  />
                </div>
              </div>
            ) : null}
          </div>
        ) : null}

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
      </div>

      <footer className="stitch-review-detail-foot">
        <div className="u-flex u-items-center u-gap-2 u-wrap">
          {!isDismissed ? (
            <Button
              size="sm"
              className="btn-danger"
              loading={busyAction === 'dismiss'}
              disabled={isBusy}
              onClick={onDismiss}
            >
              忽略
            </Button>
          ) : null}
        </div>

        <div className="u-flex u-items-center u-gap-2 u-wrap">
          {isDismissed ? (
            <Button
              size="sm"
              loading={busyAction === 'restore'}
              disabled={isBusy}
              onClick={onRestore}
            >
              恢复待确认
            </Button>
          ) : (
            <>
              {onExtractArchive && (isArchiveFile || dirHasArchive) ? (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={isBusy}
                  data-testid="inbox-inspector-extract-btn"
                  onClick={() =>
                    onExtractArchive({
                      parentRef: entry.inbox_ref,
                      itemId: entry.source_id,
                      itemName: entry.source_name,
                      isDir: entry.is_dir,
                      ...(entry.is_dir ? {} : { forceArchive: false }),
                    })
                  }
                >
                  <FileArchive size={14} aria-hidden="true" />
                  {entry.is_dir ? '解压目录内压缩包' : '解压压缩包'}
                </Button>
              ) : null}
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
                variant="primary"
                loading={busyAction === 'live'}
                disabled={isBusy || engineRunning}
                onClick={onLiveOrganize}
              >
                开始整理
              </Button>
            </>
          )}
        </div>
      </footer>
      <DirPickerDialog
        open={targetPickerOpen}
        title="选择目标文件夹"
        backend={backend || 'cd2'}
        initialRef={pickerInitialRef}
        onClose={() => setTargetPickerOpen(false)}
        onSelect={(ref) => {
          setTargetPickerOpen(false);
          const nextDir = ref.trim();
          if (!nextDir) return;
          onDraftChange(
            { target_dir: nextDir, target_dir_mode: customTargetDirMode },
            draft,
          );
        }}
      />
    </>
  );
}
