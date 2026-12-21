import type {
  FieldTrace,
  InboxEntry,
  InboxFileItem,
  InboxTargetItem,
  Movie,
  ProviderTrace,
  ReviewItem,
  ScrapeResultPayload,
  SearchCandidate,
} from '../types/api';

export function isTruthyFlag(val: boolean | number | undefined | null): boolean {
  return val === true || val === 1;
}

export function formatDisplayVersion(raw?: string | null): string {
  const trimmed = (raw ?? '').trim();
  if (/^v\d/i.test(trimmed)) {
    return `v${trimmed.slice(1)}`;
  }
  if (/^\d+\.\d+\.\d+/.test(trimmed)) {
    return `v${trimmed}`;
  }
  const injected = typeof __APP_VERSION__ === 'string' ? __APP_VERSION__.trim() : '';
  if (injected) {
    return /^v/i.test(injected) ? `v${injected.slice(1)}` : `v${injected}`;
  }
  return 'v2.0.0';
}

export function formatTimestamp(ts: number | string | null | undefined): string {
  if (ts === null || ts === undefined || ts === '' || ts === 0) return '—';
  let date: Date;
  if (typeof ts === 'number') {
    const ms = ts < 1e12 ? ts * 1000 : ts;
    date = new Date(ms);
  } else {
    const num = Number(ts);
    if (!Number.isNaN(num) && /^\d+$/.test(ts.trim())) {
      const ms = num < 1e12 ? num * 1000 : num;
      date = new Date(ms);
    } else {
      date = new Date(ts);
    }
  }
  if (Number.isNaN(date.getTime())) return String(ts);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(
    date.getHours(),
  )}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
}

export function formatShortTime(ts: number | string | null | undefined): string {
  const full = formatTimestamp(ts);
  if (full === '—' || full.length < 19) return full;
  return full.slice(5);
}

export function formatDuration(
  start: number | string | null | undefined,
  end: number | string | null | undefined,
): string {
  const toMs = (v: number | string | null | undefined): number | null => {
    if (v === null || v === undefined || v === '' || v === 0) return null;
    if (typeof v === 'number') return v < 1e12 ? v * 1000 : v;
    const n = Number(v);
    if (!Number.isNaN(n) && /^\d+$/.test(v.trim())) return n < 1e12 ? n * 1000 : n;
    const parsed = Date.parse(v);
    return Number.isNaN(parsed) ? null : parsed;
  };
  const s = toMs(start);
  const e = toMs(end);
  if (s === null || e === null || e < s) return '—';
  const sec = Math.round((e - s) / 1000);
  if (sec < 60) return `${sec}s`;
  const m = Math.floor(sec / 60);
  const rem = sec % 60;
  return `${m}m ${rem}s`;
}

export function formatBytes(bytes: number | undefined | null): string {
  if (bytes === undefined || bytes === null || Number.isNaN(bytes) || bytes <= 0) {
    return '—';
  }
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let idx = 0;
  let val = bytes;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx += 1;
  }
  return `${val >= 100 || idx === 0 ? val.toFixed(0) : val.toFixed(1)} ${units[idx]}`;
}

export function safeParseJsonArray<T = string>(
  raw: T[] | string | undefined | null,
): T[] {
  if (Array.isArray(raw)) return raw;
  if (typeof raw === 'string' && raw.trim() !== '') {
    try {
      const parsed = JSON.parse(raw);
      return Array.isArray(parsed) ? (parsed as T[]) : [];
    } catch {
      return [];
    }
  }
  return [];
}

function toInboxFileItem(raw: unknown): InboxFileItem | null {
  if (typeof raw === 'string') {
    const name = raw.trim();
    return name ? { name } : null;
  }
  if (raw && typeof raw === 'object') {
    const obj = raw as Record<string, unknown>;
    const name = typeof obj.name === 'string' ? obj.name : '';
    if (!name) return null;
    return {
      id: typeof obj.id === 'string' ? obj.id : undefined,
      name,
      is_dir: typeof obj.is_dir === 'boolean' ? obj.is_dir : undefined,
      size: typeof obj.size === 'number' && Number.isFinite(obj.size) ? obj.size : undefined,
      mtime: typeof obj.mtime === 'number' && Number.isFinite(obj.mtime) ? obj.mtime : undefined,
    };
  }
  return null;
}

function parseProtectedFilesJson(raw: string | undefined | null): {
  protectedFiles: InboxFileItem[];
  hasExactProtectedFiles: boolean;
} {
  if (typeof raw !== 'string' || raw.trim() === '') {
    return { protectedFiles: [], hasExactProtectedFiles: false };
  }
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) {
      return { protectedFiles: [], hasExactProtectedFiles: false };
    }
    const protectedFiles = parsed
      .map(toInboxFileItem)
      .filter((f): f is InboxFileItem => f !== null);
    return { protectedFiles, hasExactProtectedFiles: true };
  } catch {
    return { protectedFiles: [], hasExactProtectedFiles: false };
  }
}

export interface NormalizedReviewData {
  effectiveType: string;
  effectiveNumber: string;
  files: InboxFileItem[];
  previewFiles: string[];
  deletedFiles: string[];
  protectedFiles: InboxFileItem[];
  hasExactProtectedFiles: boolean;
  movie: Movie | null;
  candidates: SearchCandidate[];
  fieldTraces: FieldTrace[];
  warnings: string[];
  traces: ProviderTrace[];
  conflict: boolean;
  conflictReason: string;
  hasChineseSub: boolean;
  isUncensored: boolean;
  partBadges: string[];
}

export function normalizeReviewItem(item: ReviewItem): NormalizedReviewData {
  const effectiveType = (item.manual_type || item.detected_type || '')
    .trim()
    .toLowerCase();
  const effectiveNumber = (item.manual_number || item.detected_number || '').trim();

  const rawFiles = item.files ?? safeParseJsonArray<string | InboxFileItem>(item.files_json);
  const files: InboxFileItem[] = rawFiles.map((f) =>
    typeof f === 'string'
      ? { name: f }
      : {
          id: f.id,
          name: f.name || '',
          size: f.size,
          is_dir: f.is_dir,
          mtime: f.mtime,
        },
  );

  const previewFiles =
    item.preview_files ?? safeParseJsonArray<string>(item.preview_files_json);
  const deletedFiles =
    item.deleted_files ?? safeParseJsonArray<string>(item.deleted_files_json);
  const { protectedFiles, hasExactProtectedFiles } = parseProtectedFilesJson(
    item.protected_files_json,
  );

  let scraped: ScrapeResultPayload | null = item.scraped ?? null;
  if (!scraped && typeof item.scraped_json === 'string' && item.scraped_json.trim() !== '') {
    try {
      scraped = JSON.parse(item.scraped_json) as ScrapeResultPayload;
    } catch {
      scraped = null;
    }
  }

  let movie: Movie | null = null;
  if (scraped?.movie) {
    movie = scraped.movie;
  } else if (scraped && (scraped.title || scraped.id || scraped.number)) {
    movie = {
      id: scraped.id ?? '',
      number: scraped.number ?? effectiveNumber,
      title: scraped.title ?? '',
      provider: scraped.provider ?? '',
      actors: scraped.actors ?? [],
      thumb_url: scraped.thumb_url,
      cover_url: scraped.cover_url,
      release_date: scraped.release_date,
    };
  }

  const candidates = Array.isArray(scraped?.candidates) ? scraped.candidates : [];
  const fieldTraces = Array.isArray(movie?.field_traces) ? movie.field_traces : [];
  const warnings = Array.isArray(scraped?.warnings)
    ? scraped.warnings
    : Array.isArray(movie?.warnings)
      ? movie.warnings
      : [];
  const traces = Array.isArray(scraped?.traces) ? scraped.traces : [];
  const conflict = Boolean(scraped?.conflict);
  const conflictReason = scraped?.conflict_reason ?? '';

  const suffixUpper = (item.jav_suffix || '').toUpperCase();
  const hasChineseSub =
    item.has_chinese_sub === true || suffixUpper.includes('C');
  const isUncensored =
    item.is_uncensored === true || suffixUpper.includes('U');

  const partBadges: string[] = [];
  if (item.part_label) {
    partBadges.push(item.part_label);
  } else {
    const partMatch = new Set<string>();
    for (const pf of previewFiles) {
      const m = pf.match(/-(CD\d+)/i);
      if (m?.[1]) partMatch.add(m[1].toUpperCase());
    }
    partBadges.push(...partMatch);
  }

  return {
    effectiveType,
    effectiveNumber,
    files,
    previewFiles,
    deletedFiles,
    protectedFiles,
    hasExactProtectedFiles,
    movie,
    candidates,
    fieldTraces,
    warnings,
    traces,
    conflict,
    conflictReason,
    hasChineseSub,
    isUncensored,
    partBadges,
  };
}

export function actionLabel(action: string): string {
  switch (action) {
    case 'ingested':
      return '已入库';
    case 'dry_run':
      return '预览';
    case 'review':
      return '待确认';
    case 'skipped_settling':
      return '等待文件稳定';
    case 'deleted_no_video':
      return '无合格视频';
    case 'deleted_manual':
      return '已彻底删除';
    case 'deleted_emby':
      return 'Emby联动删除';
    case 'skipped':
      return '已跳过';
    case 'dismissed':
      return '已忽略';
    case 'error':
      return '异常';
    default:
      return action || '未知';
  }
}

export function phaseLabel(phase: string): string {
  switch ((phase || '').trim().toLowerCase()) {
    case 'idle':
    case '':
      return '空闲';
    case 'scanning':
      return '扫描目录';
    case 'scraping':
      return '查找影片资料';
    case 'organizing':
      return '整理文件';
    case 'cleaning':
      return '清理文件';
    case 'cover':
      return '生成封面';
    case 'strm':
      return '生成 STRM';
    case 'strm_sync':
      return '同步 STRM';
    case 'rollback':
      return '回滚运行';
    case 'purge':
      return '彻底删除';
    case 'maintenance':
      return '后台维护';
    case 'cancelling':
      return '正在停止';
    default:
      return phase;
  }
}

export function routeHintLabel(hint: string): string {
  switch (hint) {
    case 'mixed':
      return '混合收件箱';
    case 'jav':
      return '日区收件箱';
    case 'cn':
      return '国产收件箱';
    default:
      return hint || '默认路由';
  }
}

export function routeShortLabel(hint: string): string {
  switch (hint) {
    case 'mixed':
      return '混合';
    case 'jav':
      return '日区';
    case 'cn':
      return '国产';
    default:
      return hint || '默认';
  }
}

export function suffixBadgeInfo(
  suffix: string | undefined | null,
): { text: string; variant: 'warn-solid' | 'ok-solid' } | null {
  const upper = (suffix || '').trim().toUpperCase();
  if (!upper) return null;
  if (upper.includes('U') && upper.includes('C')) {
    return { text: '-UC 无码破解', variant: 'warn-solid' };
  }
  if (upper.includes('U')) {
    return { text: '-U 无码破解', variant: 'warn-solid' };
  }
  if (upper.includes('C')) {
    return { text: '-C 中字', variant: 'ok-solid' };
  }
  return null;
}

export function coverSourceLabel(src?: string): string {
  switch (src) {
    case 'bundled':
      return '包内原图';
    case 'ffmpeg':
      return '视频抽帧';
    case 'manual':
      return '手动上传';
    default:
      return '未生成';
  }
}

export function toInboxTargetItem(entry: InboxEntry): InboxTargetItem {
  return {
    plan_id: entry.review?.status === 'pending' ? entry.review.plan_id : undefined,
    source_id: entry.source_id,
    source_name: entry.source_name,
    inbox_ref: entry.inbox_ref,
    route_hint: entry.route_hint,
    is_dir: entry.is_dir,
    size: entry.size,
    mtime: entry.mtime,
  };
}
