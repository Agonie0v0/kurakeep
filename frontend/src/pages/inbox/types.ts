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
  url?: string;
  providers?: string[];
  locked_fields?: string[];
}

export interface RescrapeOverride {
  provider?: string;
  movie_id?: string;
  number?: string;
  url?: string;
  providers?: string[];
  locked_fields?: string[];
  title?: string;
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

export function fieldTraceLabel(field: string): string {
  const canon = canonicalLockField(field);
  return FIELD_LABEL_MAP[canon] ?? field;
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

export function normalizeSuffixChip(raw?: string | null): SuffixValue {
  const upper = (raw || '').trim().toUpperCase();
  if (!upper) return '';
  const hasU = upper.includes('U');
  const hasC = upper.includes('C');
  if (hasU && hasC) return '-UC';
  if (hasU) return '-U';
  if (hasC) return '-C';
  return '';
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

function defaultCnTitleFromReview(item: ReviewItem): string {
  if (item.manual_title?.trim()) return item.manual_title.trim();
  const dir = (item.preview_target_dir || '').replace(/[\\/]+$/, '');
  if (dir) {
    const seg = dir.split(/[\\/]/).filter(Boolean).pop();
    if (seg) return seg;
  }
  return item.source_name.replace(/\.[^.]+$/, '').trim();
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
  return {
    number,
    title: suppressAutoCnTitle
      ? (item.manual_title || '').trim()
      : (item.manual_title || '').trim() || defaultCnTitleFromReview(item),
    type,
    suffix: normalizeSuffixChip(item.jav_suffix),
    url: '',
    providers: [],
    locked_fields: extras.lockedFields,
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
  const draftSuffix = isNumberScrape ? (draft.suffix ?? baseline.suffix ?? '') : '';
  const baseSuffix = isNumberScrape ? (baseline.suffix ?? '') : '';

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
  if (isNumberScrape) {
    return (
      draft.number.trim() !== baseline.number.trim() ||
      draftSuffix !== baseSuffix ||
      draft.title.trim() !== baseline.title.trim()
    );
  }
  return draft.title.trim() !== baseline.title.trim();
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
        return `检测到未应用的修改，将先更新「${state.item.source_name}」的新预览，核对后再确认入库。`;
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
