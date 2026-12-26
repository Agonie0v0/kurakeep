import { getCategoryMeta, organizeModeLabel, type CategoryMeta } from '../../lib/categories';
import { canonicalLockField, normalizeLockedFields } from '../../lib/fieldLocks';
import { normalizeReviewItem } from '../../lib/format';
import type {
  CategoryConfig,
  FieldTrace,
  InboxChildItem,
  InboxEntry,
  InboxTabId,
  InboxTargetItem,
  ProviderTrace,
  ReviewItem,
  TargetDirMode,
} from '../../types/api';

export type InboxTab = 'browse' | 'queue';
export type InboxSubRoute = InboxTabId;
export type RouteFilter = string;
export type TypeFilter = string;
export type QueueStatusFilter = 'pending' | 'approved' | 'dismissed' | 'all';
export type SuffixValue = '' | '-U' | '-C' | '-UC';

export interface DraftEdit {
  number: string;
  title: string;
  type: string;
  suffix?: SuffixValue;
  extra_suffix?: string;
  url?: string;
  providers?: string[];
  locked_fields?: string[];
  target_dir?: string;
  target_dir_mode?: TargetDirMode;
}

export interface RescrapeOverride {
  type?: string;
  provider?: string;
  movie_id?: string;
  number?: string;
  url?: string;
  providers?: string[];
  locked_fields?: string[];
  title?: string;
  target_dir?: string;
  target_dir_mode?: TargetDirMode | '';
}

export type ReviewFieldTrace = FieldTrace;
export type ReviewProviderTrace = ProviderTrace;

export const LOCKABLE_FIELD_OPTIONS: readonly { id: string; label: string }[] = [
  { id: 'title', label: '片名' },
  { id: 'original_title', label: '原标题' },
  { id: 'actors', label: '演员' },
  { id: 'poster', label: '海报' },
  { id: 'cover', label: '封面' },
  { id: 'summary', label: '简介' },
  { id: 'genres', label: '类型' },
  { id: 'tags', label: '标签' },
  { id: 'score', label: '评分' },
  { id: 'release_date', label: '发行日' },
  { id: 'director', label: '导演' },
  { id: 'maker', label: '片商' },
  { id: 'series', label: '系列' },
];

const FIELD_LABEL_MAP: Record<string, string> = Object.fromEntries(
  LOCKABLE_FIELD_OPTIONS.map((o) => [o.id, o.label]),
);

const FIELD_TRACE_LABEL_MAP: Record<string, string> = {
  ...FIELD_LABEL_MAP,
  number: '番号',
  original_number: '原番号',
  title: '片名',
  translated_title: '译名',
  original_title: '原标题',
  summary: '简介',
  plot: '简介',
  translated_summary: '译文简介',
  original_summary: '原文简介',
  director: '导演',
  maker: '片商',
  studio: '片商',
  label: '发行商',
  series: '系列',
  set: '系列',
  release_date: '发行日',
  year: '年份',
  homepage: '详情页',
  website: '详情页',
  trailer_url: '预告片',
  trailer: '预告片',
  cover_url: '封面',
  cover: '封面',
  big_cover_url: '高清封面',
  poster_url: '海报',
  poster: '海报',
  hd_poster_url: '高清海报',
  thumb_url: '缩略图',
  thumb: '缩略图',
  big_thumb_url: '高清缩略图',
  runtime: '时长',
  score: '评分',
  rating: '评分',
  votes: '评分人数',
  actors: '演员',
  genres: '类型',
  tags: '标签',
  extra_fanart: '剧照',
};

export function fieldTraceLabel(field: string): string {
  const raw = field.trim().toLowerCase();
  if (!raw) return field;
  if (FIELD_TRACE_LABEL_MAP[raw]) return FIELD_TRACE_LABEL_MAP[raw];
  const canon = canonicalLockField(raw);
  return FIELD_TRACE_LABEL_MAP[canon] ?? field;
}

const FIELD_TRACE_REASON_MAP: Record<string, string> = {
  'only source with a value': '仅该数据源提供',
  'highest-priority non-empty value': '按优先级采用主源',
  'highest-priority non-empty actor list': '按优先级采用演员表',
  'actor aliases applied': '已应用演员别名',
  'tag aliases/blacklist applied': '已应用标签映射与过滤',
  'same filtered union as genres': '与类型一致（已去重过滤）',
  translated: '已自动翻译',
  'translation supplied by source': '数据源自带译文',
  'locked by user': '用户已锁定',
  'existing value preserved': '保留原有值',
  'existing year preserved': '保留原有年份',
  'top-priority source number': '采用主源番号',
  'canonical form of parsed number': '使用标准规范番号',
};

function translateFieldTraceReasonSegment(segment: string): string {
  const trimmed = segment.trim();
  if (!trimmed) return '';
  const low = trimmed.toLowerCase();
  if (FIELD_TRACE_REASON_MAP[low]) {
    return FIELD_TRACE_REASON_MAP[low];
  }
  const unionCapped = trimmed.match(/^union of (\d+) sources?,\s*capped at (\d+)$/i);
  if (unionCapped) {
    return `合并 ${unionCapped[1]} 个数据源（上限 ${unionCapped[2]} 张）`;
  }
  const unionPlain = trimmed.match(/^union of (\d+) sources?$/i);
  if (unionPlain) {
    return `合并 ${unionPlain[1]} 个数据源`;
  }
  const verified = trimmed.match(/^verified against (.+)$/i);
  if (verified) {
    return `已与 ${verified[1]!.trim()} 核验`;
  }
  return trimmed;
}

export function formatFieldTraceReason(reason?: string | null): string {
  const raw = (reason || '').trim();
  if (!raw) return '';
  return raw
    .split(';')
    .map(translateFieldTraceReasonSegment)
    .filter(Boolean)
    .join(' · ');
}

function normalizeMatchNumber(raw?: string | null): string {
  return (raw || '').trim().toUpperCase().replace(/[\s_-]+/g, '');
}

export function candidateMatchesNumber(
  candNumber?: string | null,
  targetNumber?: string | null,
): boolean {
  const left = normalizeMatchNumber(candNumber);
  const right = normalizeMatchNumber(targetNumber);
  if (!left || !right) return false;
  return left === right;
}

export function isNumberScrapeCategory(
  catMeta: Pick<CategoryMeta, 'pipeline' | 'scraper'>,
): boolean {
  return catMeta.pipeline === 'scrape' && catMeta.scraper !== 'tpdb';
}

export interface ChildCacheEntry {
  loading: boolean;
  items: InboxChildItem[];
  error: string;
}

export type ConfirmActionState =
  | {
      kind: 'inbox-organize';
      targets: InboxTargetItem[];
      label: string;
      isAllVisible?: boolean;
    }
  | {
      kind: 'inbox-unscraped-with-draft';
      entry: InboxEntry;
    }
  | {
      kind: 'inbox-dismiss';
      entries: InboxEntry[];
      isBatch: boolean;
      label: string;
    }
  | {
      kind: 'review-approve-one';
      item: ReviewItem;
      browseKey?: string;
      hasPendingEdits?: boolean;
    }
  | {
      kind: 'review-approve-batch';
      ids: number[];
      planIds: Record<number, number>;
      isAllVisible?: boolean;
    }
  | {
      kind: 'review-dismiss-one';
      item: ReviewItem;
    };

export function routeBadgeVariant(routeHint: string): 'coral' | 'brand' | 'neutral' {
  if (routeHint === 'jav') return 'coral';
  if (routeHint === 'cn') return 'brand';
  return 'neutral';
}

export function normalizeExtraSuffix(raw?: string | null): string {
  const parts = (raw || '')
    .trim()
    .split(/[-_\s]+/)
    .map((p) => p.replace(/[\\/:*?"<>|]/g, '').trim())
    .filter(Boolean);
  if (parts.length === 0) return '';
  const seen = new Set<string>();
  const out: string[] = [];
  for (const p of parts) {
    const up = p.toUpperCase();
    if (up === 'C' || up === 'U' || up === 'UC' || up === 'CU') continue;
    const key = up;
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(p);
  }
  return out.length > 0 ? `-${out.join('-')}` : '';
}

export function splitSuffixParts(raw?: string | null): {
  base: SuffixValue;
  extra: string;
} {
  const tokens = (raw || '')
    .trim()
    .replace(/^-+/, '')
    .split('-')
    .map((s) => s.trim())
    .filter(Boolean);
  let hasU = false;
  let hasC = false;
  const extras: string[] = [];
  const seenExtra = new Set<string>();
  for (const tok of tokens) {
    const up = tok.toUpperCase();
    if (up === 'UC' || up === 'CU') {
      hasU = true;
      hasC = true;
      continue;
    }
    if (up === 'U') {
      hasU = true;
      continue;
    }
    if (up === 'C') {
      hasC = true;
      continue;
    }
    if (!seenExtra.has(up)) {
      seenExtra.add(up);
      extras.push(tok);
    }
  }
  const base: SuffixValue =
    hasU && hasC ? '-UC' : hasU ? '-U' : hasC ? '-C' : '';
  const extra = extras.length > 0 ? `-${extras.join('-')}` : '';
  return { base, extra };
}

export function combineSuffixParts(
  base?: SuffixValue | string | null,
  extra?: string | null,
): string {
  const normBase = normalizeSuffixChip(base);
  const normExtra = normalizeExtraSuffix(extra);
  return `${normBase}${normExtra}`;
}

export function normalizeSuffixChip(raw?: string | null): SuffixValue {
  return splitSuffixParts(raw).base;
}

export interface ReviewConfidenceInfo {
  text: string;
  tone: 'brand' | 'warn' | 'ok' | 'neutral';
  scorePct?: number;
}

export function computeReviewConfidence(item: ReviewItem): ReviewConfidenceInfo {
  if (item.status === 'approved') return { text: '已入库', tone: 'ok' };
  if (item.status === 'dismissed') return { text: '已忽略', tone: 'neutral' };

  const norm = normalizeReviewItem(item);
  const rawScore = norm.movie?.score ?? norm.candidates[0]?.score;
  if (typeof rawScore === 'number' && Number.isFinite(rawScore) && rawScore > 0) {
    const pct = rawScore <= 10 ? Math.round(rawScore * 10) : Math.min(100, Math.round(rawScore));
    return {
      text: `${pct}%`,
      tone: pct >= 85 ? 'brand' : 'warn',
      scorePct: pct,
    };
  }
  if (norm.movie) {
    return { text: '已匹配', tone: 'brand' };
  }
  return { text: '待确认', tone: 'warn' };
}

export function stripSourceExt(name?: string | null): string {
  const trimmed = (name || '').trim();
  if (!trimmed) return '';
  return trimmed.replace(/\.[A-Za-z0-9]{1,8}$/, '').trim();
}

export function matchesRawSourceName(
  title?: string | null,
  sourceName?: string | null,
): boolean {
  const t = (title || '').trim().toLowerCase();
  const raw = (sourceName || '').trim().toLowerCase();
  if (!t || !raw) return false;
  if (t === raw) return true;
  const stripped = stripSourceExt(raw);
  if (stripped && t === stripped) return true;
  const legacyStripped = raw.replace(/\.[^.]+$/, '').trim();
  if (legacyStripped && t === legacyStripped) return true;
  return false;
}

function defaultCnTitleFromReview(item: ReviewItem): string {
  const manual = (item.manual_title || '').trim();
  if (manual && !matchesRawSourceName(manual, item.source_name)) {
    return manual;
  }
  const dir = (item.preview_target_dir || '').replace(/[\\/]+$/, '');
  if (dir) {
    const seg = dir.split(/[\\/]/).filter(Boolean).pop();
    if (seg) return seg;
  }
  return '';
}

export function getDefaultDraftForReview(
  item: ReviewItem,
  categories?: readonly CategoryConfig[],
): DraftEdit {
  const type = (item.manual_type || item.detected_type || '').trim().toLowerCase();
  const extras = parseReviewScrapedExtras(item);
  const number = (item.manual_number || item.detected_number || '').trim();
  const isUnclassified = type === '';
  const categoryKnown = Boolean(
    type && categories?.some((c) => c.id.trim().toLowerCase() === type),
  );
  const isNumberScrape =
    !isUnclassified &&
    (categories
      ? isNumberScrapeCategory(getCategoryMeta(categories, type))
      : type === 'jav');
  const hasScrapedMovie = Boolean(normalizeReviewItem(item).movie);
  const suppressAutoCnTitle =
    isUnclassified ||
    isNumberScrape ||
    (!categoryKnown && (number !== '' || hasScrapedMovie));
  const suffixParts = splitSuffixParts(item.jav_suffix);
  const rawManualTitle = (item.manual_title || '').trim();
  const cleanManualTitle = matchesRawSourceName(rawManualTitle, item.source_name)
    ? ''
    : rawManualTitle;
  return {
    number,
    title: suppressAutoCnTitle ? cleanManualTitle : defaultCnTitleFromReview(item),
    type,
    suffix: suffixParts.base,
    extra_suffix: suffixParts.extra,
    url: '',
    providers: [],
    locked_fields: extras.lockedFields,
    target_dir: (item.manual_target_dir || '').trim(),
    target_dir_mode: item.manual_target_dir_mode === 'nested' ? 'nested' : 'direct',
  };
}

export function getDraftForReview(
  drafts: Record<number, DraftEdit>,
  item: ReviewItem,
  categories?: readonly CategoryConfig[],
): DraftEdit {
  const existing = drafts[item.id];
  if (existing) return existing;
  return getDefaultDraftForReview(item, categories);
}

function normalizeStringListKey(
  list: readonly string[] | undefined,
  mode: 'lower' | 'upper',
): string {
  if (!list || list.length === 0) return '';
  return Array.from(
    new Set(
      list
        .map((s) => (mode === 'upper' ? s.trim().toUpperCase() : s.trim().toLowerCase()))
        .filter(Boolean),
    ),
  )
    .sort()
    .join('\u0000');
}

export function hasPendingReviewEdits(
  item: ReviewItem,
  draft: DraftEdit,
  categories: readonly CategoryConfig[],
): boolean {
  const baseline = getDefaultDraftForReview(item, categories);
  const catMeta = getCategoryMeta(categories, draft.type);
  const isUnclassified = !draft.type.trim();
  const isNumberScrape = !isUnclassified && isNumberScrapeCategory(catMeta);
  const draftSuffix = isNumberScrape
    ? combineSuffixParts(draft.suffix ?? baseline.suffix, draft.extra_suffix ?? baseline.extra_suffix)
    : '';
  const baseSuffix = isNumberScrape
    ? combineSuffixParts(baseline.suffix, baseline.extra_suffix)
    : '';

  if (draft.type !== baseline.type) return true;
  if ((draft.url ?? '').trim() !== '') return true;
  if (
    normalizeStringListKey(draft.providers, 'upper') !==
    normalizeStringListKey(baseline.providers, 'upper')
  ) {
    return true;
  }
  if (
    normalizeLockedFields(draft.locked_fields).join('\u0000') !==
    normalizeLockedFields(baseline.locked_fields).join('\u0000')
  ) {
    return true;
  }
  const draftTargetDir = (draft.target_dir ?? baseline.target_dir ?? '').trim();
  const baseTargetDir = (baseline.target_dir ?? '').trim();
  if (draftTargetDir !== baseTargetDir) return true;
  if (draftTargetDir !== '') {
    const draftTargetDirMode: TargetDirMode =
      (draft.target_dir_mode ?? baseline.target_dir_mode) === 'nested' ? 'nested' : 'direct';
    const baseTargetDirMode: TargetDirMode =
      baseline.target_dir_mode === 'nested' ? 'nested' : 'direct';
    if (draftTargetDirMode !== baseTargetDirMode) return true;
  }
  if (isNumberScrape) {
    return (
      draft.number.trim() !== baseline.number.trim() ||
      draftSuffix !== baseSuffix ||
      draft.title.trim() !== baseline.title.trim()
    );
  }
  return draft.title.trim() !== baseline.title.trim();
}

export function reviewNeedsPlanBuild(
  item: ReviewItem,
  draft: DraftEdit,
  categories: readonly CategoryConfig[],
): boolean {
  const draftType = draft.type.trim().toLowerCase();
  if (!draftType) return false;
  const catMeta = getCategoryMeta(categories, draftType);
  const norm = normalizeReviewItem(item);
  if (catMeta.pipeline === 'scrape' && isNumberScrapeCategory(catMeta)) {
    if (
      !draft.number.trim() &&
      !norm.effectiveNumber &&
      !(draft.url ?? '').trim() &&
      !norm.movie
    ) {
      return false;
    }
  }
  return (
    item.plan_status === 'draft' ||
    !item.plan_id ||
    item.plan_id <= 0 ||
    norm.previewFiles.length === 0
  );
}

export interface ReviewScrapedExtras {
  originalTitle: string;
  translatedTitle: string;
  originalSummary: string;
  translatedSummary: string;
  posterUrl: string;
  hdPosterUrl: string;
  summary: string;
  tags: string[];
  fieldTraces: ReviewFieldTrace[];
  lockedFields: string[];
  warnings: string[];
  providerTraces: ReviewProviderTrace[];
  hasConflict: boolean;
}

export function parseReviewScrapedExtras(item: ReviewItem): ReviewScrapedExtras {
  let rawObj: Record<string, unknown> | null = null;
  if (item.scraped && typeof item.scraped === 'object') {
    rawObj = item.scraped as unknown as Record<string, unknown>;
  } else if (typeof item.scraped_json === 'string' && item.scraped_json.trim() !== '') {
    try {
      const parsed = JSON.parse(item.scraped_json) as unknown;
      if (parsed && typeof parsed === 'object') {
        rawObj = parsed as Record<string, unknown>;
      }
    } catch {
      rawObj = null;
    }
  }

  const movieObj =
    rawObj?.movie && typeof rawObj.movie === 'object'
      ? (rawObj.movie as Record<string, unknown>)
      : rawObj;

  const str = (obj: Record<string, unknown> | null | undefined, key: string): string =>
    typeof obj?.[key] === 'string' ? (obj[key] as string).trim() : '';

  const strArr = (obj: Record<string, unknown> | null | undefined, key: string): string[] =>
    Array.isArray(obj?.[key])
      ? (obj[key] as unknown[]).filter((v): v is string => typeof v === 'string' && v.trim() !== '')
      : [];

  const tracesRaw = Array.isArray(movieObj?.field_traces)
    ? movieObj.field_traces
    : Array.isArray(rawObj?.field_traces)
      ? rawObj.field_traces
      : [];
  const fieldTraces: ReviewFieldTrace[] = tracesRaw.filter(
    (t): t is ReviewFieldTrace => Boolean(t && typeof t === 'object' && 'field' in t),
  );

  const provRaw = Array.isArray(rawObj?.traces)
    ? rawObj.traces
    : Array.isArray(rawObj?.provider_traces)
      ? rawObj.provider_traces
      : [];
  const providerTraces: ReviewProviderTrace[] = provRaw.filter(
    (t): t is ReviewProviderTrace => Boolean(t && typeof t === 'object' && 'provider' in t),
  );

  const warnings = Array.from(
    new Set([
      ...strArr(rawObj, 'warnings'),
      ...strArr(movieObj, 'warnings'),
    ]),
  );

  const rawLockedFields = Array.isArray(movieObj?.locked_fields)
    ? strArr(movieObj, 'locked_fields')
    : Array.isArray(rawObj?.locked_fields)
      ? strArr(rawObj, 'locked_fields')
      : fieldTraces.filter((t) => t.locked).map((t) => t.field);
  const lockedFields = normalizeLockedFields(rawLockedFields);

  const reasonLower = (item.reason || '').toLowerCase();
  const hasConflict =
    rawObj?.conflict === true ||
    reasonLower.includes('冲突') ||
    reasonLower.includes('conflict');

  return {
    originalTitle: str(movieObj, 'original_title'),
    translatedTitle: str(movieObj, 'translated_title'),
    originalSummary: str(movieObj, 'original_summary'),
    translatedSummary: str(movieObj, 'translated_summary'),
    posterUrl: str(movieObj, 'poster_url'),
    hdPosterUrl: str(movieObj, 'hd_poster_url'),
    summary: str(movieObj, 'summary'),
    tags: strArr(movieObj, 'tags'),
    fieldTraces,
    lockedFields,
    warnings,
    providerTraces,
    hasConflict,
  };
}

const VIDEO_EXTS = new Set([
  '.mp4', '.mkv', '.avi', '.wmv', '.mov', '.m4v', '.flv', '.ts', '.m2ts', '.webm', '.iso', '.rmvb', '.strm',
]);
const SUBTITLE_EXTS = new Set([
  '.srt', '.ass', '.ssa', '.vtt', '.sub', '.idx', '.sup', '.smi',
]);

function fileExtLower(name: string): string {
  const dot = name.lastIndexOf('.');
  return dot > 0 ? name.slice(dot).toLowerCase() : '';
}

export interface CategorizedReviewFiles {
  videos: string[];
  subtitles: string[];
  attachments: string[];
  deleted: string[];
  protectedFiles: Array<{ name: string; size?: number }>;
}

export function categorizeReviewFiles(item: ReviewItem): CategorizedReviewFiles {
  const norm = normalizeReviewItem(item);
  const targetFiles =
    norm.previewFiles.length > 0 ? norm.previewFiles : norm.files.map((f) => f.name);

  const videos: string[] = [];
  const subtitles: string[] = [];
  const attachments: string[] = [];
  for (const name of targetFiles) {
    const ext = fileExtLower(name);
    if (VIDEO_EXTS.has(ext)) videos.push(name);
    else if (SUBTITLE_EXTS.has(ext)) subtitles.push(name);
    else attachments.push(name);
  }

  let protectedFiles: Array<{ name: string; size?: number }>;
  if (norm.hasExactProtectedFiles) {
    protectedFiles = norm.protectedFiles.map((f) => ({ name: f.name, size: f.size }));
  } else if (norm.previewFiles.length > 0) {
    const deletedSet = new Set(norm.deletedFiles.map((n) => n.toLowerCase()));
    const attachmentSet = new Set(attachments.map((n) => n.toLowerCase()));

    // Legacy fallback when no plan snapshot / protected_files_json is present
    const nonDeleted = norm.files.filter(
      (f) => !f.is_dir && f.name && !deletedSet.has(f.name.toLowerCase()),
    );
    const srcVideos = nonDeleted
      .filter((f) => VIDEO_EXTS.has(fileExtLower(f.name)))
      .sort((a, b) => (b.size ?? 0) - (a.size ?? 0));
    const srcSubs = nonDeleted
      .filter((f) => SUBTITLE_EXTS.has(fileExtLower(f.name)))
      .sort((a, b) => (b.size ?? 0) - (a.size ?? 0));

    const keptSourceNames = new Set<string>();
    for (let i = 0; i < Math.min(videos.length, srcVideos.length); i++) {
      keptSourceNames.add(srcVideos[i]!.name.toLowerCase());
    }
    for (let i = 0; i < Math.min(subtitles.length, srcSubs.length); i++) {
      keptSourceNames.add(srcSubs[i]!.name.toLowerCase());
    }

    protectedFiles = nonDeleted
      .filter((f) => {
        const lower = f.name.toLowerCase();
        return !keptSourceNames.has(lower) && !attachmentSet.has(lower);
      })
      .map((f) => ({ name: f.name, size: f.size }));
  } else {
    protectedFiles = [];
  }

  return {
    videos,
    subtitles,
    attachments,
    deleted: norm.deletedFiles,
    protectedFiles,
  };
}

export function getConfirmDescription(state: ConfirmActionState | null): string {
  if (!state) return '';
  switch (state.kind) {
    case 'inbox-organize':
      if (state.isAllVisible) {
        return `当前未勾选特定条目，确定批量入库当前列表全部 ${state.targets.length} 个可入库项吗？`;
      }
      if (state.targets.length > 1) {
        return `确定批量入库选中的 ${state.targets.length} 项吗？`;
      }
      return `确定将「${state.label}」入库到媒体库吗？`;
    case 'inbox-unscraped-with-draft':
      return `先应用修改并生成「${state.entry.source_name}」的新预览，核对后再确认入库。`;
    case 'inbox-dismiss':
      return `确定忽略「${state.label}」吗？可在「已忽略」中恢复。`;
    case 'review-approve-one':
      if (state.hasPendingEdits) {
        return `检测到未应用的修改或尚未生成整理计划，将先生成/更新「${state.item.source_name}」的预览，核对后再确认入库。`;
      }
      return `确定将「${state.item.source_name}」${organizeModeLabel(state.item.organize_mode)}到「${state.item.preview_target_dir || '媒体库'}」吗？`;
    case 'review-approve-batch':
      return state.isAllVisible
        ? `当前未勾选特定条目，确定批量入库当前列表全部 ${state.ids.length} 个可入库项吗？`
        : `确定批量入库选中的 ${state.ids.length} 项吗？`;
    case 'review-dismiss-one':
      return `确定忽略「${state.item.source_name}」吗？可在「已忽略」中恢复。`;
  }
}
