import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  ArrowRight,
  Check,
  CheckCheck,
  FolderSearch,
  Inbox,
  RefreshCw,
  Search,
  Sparkles,
  TestTube2,
  Trash2,
  X,
} from 'lucide-react';
import { CoverThumb } from '../components/CoverThumb';
import { useToast } from '../components/Toast';
import { Badge, Button, Card, EmptyState, Skeleton } from '../components/ui';
import { api } from '../lib/api';
import {
  formatBytes,
  formatShortTime,
  normalizeReviewItem,
  routeHintLabel,
} from '../lib/format';
import type { ReviewItem } from '../types/api';

interface WorkbenchPageProps {
  onPendingCountChange?: (count: number) => void;
}

interface DraftEdit {
  number: string;
  type: 'jav' | 'cn';
}

export function WorkbenchPage({ onPendingCountChange }: WorkbenchPageProps) {
  const toast = useToast();
  const [items, setItems] = useState<ReviewItem[]>([]);
  const [statusFilter, setStatusFilter] = useState<'pending' | 'approved' | 'dismissed' | 'all'>('pending');
  const [searchQuery, setSearchQuery] = useState('');
  const [loading, setLoading] = useState(true);
  const [scanning, setScanning] = useState(false);
  const [selectedIds, setSelectedIds] = useState<Set<number>>(new Set());
  const [drafts, setDrafts] = useState<Record<number, DraftEdit>>({});
  const [busyMap, setBusyMap] = useState<Record<number, string>>({});
  const [batchBusy, setBatchBusy] = useState<'dry' | 'live' | null>(null);

  const loadItems = useCallback(
    async (status = statusFilter) => {
      setLoading(true);
      try {
        const res = await api.listReview(status === 'all' ? '' : status);
        const list = Array.isArray(res.items) ? res.items : [];
        setItems(list);
        if (status === 'pending') {
          onPendingCountChange?.(list.length);
        }
        setSelectedIds(new Set());
      } catch (err) {
        toast.error('加载待确认队列失败', err instanceof Error ? err.message : undefined);
      } finally {
        setLoading(false);
      }
    },
    [statusFilter, onPendingCountChange, toast],
  );

  useEffect(() => {
    void loadItems(statusFilter);
  }, [statusFilter, loadItems]);

  const filteredItems = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    if (!q) return items;
    return items.filter((it) => {
      const norm = normalizeReviewItem(it);
      return (
        it.source_name.toLowerCase().includes(q) ||
        it.source_dir.toLowerCase().includes(q) ||
        norm.effectiveNumber.toLowerCase().includes(q) ||
        (norm.movie?.title ?? '').toLowerCase().includes(q) ||
        (it.preview_target_dir ?? '').toLowerCase().includes(q)
      );
    });
  }, [items, searchQuery]);

  const getDraft = (item: ReviewItem): DraftEdit => {
    const existing = drafts[item.id];
    if (existing) return existing;
    const norm = normalizeReviewItem(item);
    return {
      number: norm.effectiveNumber,
      type: norm.effectiveType,
    };
  };

  const setDraft = (id: number, patch: Partial<DraftEdit>, fallback: DraftEdit) => {
    setDrafts((prev) => ({
      ...prev,
      [id]: { ...(prev[id] ?? fallback), ...patch },
    }));
  };

  const handleScan = async () => {
    setScanning(true);
    try {
      const res = await api.scanReview();
      setStatusFilter('pending');
      const list = Array.isArray(res.items) ? res.items : [];
      setItems(list);
      onPendingCountChange?.(list.length);
      setSelectedIds(new Set());
      toast.success(`目录扫描完成`, `新发现 / 更新 ${res.scanned ?? list.length} 条待确认项目`);
    } catch (err) {
      toast.error('扫描下载目录失败', err instanceof Error ? err.message : undefined);
    } finally {
      setScanning(false);
    }
  };

  const handleRescrape = async (
    item: ReviewItem,
    override?: { provider?: string; movie_id?: string },
  ) => {
    const draft = getDraft(item);
    setBusyMap((m) => ({ ...m, [item.id]: 'rescrape' }));
    try {
      const updated = await api.rescrapeReview(item.id, {
        number: draft.number.trim(),
        type: draft.type,
        ...override,
      });
      setItems((prev) => prev.map((it) => (it.id === item.id ? updated : it)));
      toast.success(
        override?.movie_id ? '已切换刮削候选' : '重新刮削完成',
        updated.preview_target_dir || updated.source_name,
      );
    } catch (err) {
      toast.error('重新刮削失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((m) => {
        const next = { ...m };
        delete next[item.id];
        return next;
      });
    }
  };

  const handleApproveOne = async (item: ReviewItem, dryRun: boolean) => {
    setBusyMap((m) => ({ ...m, [item.id]: dryRun ? 'dry' : 'live' }));
    try {
      const res = await api.approveReview(item.id, dryRun);
      toast.success(
        dryRun ? '已执行预演确认' : '已正式批准入库',
        res.record?.target_dir || item.preview_target_dir || item.source_name,
      );
      if (!dryRun) {
        setItems((prev) => {
          const next = prev.filter((it) => it.id !== item.id);
          if (statusFilter === 'pending') onPendingCountChange?.(next.length);
          return next;
        });
        setSelectedIds((prev) => {
          const next = new Set(prev);
          next.delete(item.id);
          return next;
        });
      }
    } catch (err) {
      toast.error('批准操作失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((m) => {
        const next = { ...m };
        delete next[item.id];
        return next;
      });
    }
  };

  const handleDismissOne = async (item: ReviewItem) => {
    setBusyMap((m) => ({ ...m, [item.id]: 'dismiss' }));
    try {
      await api.dismissReview(item.id);
      toast.info('已忽略该项目', item.source_name);
      setItems((prev) => {
        const next = prev.filter((it) => it.id !== item.id);
        if (statusFilter === 'pending') onPendingCountChange?.(next.length);
        return next;
      });
      setSelectedIds((prev) => {
        const next = new Set(prev);
        next.delete(item.id);
        return next;
      });
    } catch (err) {
      toast.error('忽略失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((m) => {
        const next = { ...m };
        delete next[item.id];
        return next;
      });
    }
  };

  const handleBatchApprove = async (dryRun: boolean) => {
    const ids = Array.from(selectedIds);
    if (ids.length === 0) return;
    setBatchBusy(dryRun ? 'dry' : 'live');
    try {
      const res = await api.approveReviewBatch(ids, dryRun);
      if (res.failed > 0) {
        toast.warning(
          `批量处理完成：成功 ${res.approved}，失败 ${res.failed}`,
          res.errors?.slice(0, 2).join('；'),
        );
      } else {
        toast.success(
          dryRun ? `已完成 ${res.approved} 条预演` : `已正式入库 ${res.approved} 条`,
        );
      }
      await loadItems(statusFilter);
    } catch (err) {
      toast.error('批量批准失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBatchBusy(null);
    }
  };

  const selectableIds = filteredItems
    .filter((it) => it.status === 'pending' || statusFilter === 'pending')
    .map((it) => it.id);
  const allSelected =
    selectableIds.length > 0 && selectableIds.every((id) => selectedIds.has(id));

  const toggleSelectAll = () => {
    if (allSelected) {
      setSelectedIds(new Set());
    } else {
      setSelectedIds(new Set(selectableIds));
    }
  };

  const toggleSelect = (id: number) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight text-[var(--text-primary)]">
            预演与待确认工作台
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-secondary)]">
            扫描下载目录预览重命名结果，支持手动修正番号、切换 MetaTube 候选并批量入库
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            variant="secondary"
            onClick={() => void loadItems(statusFilter)}
            disabled={loading}
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            刷新队列
          </Button>
          <Button
            size="sm"
            variant="primary"
            loading={scanning}
            onClick={() => void handleScan()}
          >
            <FolderSearch className="h-3.5 w-3.5" />
            扫描预览下载目录
          </Button>
        </div>
      </div>

      {/* Filter & Batch Bar */}
      <Card bodyClassName="p-3.5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-2">
            {(
              [
                ['pending', '待确认'],
                ['approved', '已批准'],
                ['dismissed', '已忽略'],
                ['all', '全部'],
              ] as const
            ).map(([key, label]) => (
              <button
                key={key}
                type="button"
                onClick={() => setStatusFilter(key)}
                className={`rounded-lg border px-3 py-1.5 text-xs font-medium transition-colors ${
                  statusFilter === key
                    ? 'border-[var(--brand-soft-border)] bg-[var(--brand-soft)] text-[var(--brand)]'
                    : 'border-transparent text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]'
                }`}
              >
                {label}
              </button>
            ))}

            <div className="relative ml-1">
              <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-muted)]" />
              <input
                type="text"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder="搜索文件名、番号或片名..."
                className="kk-input h-8 w-56 pr-3 pl-8 text-xs"
              />
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {selectableIds.length > 0 ? (
              <Button size="xs" variant="secondary" onClick={toggleSelectAll}>
                {allSelected ? '取消全选' : `全选 (${selectableIds.length})`}
              </Button>
            ) : null}

            {selectedIds.size > 0 ? (
              <>
                <span className="tabular-nums text-xs text-[var(--text-secondary)]">
                  已选 {selectedIds.size} 项
                </span>
                <Button
                  size="xs"
                  variant="secondary"
                  loading={batchBusy === 'dry'}
                  disabled={batchBusy !== null}
                  onClick={() => void handleBatchApprove(true)}
                >
                  <TestTube2 className="h-3.5 w-3.5 text-[var(--brand)]" />
                  批量干跑
                </Button>
                <Button
                  size="xs"
                  variant="primary"
                  loading={batchBusy === 'live'}
                  disabled={batchBusy !== null}
                  onClick={() => void handleBatchApprove(false)}
                >
                  <CheckCheck className="h-3.5 w-3.5" />
                  批量正式入库
                </Button>
              </>
            ) : null}
          </div>
        </div>
      </Card>

      {/* Queue List */}
      {loading ? (
        <div className="space-y-4">
          <Skeleton className="h-44 w-full" />
          <Skeleton className="h-44 w-full" />
        </div>
      ) : filteredItems.length === 0 ? (
        <EmptyState
          icon={<Inbox className="h-5 w-5" />}
          title={
            searchQuery
              ? '未找到匹配的待确认项目'
              : statusFilter === 'pending'
                ? '待确认队列为空'
                : '当前筛选下暂无记录'
          }
          description="点击「扫描预览下载目录」可直接拉取当前收件箱条目并预览重命名与刮削效果（不改动任何云盘文件）。"
          actions={
            <>
              <Button size="sm" variant="primary" loading={scanning} onClick={() => void handleScan()}>
                <FolderSearch className="h-3.5 w-3.5" />
                扫描预览下载目录
              </Button>
              {searchQuery ? (
                <Button size="sm" variant="secondary" onClick={() => setSearchQuery('')}>
                  清除筛选
                </Button>
              ) : null}
            </>
          }
        />
      ) : (
        <div className="space-y-4">
          {filteredItems.map((item) => {
            const norm = normalizeReviewItem(item);
            const draft = getDraft(item);
            const rowBusy = busyMap[item.id];
            const isPending = item.status === 'pending' || statusFilter === 'pending';
            const checked = selectedIds.has(item.id);
            const currentCandidateKey =
              norm.movie?.provider && norm.movie?.id
                ? `${norm.movie.provider}::${norm.movie.id}`
                : '';

            return (
              <article key={item.id} className="kk-card overflow-hidden">
                {/* Card Header */}
                <div className="flex flex-wrap items-start justify-between gap-3 border-b border-[var(--border-subtle)] bg-[var(--bg-subtle)] px-4 py-3">
                  <div className="flex min-w-0 flex-1 items-start gap-3">
                    {isPending ? (
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() => toggleSelect(item.id)}
                        aria-label={`选择 ${item.source_name}`}
                        className="mt-1 h-4 w-4 accent-[var(--brand-solid)]"
                      />
                    ) : null}

                    <div className="min-w-0 flex-1 space-y-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Badge
                          variant={
                            norm.effectiveType === 'jav' ? 'coral-solid' : 'brand-solid'
                          }
                        >
                          {norm.effectiveType === 'jav' ? '日区 JAV' : '国产洗名'}
                        </Badge>
                        {norm.effectiveNumber ? (
                          <Badge variant="coral">{norm.effectiveNumber}</Badge>
                        ) : null}
                        {norm.hasChineseSub ? (
                          <Badge variant="ok-solid">-C 中字</Badge>
                        ) : null}
                        {norm.isUncensored ? (
                          <Badge variant="warn-solid">
                            {norm.hasChineseSub ? '-UC 无码破解' : '-U 无码破解'}
                          </Badge>
                        ) : null}
                        {norm.partBadges.map((p) => (
                          <Badge key={p} variant="info">
                            {p}
                          </Badge>
                        ))}
                        <Badge variant="neutral">{routeHintLabel(item.route_hint)}</Badge>
                        {item.reason ? (
                          <Badge variant="warn">{item.reason}</Badge>
                        ) : null}
                      </div>

                      <h3 className="break-all text-sm font-semibold text-[var(--text-primary)]">
                        {item.source_name}
                      </h3>
                      <p className="break-all font-mono text-[11px] text-[var(--text-muted)]">
                        所在目录：{item.source_dir || '—'} · 更新于{' '}
                        <span className="tabular-nums">
                          {formatShortTime(item.updated_at)}
                        </span>
                      </p>
                    </div>
                  </div>

                  {/* Row Action Buttons */}
                  <div className="flex flex-wrap items-center gap-1.5">
                    <Button
                      size="xs"
                      variant="secondary"
                      loading={rowBusy === 'dry'}
                      disabled={Boolean(rowBusy)}
                      onClick={() => void handleApproveOne(item, true)}
                    >
                      <TestTube2 className="h-3.5 w-3.5 text-[var(--brand)]" />
                      批准干跑
                    </Button>
                    <Button
                      size="xs"
                      variant="primary"
                      loading={rowBusy === 'live'}
                      disabled={Boolean(rowBusy)}
                      onClick={() => void handleApproveOne(item, false)}
                    >
                      <Check className="h-3.5 w-3.5" />
                      正式入库
                    </Button>
                    <Button
                      size="xs"
                      variant="ghost"
                      loading={rowBusy === 'dismiss'}
                      disabled={Boolean(rowBusy)}
                      onClick={() => void handleDismissOne(item)}
                    >
                      <X className="h-3.5 w-3.5" />
                      忽略
                    </Button>
                  </div>
                </div>

                {/* Card Body */}
                <div className="grid gap-4 p-4 lg:grid-cols-12">
                  {/* Left: Scraped Metadata & Manual Override */}
                  <div className="space-y-3 lg:col-span-6">
                    {norm.effectiveType === 'jav' ? (
                      <div className="kk-card-subtle flex gap-3 p-3">
                        <CoverThumb
                          provider={norm.movie?.provider}
                          movieId={norm.movie?.id}
                          kind="thumb"
                          className="h-24 w-36"
                        />
                        <div className="min-w-0 flex-1 space-y-1">
                          <div className="flex flex-wrap items-center gap-1.5">
                            {norm.movie?.provider ? (
                              <Badge variant="brand">{norm.movie.provider}</Badge>
                            ) : null}
                            {norm.movie?.release_date ? (
                              <span className="tabular-nums text-[11px] text-[var(--text-muted)]">
                                {norm.movie.release_date}
                              </span>
                            ) : null}
                          </div>
                          <p className="line-clamp-2 text-sm font-medium text-[var(--text-primary)]">
                            {norm.movie?.title || '尚未刮削到标题（可修改番号后重试）'}
                          </p>
                          <p className="text-xs text-[var(--text-secondary)]">
                            演员：
                            {norm.movie?.actors && norm.movie.actors.length > 0
                              ? norm.movie.actors.join('、')
                              : '未知'}
                          </p>
                        </div>
                      </div>
                    ) : (
                      <div className="kk-card-subtle flex items-center gap-2.5 p-3 text-xs text-[var(--text-secondary)]">
                        <Sparkles className="h-4 w-4 shrink-0 text-[var(--brand)]" />
                        <span>
                          当前以「国产洗名」模式处理，可切换为「日区 JAV」并填写番号重新刮削。
                        </span>
                      </div>
                    )}

                    {/* Inline correction bar */}
                    <div className="flex flex-wrap items-center gap-2">
                      <select
                        value={draft.type}
                        onChange={(e) =>
                          setDraft(
                            item.id,
                            { type: e.target.value as 'jav' | 'cn' },
                            draft,
                          )
                        }
                        aria-label="媒体分类"
                        className="kk-input h-8 px-2.5 text-xs"
                      >
                        <option value="jav">日区 JAV</option>
                        <option value="cn">国产洗名</option>
                      </select>
                      <input
                        type="text"
                        value={draft.number}
                        onChange={(e) =>
                          setDraft(item.id, { number: e.target.value }, draft)
                        }
                        placeholder={draft.type === 'jav' ? '输入番号，如 ABP-123' : '可选标题关键字'}
                        className="kk-input h-8 min-w-[140px] flex-1 px-2.5 font-mono text-xs"
                      />
                      <Button
                        size="xs"
                        variant="secondary"
                        loading={rowBusy === 'rescrape'}
                        disabled={Boolean(rowBusy)}
                        onClick={() => void handleRescrape(item)}
                      >
                        <RefreshCw className="h-3 w-3" />
                        重新刮削
                      </Button>
                    </div>

                    {norm.candidates.length > 0 ? (
                      <div className="flex items-center gap-2">
                        <label
                          htmlFor={`cand-${item.id}`}
                          className="shrink-0 text-xs text-[var(--text-secondary)]"
                        >
                          切换候选：
                        </label>
                        <select
                          id={`cand-${item.id}`}
                          value={currentCandidateKey}
                          disabled={Boolean(rowBusy)}
                          onChange={(e) => {
                            const val = e.target.value;
                            if (!val) return;
                            const [provider, ...rest] = val.split('::');
                            const movieId = rest.join('::');
                            void handleRescrape(item, {
                              provider,
                              movie_id: movieId,
                            });
                          }}
                          className="kk-input h-8 min-w-0 flex-1 px-2.5 text-xs"
                        >
                          <option value="">选择其他 MetaTube 匹配候选...</option>
                          {norm.candidates.map((c) => (
                            <option
                              key={`${c.provider}::${c.id}`}
                              value={`${c.provider}::${c.id}`}
                            >
                              [{c.provider}] {c.number} · {c.title}
                              {c.actors?.length ? ` (${c.actors.slice(0, 2).join('/')})` : ''}
                            </option>
                          ))}
                        </select>
                      </div>
                    ) : null}
                  </div>

                  {/* Right: Output Preview & Junk Deletion List */}
                  <div className="space-y-3 lg:col-span-6">
                    <div className="kk-card-subtle p-3">
                      <p className="text-[11px] font-medium text-[var(--text-muted)]">
                        目标目录预览
                      </p>
                      <p className="mt-1 flex items-center gap-1.5 break-all font-mono text-xs font-medium text-[var(--brand)]">
                        <ArrowRight className="h-3.5 w-3.5 shrink-0" />
                        {item.preview_target_dir || '（暂无预览路径）'}
                      </p>

                      {norm.previewFiles.length > 0 ? (
                        <div className="mt-2.5 border-t border-[var(--border-subtle)] pt-2">
                          <p className="mb-1 text-[11px] font-medium text-[var(--text-muted)]">
                            输出文件 ({norm.previewFiles.length})
                          </p>
                          <ul className="space-y-0.5 font-mono text-[11px] text-[var(--text-primary)]">
                            {norm.previewFiles.map((pf, idx) => (
                              <li key={`${pf}-${idx}`} className="break-all">
                                • {pf}
                              </li>
                            ))}
                          </ul>
                        </div>
                      ) : norm.files.length > 0 ? (
                        <div className="mt-2.5 border-t border-[var(--border-subtle)] pt-2">
                          <p className="mb-1 text-[11px] font-medium text-[var(--text-muted)]">
                            原始文件 ({norm.files.length})
                          </p>
                          <ul className="space-y-0.5 font-mono text-[11px] text-[var(--text-secondary)]">
                            {norm.files.slice(0, 5).map((f, idx) => (
                              <li key={`${f.name}-${idx}`} className="flex justify-between gap-2">
                                <span className="truncate">{f.name}</span>
                                <span className="shrink-0 tabular-nums text-[var(--text-muted)]">
                                  {formatBytes(f.size)}
                                </span>
                              </li>
                            ))}
                          </ul>
                        </div>
                      ) : null}
                    </div>

                    {norm.deletedFiles.length > 0 ? (
                      <div className="rounded-lg border border-[var(--danger-soft-border)] bg-[var(--danger-soft)] p-3">
                        <p className="flex items-center gap-1.5 text-[11px] font-semibold text-[var(--danger)]">
                          <Trash2 className="h-3.5 w-3.5" />
                          入库时将清理以下垃圾文件 ({norm.deletedFiles.length})
                        </p>
                        <ul className="mt-1.5 max-h-24 space-y-0.5 overflow-y-auto font-mono text-[11px] text-[var(--danger)]">
                          {norm.deletedFiles.map((df, idx) => (
                            <li key={`${df}-${idx}`} className="break-all">
                              × {df}
                            </li>
                          ))}
                        </ul>
                      </div>
                    ) : null}
                  </div>
                </div>
              </article>
            );
          })}
        </div>
      )}
    </div>
  );
}
