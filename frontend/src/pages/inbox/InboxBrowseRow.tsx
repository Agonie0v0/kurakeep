import { Fragment } from 'react';
import { ChevronDown, ChevronRight } from 'lucide-react';
import { Badge, Button, Skeleton } from '../../components/ui';
import { formatBytes, normalizeReviewItem, routeHintLabel } from '../../lib/format';
import type { InboxEntry } from '../../types/api';
import { compactSuffixBadge } from './InboxPreviewPanel';
import { TypeBadge } from './shared';
import type { ChildCacheEntry } from './types';

export interface InboxBrowseRowProps {
  entry: InboxEntry;
  isActive: boolean;
  isSelected: boolean;
  isExpanded: boolean;
  childState?: ChildCacheEntry;
  rowBusy?: string;
  batchBusy: boolean;
  engineRunning: boolean;
  onSelectRow: (sourceKey: string, reveal?: boolean) => void;
  onToggleSelect: (sourceKey: string) => void;
  onToggleDir: (entry: InboxEntry) => void;
  onRetryChildren: (dirId: string) => void;
  onPrepareOne: (entry: InboxEntry) => void;
  onLiveOrganizeOne: (entry: InboxEntry) => void;
  onDismissOne: (entry: InboxEntry) => void;
  onRestoreOne: (entry: InboxEntry) => void;
}

/** 收件箱条目的实际类型：已有刮削结果以结果为准，否则取文件名推断 */
export function entryMediaType(entry: InboxEntry): 'jav' | 'cn' {
  if (entry.review) return normalizeReviewItem(entry.review).effectiveType;
  return entry.guess_type === 'cn' ? 'cn' : 'jav';
}

export function InboxBrowseRow({
  entry,
  isActive,
  isSelected,
  isExpanded,
  childState,
  rowBusy,
  batchBusy,
  engineRunning,
  onSelectRow,
  onToggleSelect,
  onToggleDir,
  onRetryChildren,
  onPrepareOne,
  onLiveOrganizeOne,
  onDismissOne,
  onRestoreOne,
}: InboxBrowseRowProps) {
  const hasPending = Boolean(entry.review && entry.review_status === 'pending');
  const isDismissed = entry.review_status === 'dismissed';
  const isRowBusy = Boolean(rowBusy) || batchBusy;
  const type = entryMediaType(entry);
  const norm = entry.review ? normalizeReviewItem(entry.review) : null;
  const number = (norm?.effectiveNumber || entry.guess_number || '').trim();
  const suffix = compactSuffixBadge(entry.review?.jav_suffix || entry.guess_suffix);
  const why = entry.settling
    ? '静置中，稍后再整理'
    : isDismissed
      ? '已忽略'
      : entry.review?.reason ||
        (hasPending ? '已刮削预览，待入库' : entry.review_status === 'approved' ? '已批准' : '尚未刮削预览');
  const sub = [
    routeHintLabel(entry.route_hint),
    !entry.is_dir && entry.size > 0 ? formatBytes(entry.size) : entry.is_dir ? '文件夹' : '',
    why,
  ]
    .filter(Boolean)
    .join(' · ');

  return (
    <Fragment>
      <div
        data-testid="inbox-row"
        className={`row${isActive ? ' sel' : ''}`}
        style={{
          cursor: 'pointer',
          opacity: isDismissed || entry.settling ? 0.62 : undefined,
        }}
        onClick={() => onSelectRow(entry.source_key)}
      >
        <div className="row-lead" style={{ flex: '1 1 0', gap: '0.625rem' }}>
          <input
            type="checkbox"
            checked={isSelected}
            onClick={(e) => e.stopPropagation()}
            onChange={() => onToggleSelect(entry.source_key)}
            aria-label={`选择 ${entry.source_name}`}
          />
          {entry.is_dir ? (
            <button
              type="button"
              className="btn btn-ghost btn-icon btn-sm"
              aria-expanded={isExpanded}
              aria-label={isExpanded ? '收起子目录' : '展开子目录'}
              onClick={(e) => {
                e.stopPropagation();
                onToggleDir(entry);
              }}
            >
              {isExpanded ? <ChevronDown aria-hidden="true" /> : <ChevronRight aria-hidden="true" />}
            </button>
          ) : null}
          <div className="row-main" style={{ flex: 1 }}>
            <div className="row-title">
              <TypeBadge type={type} />
              {type === 'jav' && number ? (
                <span className="badge mono">{number}</span>
              ) : null}
              {suffix ? (
                <Badge variant={suffix.variant} className="mono">
                  <span title={suffix.title}>{suffix.text}</span>
                </Badge>
              ) : null}
              <span className="t-item trunc" title={entry.source_name}>
                {entry.source_name}
              </span>
            </div>
            <div className="t-meta trunc" title={sub}>
              {sub}
            </div>
          </div>
        </div>

        <div className="row-act" onClick={(e) => e.stopPropagation()}>
          {isDismissed ? (
            <Button
              size="sm"
              loading={rowBusy === 'restore'}
              disabled={isRowBusy}
              onClick={() => onRestoreOne(entry)}
            >
              恢复
            </Button>
          ) : (
            <>
              <Button
                size="sm"
                loading={rowBusy === 'prepare'}
                disabled={isRowBusy}
                onClick={() => {
                  onSelectRow(entry.source_key, true);
                  if (!entry.review) onPrepareOne(entry);
                }}
              >
                预览
              </Button>
              <Button
                size="sm"
                variant="primary"
                loading={rowBusy === 'live'}
                disabled={isRowBusy || engineRunning}
                onClick={() => onLiveOrganizeOne(entry)}
              >
                入库
              </Button>
              <Button
                size="sm"
                variant="ghost"
                loading={rowBusy === 'dismiss'}
                disabled={isRowBusy}
                onClick={() => onDismissOne(entry)}
              >
                忽略
              </Button>
            </>
          )}
        </div>
      </div>

      {entry.is_dir && isExpanded ? (
        <div
          style={{
            padding: '0.5rem 1.25rem 0.75rem 3.5rem',
            display: 'grid',
            gap: '0.25rem',
            background: 'var(--surface-2)',
          }}
        >
          {childState?.loading ? (
            <Skeleton style={{ height: '1.25rem', width: '55%' }} />
          ) : childState?.error ? (
            <div className="t-meta">
              {childState.error}{' '}
              <button type="button" className="text-button" onClick={() => onRetryChildren(entry.source_id)}>
                重试
              </button>
            </div>
          ) : !childState || childState.items.length === 0 ? (
            <span className="t-meta">空目录</span>
          ) : (
            childState.items.map((child) => (
              <div
                key={child.id || child.name}
                style={{ display: 'flex', justifyContent: 'space-between', gap: '0.75rem', minWidth: 0 }}
              >
                <span className="t-meta mono trunc" title={child.name}>
                  {child.name}
                </span>
                <span className="t-meta tnum" style={{ flexShrink: 0 }}>
                  {child.is_dir ? '目录' : formatBytes(child.size)}
                </span>
              </div>
            ))
          )}
        </div>
      ) : null}
    </Fragment>
  );
}
