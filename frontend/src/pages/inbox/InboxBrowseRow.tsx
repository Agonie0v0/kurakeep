import { Fragment } from 'react';
import {
  Captions, Check, ChevronDown, ChevronRight, Clock, Eye,
  File as FileIcon, Film, Folder, Image as ImageIcon, RotateCcw, X,
} from 'lucide-react';
import { Badge, Button, Skeleton } from '../../components/ui';
import { formatBytes, routeShortLabel } from '../../lib/format';
import type { InboxEntry, ReviewItem } from '../../types/api';
import { compactSuffixBadge, EntryTypeChip, InboxPreviewPanel } from './InboxPreviewPanel';
import { getDraftForReview, routeBadgeVariant, type ChildCacheEntry, type DraftEdit } from './types';

function childKindIcon(kind: string) {
  if (kind === 'dir') return <Folder size={14} aria-hidden="true" />;
  if (kind === 'video') return <Film size={14} aria-hidden="true" />;
  if (kind === 'subtitle') return <Captions size={14} aria-hidden="true" />;
  if (kind === 'image') return <ImageIcon size={14} aria-hidden="true" />;
  return <FileIcon size={14} aria-hidden="true" />;
}

export interface InboxBrowseRowProps {
  entry: InboxEntry;
  splitMode?: boolean;
  isActive?: boolean;
  isSelected: boolean;
  isExpanded: boolean;
  childState?: ChildCacheEntry;
  isPreviewOpen: boolean;
  rowBusy?: string;
  reviewBusy?: string;
  batchBusy: boolean;
  engineRunning: boolean;
  drafts: Record<number, DraftEdit>;
  onSelectRow?: (sourceKey: string) => void;
  onToggleSelect: (sourceKey: string) => void;
  onToggleDir: (entry: InboxEntry) => void;
  onRetryChildren: (dirId: string) => void;
  onTogglePreview: (sourceKey: string) => void;
  onPrepareOne: (entry: InboxEntry) => void;
  onDryRunOne: (entry: InboxEntry) => void;
  onLiveOrganizeOne: (entry: InboxEntry) => void;
  onDismissOne: (entry: InboxEntry) => void;
  onRestoreOne: (entry: InboxEntry) => void;
  onDraftChange: (id: number, patch: Partial<DraftEdit>, fallback: DraftEdit) => void;
  onRescrape: (
    review: ReviewItem,
    override?: { provider?: string; movie_id?: string },
    browseKey?: string,
  ) => void;
}

export function InboxBrowseRow({
  entry,
  splitMode = false,
  isActive = false,
  isSelected,
  isExpanded,
  childState,
  isPreviewOpen,
  rowBusy,
  reviewBusy,
  batchBusy,
  engineRunning,
  drafts,
  onSelectRow,
  onToggleSelect,
  onToggleDir,
  onRetryChildren,
  onTogglePreview,
  onPrepareOne,
  onDryRunOne,
  onLiveOrganizeOne,
  onDismissOne,
  onRestoreOne,
  onDraftChange,
  onRescrape,
}: InboxBrowseRowProps) {
  const hasPending = Boolean(entry.review && entry.review_status === 'pending');
  const isDismissed = entry.review_status === 'dismissed';
  const isRowBusy = Boolean(rowBusy) || batchBusy;
  const guessSuffix = compactSuffixBadge(entry.guess_suffix);
  const rowActive = splitMode ? isActive : isSelected;
  const statusInfo = isDismissed
    ? { cls: 'is-dismissed', text: '已忽略' }
    : hasPending
      ? { cls: 'is-ready', text: '待入库' }
      : entry.review_status === 'approved'
        ? { cls: 'is-approved', text: '已批准' }
        : { cls: 'is-idle', text: '未刮削' };

  return (
    <Fragment>
      <div
        data-testid="inbox-row"
        className={`kk-list-row${rowActive ? ' is-active' : ''}${isDismissed || entry.settling ? ' is-dim' : ''}`}
        style={splitMode ? { cursor: 'pointer' } : undefined}
        onClick={splitMode ? () => onSelectRow?.(entry.source_key) : undefined}
      >
        <input
          type="checkbox"
          checked={isSelected}
          onClick={(e) => e.stopPropagation()}
          onChange={() => onToggleSelect(entry.source_key)}
          aria-label={`选择 ${entry.source_name}`}
        />

        {entry.is_dir ? (
          <button
            type="button" className="icon-button kk-btn-xs"
            aria-expanded={isExpanded} aria-label={isExpanded ? '收起子目录' : '展开子目录'}
            onClick={(e) => {
              e.stopPropagation();
              onToggleDir(entry);
            }}
          >
            {isExpanded ? <ChevronDown size={14} aria-hidden="true" /> : <ChevronRight size={14} aria-hidden="true" />}
          </button>
        ) : null}

        <EntryTypeChip isDir={entry.is_dir} mediaType={entry.guess_type} />

        <span className="inbox-row-title kk-truncate" title={entry.source_name}>{entry.source_name}</span>
        <Badge variant={routeBadgeVariant(entry.route_hint)}>{routeShortLabel(entry.route_hint)}</Badge>

        {entry.guess_type === 'jav' ? (
          <>
            <Badge variant={entry.guess_number ? 'coral-solid' : 'neutral'} className="kk-mono">
              {entry.guess_number || '未识别'}
            </Badge>
            {guessSuffix ? (
              <Badge variant={guessSuffix.variant} className="kk-mono">
                <span title={guessSuffix.title}>{guessSuffix.text}</span>
              </Badge>
            ) : null}
          </>
        ) : (
          <Badge variant="brand">{entry.guess_clean_title || '国产洗名'}</Badge>
        )}

        {!entry.is_dir && entry.size > 0 ? (
          <span className="kk-bar-meta tabular-nums">{formatBytes(entry.size)}</span>
        ) : null}

        {entry.settling ? <Badge variant="warn"><Clock size={11} aria-hidden="true" />静置中</Badge> : null}

        <span className={`status-dot-label ${statusInfo.cls}`}>
          <span className="status-dot" aria-hidden="true" />
          {statusInfo.text}
        </span>

        <div className="kk-bar-spacer" />

        <div className="inbox-row-actions" onClick={splitMode ? (e) => e.stopPropagation() : undefined}>
          {isDismissed ? (
            <Button size="xs" variant="secondary" loading={rowBusy === 'restore'} disabled={isRowBusy} onClick={() => onRestoreOne(entry)}>
              <RotateCcw size={12} aria-hidden="true" />恢复
            </Button>
          ) : (
            <>
              <Button
                size="xs"
                variant={splitMode ? (isActive && entry.review ? 'secondary' : 'ghost') : (isPreviewOpen ? 'secondary' : 'ghost')}
                loading={rowBusy === 'prepare'}
                disabled={isRowBusy}
                onClick={() => {
                  if (splitMode) {
                    onSelectRow?.(entry.source_key);
                    if (!entry.review) onPrepareOne(entry);
                    return;
                  }
                  if (hasPending) onTogglePreview(entry.source_key);
                  else onPrepareOne(entry);
                }}
              >
                <Eye size={12} aria-hidden="true" />{!splitMode && isPreviewOpen ? '收起' : '预览'}
              </Button>
              <Button size="xs" variant={hasPending ? 'primary' : 'secondary'} loading={rowBusy === 'live'} disabled={isRowBusy || engineRunning} onClick={() => onLiveOrganizeOne(entry)}>
                <Check size={12} aria-hidden="true" />入库
              </Button>
              <Button size="xs" variant="ghost" loading={rowBusy === 'dismiss'} disabled={isRowBusy} onClick={() => onDismissOne(entry)}>
                <X size={12} aria-hidden="true" />忽略
              </Button>
            </>
          )}
        </div>
      </div>

      {entry.is_dir && isExpanded ? (
        <div className="kk-list-row">
          <div className="inbox-children" style={{ flex: 1, marginTop: 0 }}>
            {childState?.loading ? (
              <Skeleton style={{ height: 20, width: '55%' }} />
            ) : childState?.error ? (
              <div className="kk-bar-group">
                <span className="kk-bar-meta">{childState.error}</span>
                <Button size="xs" variant="secondary" onClick={() => onRetryChildren(entry.source_id)}>重试</Button>
              </div>
            ) : !childState || childState.items.length === 0 ? (
              <span className="kk-bar-meta">空目录</span>
            ) : (
              childState.items.map((child) => (
                <div key={child.id || child.name} className="inbox-child-item">
                  <span className="kk-bar-group">{childKindIcon(child.kind)}<span className="kk-mono kk-truncate">{child.name}</span></span>
                  <span className="kk-bar-meta tabular-nums">{child.is_dir ? '目录' : formatBytes(child.size)}</span>
                </div>
              ))
            )}
          </div>
        </div>
      ) : null}

      {!splitMode && hasPending && isPreviewOpen && entry.review ? (
        <div className="kk-list-row">
          <InboxPreviewPanel
            review={entry.review}
            draft={getDraftForReview(drafts, entry.review)}
            busyAction={rowBusy || reviewBusy}
            engineRunning={engineRunning}
            onDraftChange={(patch, fallback) => onDraftChange(entry.review!.id, patch, fallback)}
            onRescrape={(override) => onRescrape(entry.review!, override, entry.source_key)}
            onDryRun={() => onDryRunOne(entry)}
            onLiveOrganize={() => onLiveOrganizeOne(entry)}
            onDismiss={() => onDismissOne(entry)}
          />
        </div>
      ) : null}
    </Fragment>
  );
}
