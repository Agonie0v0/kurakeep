import { Fragment, useCallback, useEffect, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowRight,
  CheckCircle2,
  FolderSync,
  Play,
  RefreshCw,
  RotateCcw,
  Sparkles,
  Trash2,
  X,
} from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  EmptyState,
  InlineRow,
  ProgressBar,
  Skeleton,
  TableWrap,
} from '../../components/ui';
import { ApiError, api } from '../../lib/api';
import { useCategories } from '../../lib/categories';
import { formatTimestamp } from '../../lib/format';
import type {
  BackfillProgress,
  BackfillSummary,
  MediaRoot,
  MisplacedArtworkPreview,
  OverwritePolicy,
  ScrapeJob,
} from '../../types/api';

const ASSET_KINDS: ReadonlyArray<{ key: string; label: string }> = [
  { key: 'nfo', label: '缺少 NFO' },
  { key: 'poster', label: '缺少海报 (Poster)' },
  { key: 'thumb', label: '缺少缩略图 (Thumb)' },
  { key: 'fanart', label: '缺少剧照 (Fanart)' },
  { key: 'extrafanart', label: '缺少额外剧照' },
  { key: 'subtitle', label: '缺少字幕' },
  { key: 'trailer', label: '缺少预告片' },
];

const JOB_STATUS_OPTIONS = [
  ['', '全部作业状态'],
  ['failed', '失败 (failed)'],
  ['partial_assets', '部分缺失 (partial_assets)'],
  ['needs_review', '待确认 (needs_review)'],
  ['running', '执行中 (running)'],
  ['done', '已完成 (done)'],
] as const;

function jobStatusBadge(status: string) {
  switch (status) {
    case 'done':
      return <Badge variant="ok">完成</Badge>;
    case 'partial_assets':
      return <Badge variant="warn">部分资产缺失</Badge>;
    case 'needs_review':
      return <Badge variant="warn">待确认冲突</Badge>;
    case 'failed':
      return <Badge variant="danger">失败</Badge>;
    case 'running':
      return <Badge variant="brand">运行中</Badge>;
    default:
      return <Badge>{status}</Badge>;
  }
}

function parseJobSteps(raw: string): {
  steps: Record<string, string>;
  errors: Record<string, string>;
} | null {
  if (!raw || !raw.trim()) return null;
  try {
    const parsed = JSON.parse(raw) as {
      steps?: Record<string, string>;
      errors?: Record<string, string>;
    };
    if (!parsed || typeof parsed !== 'object') return null;
    return {
      steps: parsed.steps ?? {},
      errors: parsed.errors ?? {},
    };
  } catch {
    return null;
  }
}

export interface BackfillViewProps {
  onOpenMissingKind?: (
    kind: string,
    scope?: { rootId?: number; categoryId?: string },
  ) => void;
  onCountTextChange?: (text: string) => void;
}

export function BackfillView({
  onOpenMissingKind,
  onCountTextChange,
}: BackfillViewProps) {
  const toast = useToast();
  const { categories } = useCategories();

  const [roots, setRoots] = useState<MediaRoot[]>([]);
  const [rootId, setRootId] = useState<number>(0);
  const [categoryId, setCategoryId] = useState<string>('');
  const [summary, setSummary] = useState<BackfillSummary | null>(null);
  const [loadingSummary, setLoadingSummary] = useState(true);

  const [selectedKinds, setSelectedKinds] = useState<string[]>([
    'nfo',
    'poster',
    'thumb',
    'fanart',
  ]);
  const [limitInput, setLimitInput] = useState<string>('200');
  const [overwritePolicy, setOverwritePolicy] = useState<OverwritePolicy>('fill_missing');
  const [launching, setLaunching] = useState(false);
  const [progress, setProgress] = useState<BackfillProgress | null>(null);

  const [jobs, setJobs] = useState<ScrapeJob[]>([]);
  const [loadingJobs, setLoadingJobs] = useState(true);
  const [jobStatusFilter, setJobStatusFilter] = useState<string>('');
  const [retryingJobId, setRetryingJobId] = useState<number | null>(null);
  const [clearingJobs, setClearingJobs] = useState(false);
  const [expandedJobId, setExpandedJobId] = useState<number | null>(null);

  const [misplacedPreview, setMisplacedPreview] = useState<MisplacedArtworkPreview | null>(null);
  const [previewingMisplaced, setPreviewingMisplaced] = useState(false);
  const [repairingMisplaced, setRepairingMisplaced] = useState(false);
  const [syncMissingPoster, setSyncMissingPoster] = useState(true);
  const misplacedPreviewSeqRef = useRef(0);

  useEffect(() => {
    let cancelled = false;
    void api
      .listMediaRoots()
      .then((res) => {
        if (!cancelled) setRoots(res.items ?? []);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, []);

  const loadSummary = useCallback(async () => {
    setLoadingSummary(true);
    try {
      const res = await api.getBackfillSummary({
        root_id: rootId > 0 ? rootId : undefined,
        category_id: categoryId || undefined,
      });
      setSummary(res);
    } catch (err) {
      toast.error('读取缺失资源统计失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoadingSummary(false);
    }
  }, [rootId, categoryId, toast]);

  const loadJobs = useCallback(async () => {
    setLoadingJobs(true);
    try {
      const res = await api.listScrapeJobs({
        status: jobStatusFilter || undefined,
        limit: 100,
      });
      setJobs(res.items ?? []);
    } catch (err) {
      toast.error('读取作业列表失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoadingJobs(false);
    }
  }, [jobStatusFilter, toast]);

  const pollStatus = useCallback(async () => {
    try {
      const st = await api.getBackfillStatus();
      setProgress(st);
      return st;
    } catch {
      return null;
    }
  }, []);

  useEffect(() => {
    void loadSummary();
  }, [loadSummary]);

  useEffect(() => {
    misplacedPreviewSeqRef.current += 1;
    setMisplacedPreview(null);
    setPreviewingMisplaced(false);
  }, [rootId, categoryId]);

  useEffect(() => {
    void loadJobs();
  }, [loadJobs]);

  useEffect(() => {
    void pollStatus();
  }, [pollStatus]);

  useEffect(() => {
    if (!onCountTextChange) return;
    if (loadingSummary) onCountTextChange('统计中…');
    else if (summary) onCountTextChange(`核心缺失 ${summary.items_missing_core} 部`);
  }, [loadingSummary, summary, onCountTextChange]);

  useEffect(() => {
    if (!progress?.running) return;
    const timer = window.setInterval(() => {
      void pollStatus().then((st) => {
        if (st && !st.running) {
          void loadSummary();
          void loadJobs();
        }
      });
    }, 1200);
    return () => window.clearInterval(timer);
  }, [progress?.running, pollStatus, loadSummary, loadJobs]);

  const toggleKind = (k: string) => {
    setSelectedKinds((prev) =>
      prev.includes(k) ? prev.filter((item) => item !== k) : [...prev, k],
    );
  };

  const normalizeBackfillLimit = (raw: string): number => {
    const trimmed = raw.trim();
    if (!trimmed) return 200;
    const n = Number(trimmed);
    if (!Number.isFinite(n) || n <= 0) return 200;
    return Math.min(2000, Math.max(1, Math.round(n)));
  };

  const handleRunBackfill = async () => {
    if (selectedKinds.length === 0) {
      toast.warning('请至少选择一种需要补齐的资源类型');
      return;
    }
    const resolvedLimit = normalizeBackfillLimit(limitInput);
    setLimitInput(String(resolvedLimit));
    setLaunching(true);
    try {
      const res = await api.startBackfillRun({
        root_id: rootId > 0 ? rootId : undefined,
        category_id: categoryId || undefined,
        kinds: selectedKinds,
        limit: resolvedLimit,
        overwrite_policy: overwritePolicy,
      });
      setProgress(
        res.progress.running ? res.progress : { ...res.progress, running: true },
      );
      toast.success('已启动资源补齐任务');
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        toast.info('补齐任务正在运行', '已自动切换展示当前任务进度');
        const st = await pollStatus();
        if (!st?.running) {
          setProgress((prev) => ({
            running: true,
            total: prev?.total ?? 0,
            done: prev?.done ?? 0,
            succeeded: prev?.succeeded ?? 0,
            partial: prev?.partial ?? 0,
            failed: prev?.failed ?? 0,
            ...prev,
          }));
        }
      } else {
        toast.error('启动补齐失败', err instanceof Error ? err.message : undefined);
      }
    } finally {
      setLaunching(false);
    }
  };

  const handleRetryJob = async (jobId: number) => {
    setRetryingJobId(jobId);
    try {
      await api.retryScrapeJob(jobId);
      toast.success(`作业 #${jobId} 失败步骤重试完成`);
      await Promise.all([loadJobs(), loadSummary()]);
    } catch (err) {
      toast.error(`重试作业 #${jobId} 失败`, err instanceof Error ? err.message : undefined);
    } finally {
      setRetryingJobId(null);
    }
  };

  const handleClearJobs = async () => {
    setClearingJobs(true);
    try {
      const res = await api.clearScrapeJobs(jobStatusFilter || undefined);
      if (res.deleted > 0) {
        toast.success(`已清理 ${res.deleted} 条作业记录`);
      } else {
        toast.info('当前筛选下无可清理的非运行作业');
      }
      setExpandedJobId(null);
      await loadJobs();
    } catch (err) {
      toast.error('清理作业记录失败', err instanceof Error ? err.message : undefined);
    } finally {
      setClearingJobs(false);
    }
  };

  const handlePreviewMisplaced = async () => {
    const reqSeq = ++misplacedPreviewSeqRef.current;
    setPreviewingMisplaced(true);
    try {
      const res = await api.previewMisplacedArtwork({
        root_id: rootId > 0 ? rootId : undefined,
        category_id: categoryId || undefined,
      });
      if (reqSeq !== misplacedPreviewSeqRef.current) return;
      const items = res.items ?? [];
      if (res.misplaced_dirs === 0 && items.length === 0) {
        setMisplacedPreview(null);
        const warningHint =
          res.warnings && res.warnings.length > 0 ? `；${res.warnings[0]}` : '';
        toast.info(
          '未发现错位封面目录',
          `已检查 ${res.total_items_checked} 部作品${warningHint}`,
        );
      } else {
        setMisplacedPreview({ ...res, items });
      }
    } catch (err) {
      if (reqSeq !== misplacedPreviewSeqRef.current) return;
      toast.error(
        '扫描错位封面目录失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      if (reqSeq === misplacedPreviewSeqRef.current) {
        setPreviewingMisplaced(false);
      }
    }
  };

  const handleRepairMisplaced = async () => {
    const scope = {
      root_id: rootId > 0 ? rootId : undefined,
      category_id: categoryId || undefined,
    };
    const reqSeq = ++misplacedPreviewSeqRef.current;
    setRepairingMisplaced(true);
    try {
      const res = await api.repairMisplacedArtwork({
        ...scope,
        sync_missing_poster: syncMissingPoster,
        overwrite_existing: false,
      });
      const summaryText = `已归位 ${res.repaired_items} 部作品，搬回 ${res.moved_files} 个文件，清理 ${res.removed_dirs} 个多余文件夹，本地补齐 ${res.posters_synced} 张海报`;
      if (res.failed_items > 0 || (res.errors && res.errors.length > 0)) {
        const firstErr = res.errors?.[0];
        const detail = firstErr
          ? `${summaryText}；失败 ${res.failed_items} 项（${firstErr}）`
          : `${summaryText}；失败 ${res.failed_items} 项`;
        toast.warning('错位封面目录归位完成（部分失败）', detail);
      } else {
        toast.success('错位封面目录归位完成', summaryText);
      }

      await Promise.all([loadSummary(), loadJobs()]);
      if (reqSeq !== misplacedPreviewSeqRef.current) return;

      if (res.failed_items > 0) {
        try {
          const refreshed = await api.previewMisplacedArtwork(scope);
          if (reqSeq !== misplacedPreviewSeqRef.current) return;
          const refreshedItems = refreshed.items ?? [];
          setMisplacedPreview(
            refreshed.misplaced_dirs === 0 && refreshedItems.length === 0
              ? null
              : { ...refreshed, items: refreshedItems },
          );
        } catch {
          setMisplacedPreview(null);
        }
      } else {
        setMisplacedPreview(null);
      }
    } catch (err) {
      toast.error(
        '执行错位封面目录归位失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setRepairingMisplaced(false);
    }
  };

  const pct =
    progress && progress.total > 0
      ? Math.round((progress.done / progress.total) * 100)
      : 0;

  return (
    <div data-testid="media-backfill-view">
      {/* 筛选与一键发起条 */}
      <div className="emby-toolbar backfill-toolbar">
        <InlineRow gap="2" wrap>
          <select
            className="input emby-filter-select"
            aria-label="按索引目录过滤"
            value={rootId}
            onChange={(e) => setRootId(Number(e.target.value) || 0)}
          >
            <option value={0}>全部索引目录</option>
            {roots.map((r) => (
              <option key={r.id} value={r.id}>
                {r.name}
              </option>
            ))}
          </select>

          <select
            className="input emby-filter-select"
            aria-label="按分类过滤"
            value={categoryId}
            onChange={(e) => setCategoryId(e.target.value)}
          >
            <option value="">全部分类</option>
            {categories.map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
              </option>
            ))}
          </select>

          <Button
            size="sm"
            onClick={() => {
              void loadSummary();
              void loadJobs();
            }}
          >
            <RefreshCw size={13} aria-hidden="true" />
            刷新统计与作业
          </Button>

          <Button
            size="sm"
            loading={previewingMisplaced}
            disabled={repairingMisplaced}
            onClick={() => void handlePreviewMisplaced()}
            data-testid="media-backfill-misplaced-preview-btn"
          >
            <FolderSync size={13} aria-hidden="true" />
            整理错位封面目录
          </Button>
        </InlineRow>

        <Button
          size="sm"
          variant="primary"
          loading={launching}
          disabled={Boolean(progress?.running)}
          onClick={() => void handleRunBackfill()}
          data-testid="media-backfill-launch-btn"
        >
          <Play size={13} aria-hidden="true" />
          一键补齐所选缺失资产
        </Button>
      </div>

      {/* 缺失资源概览卡片 */}
      <div className="library-filters u-grid u-gap-4">
        {loadingSummary && !summary ? (
          <div className="media-missing-grid">
            {Array.from({ length: 7 }, (_, i) => (
              <Skeleton key={i} size="card" />
            ))}
          </div>
        ) : summary ? (
          <>
            <InlineRow gap="2" wrap>
              <Badge variant="brand">索引总计 {summary.total_items} 部</Badge>
              <Badge variant={summary.items_missing_core > 0 ? 'warn' : 'ok'}>
                {summary.items_missing_core > 0
                  ? `核心资产缺失 ${summary.items_missing_core} 部`
                  : '核心资产已完整'}
              </Badge>
              <span className="t-meta">点击下方卡片可勾选/取消需要补齐的类型</span>
            </InlineRow>

            <div className="media-missing-grid" data-testid="media-missing-cards">
              {ASSET_KINDS.map(({ key, label }) => {
                const cnt = summary.missing_by_kind[key] ?? 0;
                const active = selectedKinds.includes(key);
                return (
                  <div
                    key={key}
                    role="button"
                    tabIndex={0}
                    className={`media-missing-card${active ? ' is-active' : ''}`}
                    data-testid={`media-missing-card-${key}`}
                    onClick={() => toggleKind(key)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault();
                        toggleKind(key);
                      }
                    }}
                  >
                    <div className="u-flex u-between u-items-center">
                      <span className="t-meta">{label}</span>
                      <input
                        type="checkbox"
                        checked={active}
                        onChange={() => {}}
                        aria-label={`选择补齐 ${label}`}
                      />
                    </div>
                    <div className="media-missing-count">{cnt}</div>
                    {onOpenMissingKind && cnt > 0 ? (
                      <button
                        type="button"
                        className="text-button t-meta"
                        style={{ textAlign: 'left' }}
                        onClick={(e) => {
                          e.stopPropagation();
                          onOpenMissingKind(key, {
                            rootId: rootId > 0 ? rootId : undefined,
                            categoryId: categoryId || undefined,
                          });
                        }}
                      >
                        在媒体库筛选查看 →
                      </button>
                    ) : null}
                  </div>
                );
              })}
            </div>
          </>
        ) : null}

        {/* 补齐参数与实时进度 */}
        <div
          className={`backfill-params-bar${
            progress && (progress.running || progress.total > 0) ? ' has-progress' : ''
          }`}
        >
          <InlineRow gap="3" wrap>
            <InlineRow gap="1">
              <label className="t-meta" htmlFor="backfill-limit">
                单次上限
              </label>
              <input
                id="backfill-limit"
                type="number"
                min={1}
                max={2000}
                className="input is-sm tnum"
                style={{ width: '5.5rem' }}
                value={limitInput}
                onChange={(e) => setLimitInput(e.target.value)}
                onBlur={() => setLimitInput(String(normalizeBackfillLimit(limitInput)))}
              />
            </InlineRow>

            <InlineRow gap="1">
              <label className="t-meta" htmlFor="backfill-policy">
                写入策略
              </label>
              <select
                id="backfill-policy"
                className="input is-sm"
                value={overwritePolicy}
                onChange={(e) => setOverwritePolicy(e.target.value as OverwritePolicy)}
              >
                <option value="fill_missing">仅补齐缺失 (fill_missing)</option>
                <option value="overwrite">强制覆盖重刮 (overwrite)</option>
              </select>
            </InlineRow>

            <span className="t-meta tnum">已选 {selectedKinds.length} 项类型</span>
          </InlineRow>

          {progress && (progress.running || progress.total > 0) ? (
            <div className="u-grid u-gap-2" data-testid="media-backfill-progress">
              <ProgressBar
                value={pct}
                tone={progress.failed > 0 ? 'warn' : 'ok'}
                minVisible={progress.running}
              />
              <InlineRow gap="2" wrap className="t-meta tnum">
                <Badge variant={progress.running ? 'brand' : 'neutral'}>
                  <Sparkles size={11} aria-hidden="true" />
                  {progress.running ? '补齐任务进行中' : '最近补齐完成'}
                </Badge>
                <span>
                  {progress.done} / {progress.total}
                </span>
                <span>成功 {progress.succeeded}</span>
                <span>部分完成 {progress.partial}</span>
                <span>失败 {progress.failed}</span>
                {progress.current ? <span>正在处理：{progress.current}</span> : null}
              </InlineRow>
            </div>
          ) : null}
        </div>

        {/* 错位封面目录预览与一键归位面板 */}
        {misplacedPreview && misplacedPreview.items.length > 0 ? (
          <div
            className="media-surface-box"
            data-testid="media-misplaced-preview-panel"
          >
            <InlineRow justify="between" wrap gap="2">
              <InlineRow gap="2" wrap>
                <strong className="t-section">错位封面目录整理预览</strong>
                <Badge variant="warn">
                  发现 {misplacedPreview.misplaced_dirs} 个错位目录
                </Badge>
                <Badge variant="brand">
                  可搬回 {misplacedPreview.movable_files} 个文件
                </Badge>
                <Badge variant={misplacedPreview.missing_local_posters > 0 ? 'warn' : 'neutral'}>
                  原 STRM 目录缺 poster.jpg {misplacedPreview.missing_local_posters} 处
                </Badge>
                <span className="t-meta">
                  已检查 {misplacedPreview.total_items_checked} 部作品
                </span>
              </InlineRow>

              <InlineRow gap="2" wrap>
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={repairingMisplaced}
                  onClick={() => setMisplacedPreview(null)}
                  data-testid="media-misplaced-close-btn"
                >
                  <X size={13} aria-hidden="true" />
                  关闭预览
                </Button>
                <Button
                  size="sm"
                  variant="primary"
                  loading={repairingMisplaced}
                  disabled={repairingMisplaced}
                  onClick={() => void handleRepairMisplaced()}
                  data-testid="media-misplaced-repair-btn"
                >
                  <FolderSync size={13} aria-hidden="true" />
                  一键归位并清理错位目录
                </Button>
              </InlineRow>
            </InlineRow>

            {misplacedPreview.warnings && misplacedPreview.warnings.length > 0 ? (
              <div className="u-grid u-gap-1">
                {misplacedPreview.warnings.map((w, idx) => (
                  <div
                    key={idx}
                    className="u-flex u-items-center u-gap-1 t-meta u-warn"
                  >
                    <AlertTriangle size={12} className="u-shrink-0" aria-hidden="true" />
                    <span className="u-break-word">{w}</span>
                  </div>
                ))}
              </div>
            ) : null}

            <label className="media-check-label">
              <input
                type="checkbox"
                checked={syncMissingPoster}
                disabled={repairingMisplaced}
                onChange={(e) => setSyncMissingPoster(e.target.checked)}
                data-testid="media-misplaced-sync-poster-checkbox"
              />
              <span>
                同时为原 STRM 目录本地生成缺失的 poster.jpg（纯本地，不访问网盘与刮削站）
              </span>
            </label>

            <div
              className="u-grid u-gap-2"
              style={{ maxHeight: 320, overflowY: 'auto' }}
              data-testid="media-misplaced-preview-list"
            >
              {misplacedPreview.items.map((entry) => {
                const entryTitle =
                  entry.number && entry.title
                    ? `${entry.number} · ${entry.title}`
                    : entry.number || entry.title || `#${entry.item_id}`;
                return (
                  <div
                    key={`${entry.item_id}-${entry.misplaced_dir}`}
                    className="media-trace-detail u-grid u-gap-1"
                  >
                    <InlineRow justify="between" wrap gap="2">
                      <span className="t-item u-break-word">{entryTitle}</span>
                      <InlineRow gap="1" wrap>
                        {entry.target_has_strm ? (
                          <Badge variant="ok">原目录含 .strm</Badge>
                        ) : !entry.target_exists ? (
                          <Badge variant="warn">原目录未建</Badge>
                        ) : (
                          <Badge variant="neutral">原目录已建</Badge>
                        )}
                        {entry.missing_local_poster ? (
                          <Badge variant="brand">缺本地 poster.jpg</Badge>
                        ) : null}
                        {entry.skip_reason ? (
                          <Badge variant="warn">跳过：{entry.skip_reason}</Badge>
                        ) : null}
                      </InlineRow>
                    </InlineRow>

                    <div className="t-meta u-grid u-gap-1">
                      <div className="u-flex u-items-center u-gap-1" style={{ flexWrap: 'wrap' }}>
                        <span className="u-muted">错位目录：</span>
                        <span className="mono u-break-all">{entry.misplaced_dir}</span>
                        <ArrowRight size={12} className="u-shrink-0 u-muted" aria-hidden="true" />
                        <span className="u-muted">原 STRM 目录：</span>
                        <span className="mono u-break-all">{entry.target_dir}</span>
                      </div>
                      <div>
                        <span className="u-muted">待搬回文件：</span>
                        <span className="mono u-break-word">
                          {(entry.files ?? []).length > 0
                            ? entry.files.join(', ')
                            : '无待搬回文件'}
                        </span>
                      </div>
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        ) : null}
      </div>

      {/* scrape_jobs 作业队列 */}
      <div className="panel-body">
        <InlineRow justify="between" wrap gap="2">
          <strong className="t-section">刮削与补齐作业队列 (scrape_jobs)</strong>
          <InlineRow gap="2" wrap>
            <select
              className="input emby-filter-select"
              aria-label="按作业状态筛选"
              value={jobStatusFilter}
              onChange={(e) => setJobStatusFilter(e.target.value)}
            >
              {JOB_STATUS_OPTIONS.map(([val, lbl]) => (
                <option key={val || 'all'} value={val}>
                  {lbl}
                </option>
              ))}
            </select>
            <Button
              size="sm"
              variant="ghost"
              loading={clearingJobs}
              disabled={jobs.filter((j) => j.status !== 'running').length === 0}
              onClick={() => void handleClearJobs()}
              data-testid="media-clear-scrape-jobs-btn"
            >
              <Trash2 size={13} aria-hidden="true" />
              清理历史记录
            </Button>
          </InlineRow>
        </InlineRow>

        {loadingJobs ? (
          <Skeleton size="row" />
        ) : jobs.length === 0 ? (
          <EmptyState
            icon={<CheckCircle2 size={20} />}
            title="暂无补齐作业记录"
            description="发起一次一键补齐或重刮后，可在此追踪每一步的状态与重试失败步骤。"
            compact
          />
        ) : (
          <TableWrap data-testid="media-scrape-jobs-table">
            <table className="tbl">
              <thead>
                <tr>
                  <th>ID</th>
                  <th>作品 / 番号</th>
                  <th>状态</th>
                  <th>当前 / 失败步骤</th>
                  <th>重试次数</th>
                  <th>错误信息</th>
                  <th>更新时间</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {jobs.map((j) => {
                  const canRetry =
                    j.status === 'failed' ||
                    j.status === 'partial_assets' ||
                    j.status === 'needs_review';
                  const parsed = parseJobSteps(j.result_json);
                  const isExpanded = expandedJobId === j.id;
                  const primaryLabel =
                    j.number && j.item_title
                      ? `${j.number} · ${j.item_title}`
                      : j.number || j.item_title || '—';
                  const secondaryLabel = j.target_dir || j.source_key;
                  return (
                    <Fragment key={j.id}>
                      <tr>
                        <td className="mono tnum">#{j.id}</td>
                        <td>
                          <div className="t-item trunc" style={{ maxWidth: '16rem' }} title={primaryLabel}>
                            {primaryLabel}
                          </div>
                          <div className="t-meta mono trunc" style={{ maxWidth: '16rem' }} title={secondaryLabel}>
                            {secondaryLabel}
                          </div>
                        </td>
                        <td>{jobStatusBadge(j.status)}</td>
                        <td className="mono">
                          {j.failed_step ? (
                            <span className="badge b-danger">{j.failed_step}</span>
                          ) : (
                            j.step || '—'
                          )}
                        </td>
                        <td className="tnum mono">
                          {j.attempts} / {j.max_attempts}
                        </td>
                        <td className="t-meta" style={{ maxWidth: '18rem', overflow: 'hidden' }}>
                          {j.error_msg ? (
                            <div className="u-flex u-items-center u-gap-1 u-min-w-0" style={{ maxWidth: '100%' }}>
                              <AlertTriangle size={12} className="u-shrink-0 u-danger" aria-hidden="true" />
                              <span className="trunc u-min-w-0" title={j.error_msg}>
                                {j.error_msg}
                              </span>
                            </div>
                          ) : (
                            '—'
                          )}
                        </td>
                        <td className="t-meta mono tnum" style={{ whiteSpace: 'nowrap' }}>
                          {formatTimestamp(j.updated_at)}
                        </td>
                        <td style={{ whiteSpace: 'nowrap' }}>
                          <InlineRow gap="1">
                            {parsed ? (
                              <Button
                                size="sm"
                                variant="ghost"
                                onClick={() =>
                                  setExpandedJobId((cur) => (cur === j.id ? null : j.id))
                                }
                              >
                                {isExpanded ? '收起步骤' : '步骤明细'}
                              </Button>
                            ) : null}
                            {canRetry ? (
                              <Button
                                size="sm"
                                variant="primary"
                                loading={retryingJobId === j.id}
                                disabled={retryingJobId !== null}
                                onClick={() => void handleRetryJob(j.id)}
                                data-testid={`media-retry-job-${j.id}`}
                              >
                                <RotateCcw size={13} aria-hidden="true" />
                                重试失败步骤
                              </Button>
                            ) : null}
                          </InlineRow>
                        </td>
                      </tr>
                      {isExpanded && parsed ? (
                        <tr>
                          <td colSpan={8}>
                            <div className="media-trace-detail">
                              <InlineRow gap="2" wrap>
                                {Object.entries(parsed.steps).map(([stepName, stepStatus]) => (
                                  <Badge
                                    key={stepName}
                                    variant={
                                      stepStatus === 'done'
                                        ? 'ok'
                                        : stepStatus === 'failed'
                                          ? 'danger'
                                          : stepStatus === 'skipped'
                                            ? 'warn'
                                            : 'neutral'
                                    }
                                  >
                                    {stepName}: {stepStatus === 'skipped' ? '跳过' : stepStatus}
                                  </Badge>
                                ))}
                              </InlineRow>
                              {Object.entries(parsed.errors).map(([stepName, msg]) => (
                                <div key={stepName} className="mono u-break-word">
                                  {stepName}: {msg}
                                </div>
                              ))}
                            </div>
                          </td>
                        </tr>
                      ) : null}
                    </Fragment>
                  );
                })}
              </tbody>
            </table>
          </TableWrap>
        )}
      </div>
    </div>
  );
}
