import { useCallback, useEffect, useState } from 'react';
import {
  ChevronLeft,
  ChevronRight,
  Download,
  History as HistoryIcon,
  RefreshCw,
  Search,
} from 'lucide-react';
import { CoverThumb } from '../components/CoverThumb';
import { HistoryDetailDrawer } from '../components/HistoryDetailDrawer';
import { useToast } from '../components/Toast';
import { Badge, Button, Card, EmptyState, Skeleton } from '../components/ui';
import { api, buildCnCoverUrl } from '../lib/api';
import {
  actionLabel,
  formatShortTime,
  isTruthyFlag,
  safeParseJsonArray,
} from '../lib/format';
import type { HistoryItem } from '../types/api';

const PAGE_SIZE = 25;

export function HistoryPage() {
  const toast = useToast();
  const [items, setItems] = useState<HistoryItem[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [mediaType, setMediaType] = useState<'' | 'jav' | 'cn'>('');
  const [action, setAction] = useState('');
  const [onlyLive, setOnlyLive] = useState(false);
  const [queryInput, setQueryInput] = useState('');
  const [appliedQuery, setAppliedQuery] = useState('');
  const [loading, setLoading] = useState(true);
  const [selected, setSelected] = useState<HistoryItem | null>(null);

  const loadHistory = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.queryHistory({
        page,
        page_size: PAGE_SIZE,
        media_type: mediaType,
        action,
        q: appliedQuery,
        only_live: onlyLive,
      });
      setItems(Array.isArray(res.items) ? res.items : []);
      setTotal(res.total ?? 0);
    } catch (err) {
      toast.error('查询入库历史失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [page, mediaType, action, appliedQuery, onlyLive, toast]);

  useEffect(() => {
    void loadHistory();
  }, [loadHistory]);

  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));

  const applySearch = () => {
    setPage(1);
    setAppliedQuery(queryInput.trim());
  };

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight text-[var(--text-primary)]">
            入库历史审计
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-secondary)]">
            按媒体分类、动作、干跑/正式状态检索全量历史记录，点击行查看文件与元信息详情
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <a
            href={api.exportHistoryUrl('csv')}
            download="kurakeep-history.csv"
            className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] px-3 text-xs font-medium text-[var(--text-primary)] transition-colors hover:bg-[var(--bg-hover)]"
          >
            <Download className="h-3.5 w-3.5" />
            导出 CSV
          </a>
          <a
            href={api.exportHistoryUrl('json')}
            download="kurakeep-history.json"
            className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] px-3 text-xs font-medium text-[var(--text-primary)] transition-colors hover:bg-[var(--bg-hover)]"
          >
            <Download className="h-3.5 w-3.5" />
            导出 JSON
          </a>
        </div>
      </div>

      {/* Filter Bar */}
      <Card bodyClassName="p-3.5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-2">
            {(
              [
                ['', '全部'],
                ['jav', '日区 JAV'],
                ['cn', '国产洗名'],
              ] as const
            ).map(([val, label]) => (
              <button
                key={val || 'all'}
                type="button"
                onClick={() => {
                  setMediaType(val);
                  setPage(1);
                }}
                className={`rounded-lg border px-3 py-1.5 text-xs font-medium transition-colors ${
                  mediaType === val
                    ? 'border-[var(--brand-soft-border)] bg-[var(--brand-soft)] text-[var(--brand)]'
                    : 'border-transparent text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]'
                }`}
              >
                {label}
              </button>
            ))}

            <select
              value={action}
              onChange={(e) => {
                setAction(e.target.value);
                setPage(1);
              }}
              aria-label="动作类型过滤"
              className="kk-input h-8 px-2.5 text-xs"
            >
              <option value="">全部动作</option>
              <option value="ingested">已入库</option>
              <option value="review">待确认</option>
              <option value="skipped">已跳过</option>
              <option value="error">异常</option>
            </select>

            <label className="ml-1 flex cursor-pointer items-center gap-1.5 text-xs text-[var(--text-secondary)]">
              <input
                type="checkbox"
                checked={onlyLive}
                onChange={(e) => {
                  setOnlyLive(e.target.checked);
                  setPage(1);
                }}
                className="accent-[var(--brand-solid)]"
              />
              仅看正式跑
            </label>
          </div>

          <div className="flex items-center gap-2">
            <div className="relative">
              <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-muted)]" />
              <input
                type="text"
                value={queryInput}
                onChange={(e) => setQueryInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') applySearch();
                }}
                placeholder="搜原名、番号、标题或目标路径..."
                className="kk-input h-8 w-60 pr-3 pl-8 text-xs"
              />
            </div>
            <Button size="xs" variant="secondary" onClick={applySearch}>
              搜索
            </Button>
            <Button
              size="xs"
              variant="ghost"
              onClick={() => void loadHistory()}
              aria-label="刷新"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            </Button>
          </div>
        </div>
      </Card>

      {/* Table */}
      <Card bodyClassName="p-0">
        {loading && items.length === 0 ? (
          <div className="space-y-2 p-5">
            <Skeleton className="h-10 w-full" />
            <Skeleton className="h-10 w-full" />
            <Skeleton className="h-10 w-full" />
            <Skeleton className="h-10 w-full" />
          </div>
        ) : items.length === 0 ? (
          <div className="p-5">
            <EmptyState
              icon={<HistoryIcon className="h-5 w-5" />}
              title="暂无符合条件的入库记录"
              description="尝试放宽筛选条件，或在系统完成一次干跑/正式整理后再回来查阅审计明细。"
              actions={
                mediaType || action || onlyLive || appliedQuery ? (
                  <Button
                    size="sm"
                    variant="secondary"
                    onClick={() => {
                      setMediaType('');
                      setAction('');
                      setOnlyLive(false);
                      setQueryInput('');
                      setAppliedQuery('');
                      setPage(1);
                    }}
                  >
                    重置全部筛选
                  </Button>
                ) : null
              }
            />
          </div>
        ) : (
          <>
            <div className="overflow-x-auto">
              <table className="w-full border-collapse text-left text-xs">
                <thead>
                  <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-subtle)] text-[var(--text-secondary)]">
                    <th className="px-4 py-2.5 font-medium">时间</th>
                    <th className="px-3 py-2.5 font-medium">分类 / 番号</th>
                    <th className="px-3 py-2.5 font-medium">状态</th>
                    <th className="px-3 py-2.5 font-medium">原名 / 片名</th>
                    <th className="px-3 py-2.5 font-medium">目标路径</th>
                    <th className="px-4 py-2.5 text-right font-medium">保留 / 删垃圾</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border-subtle)]">
                  {items.map((item) => {
                    const isJav = item.media_type === 'jav';
                    const isDry = isTruthyFlag(item.dry_run);
                    const keptCount = safeParseJsonArray(item.kept_files).length;
                    const delCount = safeParseJsonArray(item.deleted_files).length;
                    return (
                      <tr
                        key={item.id}
                        onClick={() => setSelected(item)}
                        className="cursor-pointer transition-colors hover:bg-[var(--bg-subtle)]"
                      >
                        <td className="whitespace-nowrap px-4 py-3 tabular-nums text-[var(--text-secondary)]">
                          {formatShortTime(item.ts)}
                        </td>
                        <td className="whitespace-nowrap px-3 py-3">
                          <div className="flex items-center gap-1.5">
                            <Badge variant={isJav ? 'coral-solid' : 'brand-solid'}>
                              {isJav ? '日区' : '国产'}
                            </Badge>
                            {item.jav_number ? (
                              <Badge variant="coral">{item.jav_number}</Badge>
                            ) : null}
                            {item.jav_suffix ? (
                              <Badge variant="neutral">{item.jav_suffix}</Badge>
                            ) : null}
                          </div>
                        </td>
                        <td className="whitespace-nowrap px-3 py-3">
                          <div className="flex items-center gap-1.5">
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
                            {isDry ? <Badge variant="warn">干跑</Badge> : null}
                          </div>
                        </td>
                        <td className="max-w-xs px-3 py-3">
                          <div className="flex items-center gap-2.5">
                            {isJav && item.jav_provider && item.jav_id ? (
                              <CoverThumb
                                provider={item.jav_provider}
                                movieId={item.jav_id}
                                kind="thumb"
                                className="h-10 w-14"
                              />
                            ) : !isJav && item.cover_file ? (
                              <CoverThumb
                                src={buildCnCoverUrl(item.id, item.cover_file)}
                                alt={item.jav_title || item.original_name}
                                className="h-10 w-14"
                              />
                            ) : null}
                            <div className="min-w-0 flex-1">
                              <p className="truncate font-medium text-[var(--text-primary)]">
                                {item.jav_title || item.original_name}
                              </p>
                              {item.jav_title ? (
                                <p className="truncate font-mono text-[11px] text-[var(--text-muted)]">
                                  {item.original_name}
                                </p>
                              ) : null}
                            </div>
                          </div>
                        </td>
                        <td className="max-w-xs px-3 py-3 font-mono text-[var(--brand)]">
                          <span className="block truncate">
                            {item.target_dir || item.message || '—'}
                          </span>
                        </td>
                        <td className="whitespace-nowrap px-4 py-3 text-right tabular-nums text-[var(--text-secondary)]">
                          <span>{keptCount}</span>
                          <span className="mx-1 text-[var(--text-muted)]">/</span>
                          <span className={delCount > 0 ? 'text-[var(--danger)]' : ''}>
                            {delCount}
                          </span>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-3 border-t border-[var(--border-subtle)] px-4 py-3 text-xs text-[var(--text-secondary)]">
              <span className="tabular-nums">
                共 {total} 条记录 · 第 {page} / {totalPages} 页
              </span>
              <div className="flex items-center gap-1.5">
                <Button
                  size="xs"
                  variant="secondary"
                  disabled={page <= 1}
                  onClick={() => setPage((p) => Math.max(1, p - 1))}
                >
                  <ChevronLeft className="h-3.5 w-3.5" />
                  上一页
                </Button>
                <Button
                  size="xs"
                  variant="secondary"
                  disabled={page >= totalPages}
                  onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
                >
                  下一页
                  <ChevronRight className="h-3.5 w-3.5" />
                </Button>
              </div>
            </div>
          </>
        )}
      </Card>

      <HistoryDetailDrawer
        item={selected}
        onClose={() => setSelected(null)}
        onItemUpdated={(updated) => {
          setSelected(updated);
          setItems((prev) => prev.map((it) => (it.id === updated.id ? updated : it)));
        }}
      />
    </div>
  );
}
