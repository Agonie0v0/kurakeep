import { CheckCircle2, Sparkles, Trash2 } from 'lucide-react';
import {
  actionLabel,
  formatTimestamp,
  isTruthyFlag,
  safeParseJsonArray,
} from '../lib/format';
import type { HistoryItem } from '../types/api';
import { CoverThumb } from './CoverThumb';
import { Drawer } from './Drawer';
import { Badge } from './ui';

interface HistoryDetailDrawerProps {
  item: HistoryItem | null;
  onClose: () => void;
}

export function HistoryDetailDrawer({ item, onClose }: HistoryDetailDrawerProps) {
  const isDry = item ? isTruthyFlag(item.dry_run) : false;
  const aiUsed = item ? isTruthyFlag(item.ai_used) : false;
  const actors = item ? safeParseJsonArray<string>(item.jav_actors) : [];
  const keptFiles = item ? safeParseJsonArray<string>(item.kept_files) : [];
  const deletedFiles = item ? safeParseJsonArray<string>(item.deleted_files) : [];

  return (
    <Drawer
      open={item !== null}
      onClose={onClose}
      title={item ? item.original_name : ''}
      subtitle={item ? `记录 #${item.id} · ${formatTimestamp(item.ts)}` : ''}
    >
      {item ? (
        <div className="space-y-5">
          <div className="flex flex-wrap items-center gap-2">
            <Badge variant={item.media_type === 'jav' ? 'coral-solid' : 'brand-solid'}>
              {item.media_type === 'jav' ? '日区 JAV' : '国产洗名'}
            </Badge>
            <Badge
              variant={
                item.action === 'ingested'
                  ? 'ok'
                  : item.action === 'error'
                    ? 'danger'
                    : item.action === 'review'
                      ? 'warn'
                      : 'neutral'
              }
            >
              {actionLabel(item.action)}
            </Badge>
            <Badge variant={isDry ? 'warn' : 'ok'}>
              {isDry ? '预演 Dry-Run' : '正式执行'}
            </Badge>
            {item.jav_number ? (
              <Badge variant="coral">{item.jav_number}</Badge>
            ) : null}
            {item.jav_suffix ? (
              <Badge variant="neutral">{item.jav_suffix}</Badge>
            ) : null}
            {aiUsed ? (
              <Badge variant="info">
                <Sparkles className="h-3 w-3" />
                AI 辅助
              </Badge>
            ) : null}
          </div>

          {item.media_type === 'jav' && (item.jav_title || item.jav_provider) ? (
            <div className="kk-card-subtle flex gap-3.5 p-3.5">
              <CoverThumb
                provider={item.jav_provider}
                movieId={item.jav_id}
                kind="thumb"
                className="h-24 w-36"
              />
              <div className="min-w-0 flex-1 space-y-1.5">
                <p className="text-sm font-semibold text-[var(--text-primary)]">
                  {item.jav_title || item.jav_number}
                </p>
                {actors.length > 0 ? (
                  <p className="text-xs text-[var(--text-secondary)]">
                    演员：{actors.join('、')}
                  </p>
                ) : null}
                {item.jav_provider ? (
                  <p className="font-mono text-[11px] text-[var(--text-muted)]">
                    数据源：{item.jav_provider} / {item.jav_id || '—'}
                  </p>
                ) : null}
              </div>
            </div>
          ) : null}

          <div className="space-y-3 text-xs">
            <div className="kk-card-subtle p-3">
              <p className="text-[11px] font-medium text-[var(--text-muted)]">源路径</p>
              <p className="mt-1 break-all font-mono text-[var(--text-primary)]">
                {item.source_path || item.original_name || '—'}
              </p>
            </div>
            <div className="kk-card-subtle p-3">
              <p className="text-[11px] font-medium text-[var(--text-muted)]">目标目录</p>
              <p className="mt-1 break-all font-mono text-[var(--brand)]">
                {item.target_dir || '—'}
              </p>
            </div>
            {item.message ? (
              <div className="kk-card-subtle p-3">
                <p className="text-[11px] font-medium text-[var(--text-muted)]">处理说明</p>
                <p className="mt-1 break-words text-[var(--text-secondary)]">
                  {item.message}
                </p>
              </div>
            ) : null}
          </div>

          <div>
            <h3 className="mb-2 flex items-center gap-1.5 text-xs font-semibold text-[var(--text-primary)]">
              <CheckCircle2 className="h-3.5 w-3.5 text-[var(--ok)]" />
              保留与输出文件
              <span className="tabular-nums text-[var(--text-muted)]">
                ({keptFiles.length})
              </span>
            </h3>
            {keptFiles.length === 0 ? (
              <p className="text-xs text-[var(--text-muted)]">无记录</p>
            ) : (
              <ul className="space-y-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-subtle)] p-2.5 font-mono text-xs text-[var(--text-primary)]">
                {keptFiles.map((f, idx) => (
                  <li key={`${f}-${idx}`} className="break-all">
                    {f}
                  </li>
                ))}
              </ul>
            )}
          </div>

          <div>
            <h3 className="mb-2 flex items-center gap-1.5 text-xs font-semibold text-[var(--text-primary)]">
              <Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />
              清理垃圾文件
              <span className="tabular-nums text-[var(--text-muted)]">
                ({deletedFiles.length})
              </span>
            </h3>
            {deletedFiles.length === 0 ? (
              <p className="text-xs text-[var(--text-muted)]">无清理文件</p>
            ) : (
              <ul className="space-y-1 rounded-lg border border-[var(--danger-soft-border)] bg-[var(--danger-soft)] p-2.5 font-mono text-xs text-[var(--danger)]">
                {deletedFiles.map((f, idx) => (
                  <li key={`${f}-${idx}`} className="break-all">
                    {f}
                  </li>
                ))}
              </ul>
            )}
          </div>
        </div>
      ) : null}
    </Drawer>
  );
}
