import type {
  InboxChildItem,
  InboxEntry,
  InboxTargetItem,
  ReviewItem,
} from '../../types/api';

export type InboxTab = 'browse' | 'queue';
export type InboxSubRoute = 'browse' | 'queue' | 'blacklist';
export type RouteFilter = 'all' | 'mixed' | 'jav' | 'cn';
export type TypeFilter = 'all' | 'jav' | 'cn';
export type QueueStatusFilter = 'pending' | 'approved' | 'dismissed' | 'all';

export interface DraftEdit {
  number: string;
  title: string;
  type: 'jav' | 'cn';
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
