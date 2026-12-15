import { getCategoryMeta } from '../../lib/categories';
import { normalizeReviewItem } from '../../lib/format';
import type {
  CategoryConfig,
  InboxChildItem,
  InboxEntry,
  InboxTabId,
  InboxTargetItem,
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
    }
  | {
      kind: 'review-approve-batch';
      ids: number[];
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

export function getDefaultDraftForReview(item: ReviewItem): DraftEdit {
  const type = (item.manual_type || item.detected_type || '').trim().toLowerCase();
  return {
    number: (item.manual_number || item.detected_number || '').trim(),
    title:
      type === 'jav' || type === ''
        ? (item.manual_title || '').trim()
        : (item.manual_title || '').trim() || defaultCnTitleFromReview(item),
    type,
    suffix: normalizeSuffixChip(item.jav_suffix),
  };
}

export function getDraftForReview(
  drafts: Record<number, DraftEdit>,
  item: ReviewItem,
): DraftEdit {
  const existing = drafts[item.id];
  if (existing) return existing;
  return getDefaultDraftForReview(item);
}

export function hasPendingReviewEdits(
  item: ReviewItem,
  draft: DraftEdit,
  categories: readonly CategoryConfig[],
): boolean {
  const baseline = getDefaultDraftForReview(item);
  const catMeta = getCategoryMeta(categories, draft.type);
  const isUnclassified = !draft.type.trim();
  const isMetatube =
    !isUnclassified && catMeta.pipeline === 'scrape' && catMeta.scraper === 'metatube';
  const draftSuffix = isMetatube ? (draft.suffix ?? baseline.suffix ?? '') : '';
  const baseSuffix = isMetatube ? (baseline.suffix ?? '') : '';

  if (draft.type !== baseline.type) return true;
  if (isMetatube) {
    return (
      draft.number.trim() !== baseline.number.trim() ||
      draftSuffix !== baseSuffix
    );
  }
  return draft.title.trim() !== baseline.title.trim();
}

export function getConfirmDescription(state: ConfirmActionState | null): string {
  if (!state) return '';
  switch (state.kind) {
    case 'inbox-organize':
      return `确定将「${state.label}」入库到媒体库吗？`;
    case 'inbox-unscraped-with-draft':
      return `确定应用当前修改并将「${state.entry.source_name}」入库到媒体库吗？`;
    case 'inbox-dismiss':
      return `确定忽略「${state.label}」吗？可在「已忽略」中恢复。`;
    case 'review-approve-one':
      return `确定将「${state.item.source_name}」入库吗？`;
    case 'review-approve-batch':
      return `确定批量入库选中的 ${state.ids.length} 个项目吗？`;
    case 'review-dismiss-one':
      return `确定忽略「${state.item.source_name}」吗？可在「已忽略」中恢复。`;
  }
}
