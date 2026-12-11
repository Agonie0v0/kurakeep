import { normalizeReviewItem } from '../../lib/format';
import type {
  InboxChildItem,
  InboxEntry,
  InboxTabId,
  InboxTargetItem,
  ReviewItem,
} from '../../types/api';

export type InboxTab = 'browse' | 'queue';
export type InboxSubRoute = InboxTabId;
export type RouteFilter = 'all' | 'mixed' | 'jav' | 'cn';
export type TypeFilter = 'all' | 'jav' | 'cn';
export type QueueStatusFilter = 'pending' | 'approved' | 'dismissed' | 'all';
export type SuffixValue = '' | '-U' | '-C' | '-UC';

export interface DraftEdit {
  number: string;
  title: string;
  type: 'jav' | 'cn';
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
      kind: 'inbox-dismiss';
      entries: InboxEntry[];
      isBatch: boolean;
      label: string;
    }
  | {
      kind: 'review-approve-one';
      item: ReviewItem;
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
  if (item.status === 'approved') return { text: '已批准', tone: 'ok' };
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
  return { text: '待核验', tone: 'warn' };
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

export function getDraftForReview(
  drafts: Record<number, DraftEdit>,
  item: ReviewItem,
): DraftEdit {
  const existing = drafts[item.id];
  if (existing) return existing;
  const rawType = (item.manual_type || item.detected_type || 'jav').toLowerCase();
  const type: 'jav' | 'cn' = rawType === 'cn' ? 'cn' : 'jav';
  return {
    number: (item.manual_number || item.detected_number || '').trim(),
    title: type === 'cn' ? defaultCnTitleFromReview(item) : (item.manual_title || '').trim(),
    type,
    suffix: normalizeSuffixChip(item.jav_suffix),
  };
}

export function getConfirmDescription(state: ConfirmActionState | null): string {
  if (!state) return '';
  switch (state.kind) {
    case 'inbox-organize':
      return `确定将「${state.label}」正式整理到媒体库吗？`;
    case 'inbox-dismiss':
      return `确定忽略「${state.label}」吗？可在「已忽略」中恢复。`;
    case 'review-approve-one':
      return `确定正式入库「${state.item.source_name}」吗？`;
    case 'review-approve-batch':
      return `确定批量正式入库选中的 ${state.ids.length} 个项目吗？`;
    case 'review-dismiss-one':
      return `确定忽略「${state.item.source_name}」吗？可在「已忽略」中恢复。`;
  }
}
