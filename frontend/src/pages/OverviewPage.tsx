import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
} from 'react';
import {
  Activity,
  Check,
  CheckCircle2,
  Clapperboard,
  Clock,
  Cloud,
  Database,
  Download,
  FlaskConical,
  FolderOpen,
  HardDrive,
  HeartPulse,
  Inbox,
  LayoutGrid,
  Pencil,
  Plus,
  RefreshCw,
  ScanEye,
  ShieldCheck,
  Sparkles,
  Square,
  Tags,
  Timer,
  Workflow,
  Zap,
  type LucideIcon,
} from 'lucide-react';
import { Button, Callout, Modal, ProgressBar, Skeleton } from '../components/ui';
import { coverSources } from '../components/HistoryDetailDrawer';
import { SECTION_META } from '../components/Navigation';
import { OpticVeil } from '../components/OpticVeil';
import { useToast } from '../components/Toast';
import { api, resolveScrapeImageUrl } from '../lib/api';
import { useCategories } from '../lib/categories';
import { useDiagnostics } from '../lib/diagnostics';
import {
  formatBytes,
  formatShortTime,
  normalizeReviewItem,
  phaseLabel,
} from '../lib/format';
import { isOfflineTaskActive, taskProgressPct } from '../lib/offline';
import {
  paletteForKey,
  spawnSparkles,
  useRollingNumber,
} from '../lib/prism-bus';
import type {
  BackfillSummary,
  CanonicalNavPage,
  HistoryItem,
  LibrarySummary,
  NavPage,
  OfflineTask,
  PanelResponse,
  ReviewItem,
  SystemStatus,
} from '../types/api';
import { IngestTrend } from './overview/IngestTrend';
import { LiquidStorageOrb } from './overview/LiquidStorageOrb';
import { PrismCoverflow } from './overview/PrismCoverflow';
import { useLibraryRequest } from './library/useLibraryRequest';
import '../styles/overview.css';

export interface OverviewPageProps {
  status: SystemStatus | null;
  panel: PanelResponse | null;
  error: string;
  offlineTasks: OfflineTask[] | null | undefined;
  onRefresh: () => Promise<void>;
  onNewOffline: () => void;
  onNavigate: (page: NavPage, tab?: string) => void;
  onPreview: () => Promise<void>;
  onConfirmRun: () => void;
  onCancelRun: () => Promise<void>;
  onOpenLibrary: (opts: { focusId: number }) => void;
  onOpenReview: (id: number) => void;
  onOpenSetupWizard?: () => void;
}

const numberFmt = new Intl.NumberFormat('zh-CN');

type Shortcut = {
  name: string;
  icon: LucideIcon;
  page: NavPage | 'new';
  tab?: string;
};

function pageShortcut(page: CanonicalNavPage): Shortcut {
  const { name, icon } = SECTION_META[page];
  return { name, icon, page };
}

// 浏览器本地存储依赖数组索引（保留 0..15 顺序，新增项请追加至末尾）
const shortcuts: Shortcut[] = [
  { name: '手动整理', icon: Inbox, page: 'organize', tab: 'inbox' },
  { name: '新建下载', icon: Download, page: 'new' },
  pageShortcut('explorer'),
  { name: '智能洗版', icon: ShieldCheck, page: 'maintenance', tab: 'replacement' },
  { name: '识别词与命名', icon: Tags, page: 'rules', tab: 'words' },
  { name: '编号测试', icon: FlaskConical, page: 'rules', tab: 'sandbox' },
  pageShortcut('organize'),
  { name: '别名学习', icon: Sparkles, page: 'rules', tab: 'learning' },
  pageShortcut('ops'),
  { name: '备份与恢复', icon: HardDrive, page: 'ops', tab: 'backup' },
  { name: '定时计划', icon: Timer, page: 'organize', tab: 'schedule' },
  pageShortcut('settings'),
  { name: 'Article 联动', icon: Workflow, page: 'organize', tab: 'article' },
  pageShortcut('scraper'),
  pageShortcut('actors'),
  pageShortcut('maintenance'),
];

const DEFAULT_SHORTCUTS = [13, 0, 14, 15, 1, 2];
const shortcutKey = 'kurakeep.shortcuts.v1';

function loadShortcuts(): number[] {
  try {
    const saved: unknown = JSON.parse(localStorage.getItem(shortcutKey) ?? 'null');
    if (
      Array.isArray(saved) &&
      saved.length === 6 &&
      new Set(saved).size === 6 &&
      saved.every((id) => Number.isInteger(id) && Boolean(shortcuts[id as number]))
    ) {
      return saved as number[];
    }
  } catch {
    /* 本地存储不可用时使用默认顺序 */
  }
  return DEFAULT_SHORTCUTS;
}

function handleLensPointerMove(e: ReactPointerEvent<HTMLElement>) {
  if (!window.matchMedia('(hover: hover) and (pointer: fine)').matches) return;
  const el = e.currentTarget;
  const r = el.getBoundingClientRect();
  el.style.setProperty('--mx', `${Math.round(e.clientX - r.left)}px`);
  el.style.setProperty('--my', `${Math.round(e.clientY - r.top)}px`);
}

function CapacityDialog({ close }: { close: () => void }) {
  const { data, error, reload } = useLibraryRequest(api.getLibrarySummary);
  const totalBytes = data?.total_bytes ?? 0;
  const buckets = data?.storage_ledger?.filter((bucket) => bucket.count > 0) ?? [];

  return (
    <Modal title="媒体容量台账" onClose={close}>
      <div className="capacity-list" data-testid="overview-storage-ledger">
        {error ? (
          <Callout role="alert" tone="danger" actions={<Button onClick={reload}>重试</Button>}>
            {error}
          </Callout>
        ) : null}
        {!error && !data ? <Skeleton panel /> : null}
        {data ? (
          <>
            <p>
              已入库 {numberFmt.format(data.totals.total_ingested)} 部 ·{' '}
              {totalBytes ? formatBytes(totalBytes) : '0 B'}
            </p>
            {buckets.map((bucket) => (
              <div key={bucket.key}>
                <span>
                  {bucket.label} · {numberFmt.format(bucket.count)} 部
                </span>
                <ProgressBar
                  value={totalBytes ? (100 * bucket.total_bytes) / totalBytes : 0}
                  ariaLabel={`${bucket.label} 容量占比`}
                />
                <span>{formatBytes(bucket.total_bytes)}</span>
              </div>
            ))}
            <p>
              其中 4K 影片 {numberFmt.format(data.quality_counts?.['4K'] ?? 0)} 部 · 已清理冗余文件{' '}
              {numberFmt.format(data.totals.deleted_junk)} 个
            </p>
          </>
        ) : null}
      </div>
    </Modal>
  );
}

function ShortcutsModal({
  chosen,
  onSave,
  onClose,
}: {
  chosen: number[];
  onSave: (next: number[]) => void;
  onClose: () => void;
}) {
  const [draft, setDraft] = useState<number[]>(chosen);
  const toast = useToast();

  const save = () => {
    if (draft.length !== 6) return;
    try {
      localStorage.setItem(shortcutKey, JSON.stringify(draft));
    } catch {
      toast.warning('浏览器存储不可用，快捷入口仅本次生效');
    }
    onSave(draft);
    onClose();
  };

  return (
    <Modal
      title={`自定义常用入口（${draft.length}/6）`}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>取消</Button>
          <Button variant="primary" onClick={save} disabled={draft.length !== 6}>
            保存配置
          </Button>
        </>
      }
    >
      <div className="tool-choices">
        {shortcuts.map(({ name, icon: Icon }, id) => {
          const picked = draft.includes(id);
          return (
            <button
              key={id}
              type="button"
              aria-pressed={picked}
              disabled={!picked && draft.length >= 6}
              onClick={() =>
                setDraft(
                  picked ? draft.filter((v) => v !== id) : [...draft, id],
                )
              }
            >
              <Icon size={15} />
              {name}
              {picked ? <span>{draft.indexOf(id) + 1}</span> : null}
            </button>
          );
        })}
      </div>
    </Modal>
  );
}

function ReviewMiniCover({ item }: { item: ReviewItem }) {
  const norm = useMemo(() => normalizeReviewItem(item), [item]);
  const coverUrl = useMemo(() => {
    const movie = norm.movie;
    if (!movie) return null;
    return resolveScrapeImageUrl({
      provider: movie.provider,
      movieId: movie.id,
      imageUrl: movie.poster_url || movie.thumb_url || movie.cover_url,
      kind: 'primary',
    });
  }, [norm.movie]);

  const [failed, setFailed] = useState(false);
  useEffect(() => {
    setFailed(false);
  }, [coverUrl]);

  const pal = paletteForKey(norm.effectiveNumber || item.id || item.source_name);
  const bg = `radial-gradient(circle at 25% 20%, ${pal.a}, transparent 60%), linear-gradient(155deg, ${pal.b}, #0f172a)`;

  return (
    <OpticVeil mini className="rev-mini-box">
      <div className="rev-mini-fill" style={{ background: bg }}>
        {coverUrl && !failed ? (
          <img
            src={coverUrl}
            alt={norm.movie?.title || item.source_name}
            loading="lazy"
            decoding="async"
            referrerPolicy="no-referrer"
            className="prism-mini-img"
            onError={() => setFailed(true)}
          />
        ) : (
          <Clapperboard size={14} className="rev-mini-fallback" aria-hidden="true" />
        )}
      </div>
    </OpticVeil>
  );
}

function RecentMiniCover({ item }: { item: HistoryItem }) {
  const sources = useMemo(() => coverSources(item, 'poster'), [item]);
  const sourceKey = sources.join('|');
  const [idx, setIdx] = useState(0);

  useEffect(() => {
    setIdx(0);
  }, [sourceKey]);

  const src = sources[idx];
  const pal = paletteForKey(item.jav_number || item.id || item.original_name);
  const bg = `radial-gradient(circle at 25% 20%, ${pal.a}, transparent 62%), linear-gradient(155deg, ${pal.b}, #0f172a)`;

  return (
    <OpticVeil mini className="rec-mini-box">
      <div className="rev-mini-fill" style={{ background: bg }}>
        {src ? (
          <img
            key={src}
            src={src}
            alt={item.jav_title || item.original_name || item.jav_number || `#${item.id}`}
            loading="lazy"
            decoding="async"
            referrerPolicy="no-referrer"
            className="prism-mini-img"
            onError={() => setIdx((n) => n + 1)}
          />
        ) : (
          <Clapperboard size={13} className="rev-mini-fallback" aria-hidden="true" />
        )}
      </div>
    </OpticVeil>
  );
}

interface CategoryBreakdownRow {
  key: string;
  label: string;
  count: number;
  bytes: number;
  dotColor: string;
  pct: number;
}

export function OverviewPage(props: OverviewPageProps) {
  const {
    status,
    panel,
    error,
    offlineTasks,
    onRefresh,
    onNewOffline,
    onNavigate,
    onPreview,
    onConfirmRun,
    onCancelRun,
    onOpenLibrary,
    onOpenReview,
    onOpenSetupWizard,
  } = props;

  const toast = useToast();
  const { getMeta } = useCategories();
  const { diagnostics, runCheck, loading: diagLoading, error: diagError } = useDiagnostics();

  const [refreshing, setRefreshing] = useState(false);
  const [engineBusy, setEngineBusy] = useState(false);
  const [ledgerOpen, setLedgerOpen] = useState(false);
  const [shortcutsOpen, setShortcutsOpen] = useState(false);
  const [shortcutIds, setShortcutIds] = useState<number[]>(loadShortcuts);

  const [heroItems, setHeroItems] = useState<HistoryItem[]>([]);
  const [reviewItems, setReviewItems] = useState<ReviewItem[]>([]);
  const [reviewFailed, setReviewFailed] = useState(false);
  const [clearingReviewId, setClearingReviewId] = useState<number | null>(null);
  const [approvingId, setApprovingId] = useState<number | null>(null);
  const [backfill, setBackfill] = useState<BackfillSummary | null>(null);
  const [librarySummary, setLibrarySummary] = useState<LibrarySummary | null>(null);

  // 拉取最新 7 条真实入库影片供封面轮播和最近入库记录使用
  useEffect(() => {
    if (!panel) return;
    let active = true;
    const controller = new AbortController();
    void api
      .queryHistory({ page: 1, page_size: 7, only_live: true }, controller.signal)
      .then((res) => {
        if (!active) return;
        const list = Array.isArray(res.items) ? res.items : [];
        if (list.length > 0) {
          setHeroItems(list.slice(0, 7));
        } else {
          setHeroItems((panel.recent ?? []).slice(0, 7));
        }
      })
      .catch(() => {
        if (active) {
          setHeroItems((panel.recent ?? []).slice(0, 7));
        }
      });
    return () => {
      active = false;
      controller.abort();
    };
  }, [panel]);

  // 拉取待确认队列（最多 4 条）
  useEffect(() => {
    if (!panel) return;
    let active = true;
    setReviewFailed(false);
    if (!panel.counts.pending) {
      setReviewItems([]);
      return;
    }
    void api
      .listReview('pending', 4)
      .then((res) => {
        if (active) setReviewItems(Array.isArray(res.items) ? res.items : []);
      })
      .catch(() => {
        if (active) setReviewFailed(true);
      });
    return () => {
      active = false;
    };
  }, [panel]);

  // 拉取缺失资产摘要
  useEffect(() => {
    if (!panel) return;
    let active = true;
    void api
      .getBackfillSummary()
      .then((sum) => {
        if (active) setBackfill(sum);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [panel]);

  // 拉取分类容量汇总供分类分布卡片使用
  useEffect(() => {
    if (!panel) return;
    let active = true;
    const controller = new AbortController();
    void api
      .getLibrarySummary(controller.signal)
      .then((sum) => {
        if (active) setLibrarySummary(sum);
      })
      .catch(() => {});
    return () => {
      active = false;
      controller.abort();
    };
  }, [panel]);

  const handleRefresh = useCallback(async () => {
    if (refreshing) return;
    setRefreshing(true);
    try {
      await onRefresh();
    } finally {
      setRefreshing(false);
    }
  }, [refreshing, onRefresh]);

  const runEngineAction = async (fn: () => Promise<void>) => {
    if (engineBusy) return;
    setEngineBusy(true);
    try {
      await fn();
    } finally {
      setEngineBusy(false);
    }
  };

  const handleQuickApprove = async (
    item: ReviewItem,
    e: ReactMouseEvent<HTMLButtonElement>,
  ) => {
    if (approvingId !== null) return;
    if (!item.plan_id || item.plan_id <= 0) {
      onOpenReview(item.id);
      return;
    }
    const clickX = e.clientX;
    const clickY = e.clientY;
    setApprovingId(item.id);
    try {
      await api.approveReview(item.id, false, item.plan_id);
      spawnSparkles(clickX, clickY);
      setClearingReviewId(item.id);
      toast.success('已批准入库');
      window.setTimeout(() => {
        setClearingReviewId(null);
        setReviewItems((prev) => prev.filter((r) => r.id !== item.id));
        void onRefresh();
      }, 260);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '批准入库失败，请进入审核页面处理');
    } finally {
      setApprovingId(null);
    }
  };

  const effectiveHeroItems = useMemo(
    () => (heroItems.length > 0 ? heroItems : (panel?.recent ?? []).slice(0, 7)),
    [heroItems, panel],
  );
  const recentRows = useMemo(() => effectiveHeroItems.slice(0, 6), [effectiveHeroItems]);

  const totalIngested = panel?.totals.total_ingested ?? 0;
  const totalVideos = panel ? (panel.total_videos ?? totalIngested) : 0;
  const rollingTotal = useRollingNumber(totalVideos);
  const count4k = panel?.count_4k ?? 0;
  const pct4k = totalVideos > 0 ? Math.round((count4k / totalVideos) * 100) : 0;

  const activeOffline = useMemo(
    () => (offlineTasks ?? []).filter(isOfflineTaskActive),
    [offlineTasks],
  );
  const activeOfflineBytes = useMemo(
    () => activeOffline.reduce((acc, t) => acc + (t.size > 0 ? t.size : 0), 0),
    [activeOffline],
  );

  const pendingCount = panel?.counts.pending ?? 0;
  const missingCore = backfill?.items_missing_core ?? 0;
  const missingPoster = backfill?.missing_by_kind?.['poster'] ?? 0;
  const missingNfo = backfill?.missing_by_kind?.['nfo'] ?? 0;
  const dupCount = panel?.counts.duplicates ?? 0;
  const deadlinkCount = panel?.counts.deadlinks ?? 0;
  const embyPendingCount = panel?.emby_enabled ? (panel.counts.emby ?? 0) : 0;
  const attentionTotal =
    activeOffline.length + pendingCount + missingCore + dupCount + deadlinkCount + embyPendingCount;

  // 分类分布条：优先使用 librarySummary.storage_ledger，加载中时平滑回退到 panel.categories
  const categoryBreakdown = useMemo<CategoryBreakdownRow[]>(() => {
    const ledger = librarySummary?.storage_ledger ?? [];
    const activeBuckets = ledger.filter((b) => b.count > 0 || b.total_bytes > 0);
    if (activeBuckets.length > 0) {
      const sorted = [...activeBuckets]
        .sort((a, b) => b.count - a.count || b.total_bytes - a.total_bytes)
        .slice(0, 4);
      const sumCount = sorted.reduce((acc, b) => acc + b.count, 0);
      const sumBytes = sorted.reduce((acc, b) => acc + b.total_bytes, 0);
      return sorted.map((bucket) => {
        const meta = getMeta(bucket.key);
        const ratio =
          sumBytes > 0
            ? (bucket.total_bytes / sumBytes) * 100
            : sumCount > 0
              ? (bucket.count / sumCount) * 100
              : 0;
        return {
          key: bucket.key,
          label: bucket.label || meta.name,
          count: bucket.count,
          bytes: bucket.total_bytes,
          dotColor: meta.colorMeta.dot,
          pct: Math.min(100, Math.max(bucket.count > 0 ? 6 : 0, Math.round(ratio))),
        };
      });
    }

    const cats = (panel?.categories ?? []).filter((c) => c.enabled).slice(0, 4);
    const byCat = panel?.totals.by_category ?? {};
    const fallbackCounts = cats.map((cat) => {
      const direct = byCat[cat.id];
      if (typeof direct === 'number') return direct;
      if (cat.id === 'jav') return panel?.totals.jav_ingested ?? 0;
      if (cat.id === 'cn') return panel?.totals.cn_ingested ?? 0;
      return 0;
    });
    const maxCount = Math.max(1, ...fallbackCounts);
    return cats.map((cat, idx) => {
      const cnt = fallbackCounts[idx] ?? 0;
      const meta = getMeta(cat.id);
      return {
        key: cat.id,
        label: cat.name || meta.name,
        count: cnt,
        bytes: 0,
        dotColor: meta.colorMeta.dot,
        pct: cnt > 0 ? Math.min(100, Math.max(8, Math.round((cnt / maxCount) * 100))) : 0,
      };
    });
  }, [librarySummary, panel, getMeta]);

  const storageName =
    panel?.backend === '115'
      ? '115'
      : panel?.backend === 'local'
        ? '本地'
        : 'CD2';

  const storageDotClass = !panel?.storage_configured
    ? 'is-idle'
    : diagnostics?.storage.ok === true
      ? 'is-ok'
      : diagnostics?.storage.ok === false
        ? 'is-bad'
        : 'is-idle';

  const embyDotClass = !panel?.emby_enabled
    ? 'is-idle'
    : diagnostics?.emby?.ok === true
      ? 'is-ok'
      : diagnostics?.emby?.ok === false
        ? 'is-bad'
        : 'is-idle';

  const strmDotClass =
    diagnostics?.strm?.enabled === false
      ? 'is-idle'
      : diagnostics?.strm?.ok === true
        ? 'is-ok'
        : diagnostics?.strm?.ok === false
          ? 'is-bad'
          : 'is-idle';

  const runPct =
    status?.running && status.total > 0
      ? Math.min(100, Math.round((100 * status.processed) / status.total))
      : 0;

  const scheduleSubtitle = useMemo(() => {
    if (totalVideos > totalIngested && totalIngested > 0) {
      return `${numberFmt.format(totalIngested)} 个合集/作品`;
    }
    if (status?.scheduler_enabled && status.next_run_at) {
      return `下次自动整理：${formatShortTime(status.next_run_at)}`;
    }
    if (status?.last_run_at) {
      return `上次整理：${formatShortTime(status.last_run_at)}`;
    }
    return status?.configured ? '自动整理已就绪' : '请先完成存储与目录配置';
  }, [totalVideos, totalIngested, status]);

  return (
    <div className="prism-overview prism-view-glide">
      {status?.last_error ? (
        <Callout
          role="alert"
          tone="danger"
          actions={
            <Button size="sm" onClick={() => onNavigate('ops', 'logs')}>
              查看日志
            </Button>
          }
        >
          {status.last_error}
        </Callout>
      ) : null}

      {error ? (
        <Callout
          tone="danger"
          role="alert"
          actions={
            <Button
              size="sm"
              disabled={refreshing}
              onClick={() => void handleRefresh()}
            >
              <RefreshCw size={14} className={refreshing ? 'kk-spin' : ''} />
              重试
            </Button>
          }
        >
          {panel ? '刷新失败，当前显示上次数据。' : '概览暂时不可用。'}
          {error}
        </Callout>
      ) : null}

      {!panel && !error ? (
        <div role="status" aria-label="正在读取概览">
          <Skeleton panel />
        </div>
      ) : null}

      {panel ? (
        <div className="overview-board">
          {/* ==================== ROW 1 ==================== */}
          <div className="overview-row">
            {/* Row 1 Left: 最近入库封面轮播 */}
            <PrismCoverflow
              items={effectiveHeroItems}
              status={status}
              panel={panel}
              refreshing={refreshing}
              onRefresh={() => void handleRefresh()}
              onConfirmRun={onConfirmRun}
              onCancelRun={onCancelRun}
              onNavigate={onNavigate}
              onNewOffline={onNewOffline}
              onOpenLibrary={onOpenLibrary}
              onOpenSetupWizard={onOpenSetupWizard}
            />

            {/* Row 1 Right: 媒体库与整理 */}
            <article
              className="crystal-lens overview-card overview-engine-card"
              data-testid="overview-kpi-grid"
              onPointerMove={handleLensPointerMove}
            >
              <div className="card-main">
                <div className="lens-head">
                  <span className="lens-title">
                    <Database size={15} />
                    媒体库与整理
                  </span>
                  <span
                    className={`prism-badge ${
                      status?.running
                        ? 'b-prism'
                        : status?.configured
                          ? 'b-ok'
                          : 'b-warn'
                    }`}
                  >
                    {status?.running
                      ? `运行中 ${status.processed}/${status.total || '—'}`
                      : status?.configured
                        ? '已就绪'
                        : '待配置'}
                  </span>
                </div>

                <div className="liquid-row">
                  <LiquidStorageOrb
                    totalBytes={panel.total_bytes}
                    onClick={() => setLedgerOpen(true)}
                  />
                  <div className="lens-odo-col">
                    <div className="lens-caption">已入库影片</div>
                    <button
                      type="button"
                      className="big-odo tnum"
                      data-testid="kpi-library"
                      onClick={() => onNavigate('library')}
                      title="进入媒体库"
                    >
                      {numberFmt.format(rollingTotal)}
                    </button>
                    <div className="lens-sub-note trunc" title={scheduleSubtitle}>
                      {scheduleSubtitle}
                    </div>
                    <div className="lens-chip-row">
                      <span className="prism-badge b-accent tnum">
                        4K {pct4k}% ({numberFmt.format(count4k)})
                      </span>
                      <button
                        type="button"
                        className="prism-badge lens-chip-btn"
                        data-testid="kpi-storage"
                        onClick={() => setLedgerOpen(true)}
                      >
                        容量台账 ›
                      </button>
                    </div>
                  </div>
                </div>

                <div className="health-pills" data-testid="overview-connectivity-matrix">
                  <button
                    type="button"
                    className="prism-badge health-pill"
                    onClick={() => void runCheck(false)}
                    title={diagnostics?.storage.message || `点击检测 ${storageName} 连接状态`}
                  >
                    <span className={`hp-dot ${storageDotClass}`} />
                    {storageName}
                    {diagnostics?.storage.latency_ms
                      ? ` ${diagnostics.storage.latency_ms}ms`
                      : ''}
                  </button>
                  <button
                    type="button"
                    className="prism-badge health-pill"
                    onClick={() =>
                      panel.emby_enabled
                        ? void runCheck(false)
                        : onNavigate('settings', 'notify')
                    }
                    title={
                      panel.emby_enabled
                        ? diagnostics?.emby?.message || '点击检测 Emby 连接状态'
                        : 'Emby 未启用，点击前往配置'
                    }
                  >
                    <span className={`hp-dot ${embyDotClass}`} />
                    Emby
                    {!panel.emby_enabled ? ' 未启用' : ''}
                  </button>
                  <button
                    type="button"
                    className="prism-badge health-pill"
                    onClick={() => onNavigate('strm')}
                    title={diagnostics?.strm?.message || '前往 STRM 同步中心'}
                  >
                    <span className={`hp-dot ${strmDotClass}`} />
                    STRM
                  </button>
                  <button
                    type="button"
                    className="prism-badge health-pill health-check-btn"
                    data-testid="overview-diagnose-btn"
                    disabled={diagLoading}
                    onClick={() => void runCheck(false)}
                    title="检测存储、Emby 与 STRM 服务连接状态"
                    aria-label="检查服务连接"
                  >
                    <HeartPulse size={12} className={diagLoading ? 'kk-spin' : ''} />
                    {diagLoading ? '检测中' : '体检'}
                  </button>
                </div>

                {diagError ? (
                  <p className="lens-inline-error" role="alert">
                    {diagError}
                  </p>
                ) : null}

                {status?.running ? (
                  <div className="lens-run-progress" role="status">
                    <div className="lens-run-progress-head">
                      <strong className="trunc">{phaseLabel(status.phase)}</strong>
                      <span className="mono tnum">{runPct}%</span>
                    </div>
                    <div className="prism-prog-bar">
                      <i style={{ width: `${runPct}%` }} />
                    </div>
                  </div>
                ) : null}
              </div>

              <div
                className={`lens-dual-actions${
                  !status?.running && !status?.configured && onOpenSetupWizard
                    ? ' is-triple'
                    : ''
                }`}
                data-testid="overview-engine-bar"
              >
                {status?.running ? (
                  <>
                    <button
                      type="button"
                      className="p-btn is-sm is-prism"
                      onClick={() => onNavigate('organize', 'run')}
                    >
                      查看进度
                    </button>
                    <button
                      type="button"
                      className="p-btn is-sm is-danger"
                      data-testid="overview-cancel-run"
                      disabled={engineBusy}
                      onClick={() => void runEngineAction(onCancelRun)}
                    >
                      <Square size={13} />
                      停止
                    </button>
                  </>
                ) : status?.configured ? (
                  <>
                    <button
                      type="button"
                      className="p-btn is-sm is-prism"
                      data-testid="overview-live-run"
                      disabled={engineBusy}
                      onClick={onConfirmRun}
                    >
                      <Zap size={14} />
                      开始整理
                    </button>
                    <button
                      type="button"
                      className="p-btn is-sm"
                      data-testid="overview-dry-run"
                      disabled={engineBusy}
                      onClick={() => void runEngineAction(onPreview)}
                    >
                      <ScanEye size={14} />
                      预览整理
                    </button>
                  </>
                ) : (
                  <>
                    {onOpenSetupWizard ? (
                      <button
                        type="button"
                        className="p-btn is-sm is-prism"
                        data-testid="overview-open-setup-wizard"
                        onClick={onOpenSetupWizard}
                      >
                        <Sparkles size={14} />
                        首次配置引导
                      </button>
                    ) : null}
                    {panel.storage_configured ? (
                      <button
                        type="button"
                        className={`p-btn is-sm${onOpenSetupWizard ? '' : ' is-prism'}`}
                        data-testid="overview-goto-auto-organize"
                        onClick={() => onNavigate('organize', 'routes')}
                      >
                        <FolderOpen size={14} />
                        设置目录
                      </button>
                    ) : (
                      <button
                        type="button"
                        className={`p-btn is-sm${onOpenSetupWizard ? '' : ' is-prism'}`}
                        onClick={() => onNavigate('settings', 'storage')}
                      >
                        <Cloud size={14} />
                        连接云盘
                      </button>
                    )}
                    <button
                      type="button"
                      className="p-btn is-sm"
                      onClick={() => onNavigate('organize', 'inbox')}
                    >
                      <Inbox size={14} />
                      手动整理
                    </button>
                  </>
                )}
              </div>
            </article>
          </div>

          {/* ==================== ROW 2 ==================== */}
          <div className="overview-row">
            {/* Row 2 Left: 入库趋势（默认直接展示） */}
            <article
              className="crystal-lens overview-card"
              onPointerMove={handleLensPointerMove}
            >
              <IngestTrend days={panel.daily_14d} />
            </article>

            {/* Row 2 Right: 分类分布与常用入口 */}
            <article
              className="crystal-lens overview-card overview-cat-card"
              onPointerMove={handleLensPointerMove}
            >
              <div className="lens-head">
                <span className="lens-title">
                  <LayoutGrid size={15} />
                  分类分布与常用入口
                </span>
                <button
                  type="button"
                  className="overview-subtle-btn"
                  onClick={() => setShortcutsOpen(true)}
                  title="自定义常用入口"
                >
                  <Pencil size={12} />
                  自定义
                </button>
              </div>

              <div className="cat-breakdown" aria-label="媒体库分类分布">
                {categoryBreakdown.length > 0 ? (
                  categoryBreakdown.map((row) => (
                    <button
                      key={row.key}
                      type="button"
                      className="cat-bar-row"
                      onClick={() => onNavigate('library')}
                      title={`前往媒体库查看 ${row.label}`}
                    >
                      <div className="cat-bar-top">
                        <span className="cat-bar-label trunc">
                          <i
                            className="cat-dot"
                            style={{ background: row.dotColor }}
                            aria-hidden="true"
                          />
                          {row.label}
                        </span>
                        <span className="cat-bar-nums mono tnum">
                          {numberFmt.format(row.count)} 部
                          {row.bytes > 0 ? ` · ${formatBytes(row.bytes)}` : ''}
                        </span>
                      </div>
                      <div className="cat-bar-track">
                        <i
                          style={{
                            width: `${row.pct}%`,
                            background: row.dotColor,
                          }}
                        />
                      </div>
                    </button>
                  ))
                ) : (
                  <div className="cat-empty-inline">
                    <span>暂无分类统计数据</span>
                    <button
                      type="button"
                      className="overview-link-btn"
                      onClick={() => setLedgerOpen(true)}
                    >
                      查看容量台账 ›
                    </button>
                  </div>
                )}
              </div>

              <div className="shortcut-grid-inline" aria-label="常用功能快捷入口">
                {shortcutIds.map((id) => {
                  const entry = shortcuts[id];
                  if (!entry) return null;
                  const { name, icon: Icon, page, tab } = entry;
                  return (
                    <button
                      key={id}
                      type="button"
                      className="shortcut-tile"
                      data-testid={
                        page === 'organize' && tab === 'inbox'
                          ? 'overview-goto-manual-inbox'
                          : undefined
                      }
                      onClick={() => {
                        if (page === 'new') onNewOffline();
                        else onNavigate(page, tab);
                      }}
                    >
                      <span className={`shortcut-tile-icon tint-${id % 6}`}>
                        <Icon size={15} />
                      </span>
                      <span className="shortcut-tile-label trunc">{name}</span>
                    </button>
                  );
                })}
              </div>
            </article>
          </div>

          {/* ==================== ROW 3 ==================== */}
          <div className="overview-row">
            {/* Row 3 Left: 最近入库记录 */}
            <article
              className="crystal-lens overview-card"
              onPointerMove={handleLensPointerMove}
            >
              <div className="lens-head">
                <div className="card-head-left">
                  <span className="lens-title">
                    <Clock size={15} />
                    最近入库记录
                  </span>
                  {recentRows.length > 0 ? (
                    <span className="prism-badge tnum">近 {recentRows.length} 条</span>
                  ) : null}
                </div>
                <button
                  type="button"
                  className="overview-link-btn"
                  onClick={() => onNavigate('library', 'history')}
                >
                  全部记录 ›
                </button>
              </div>

              {recentRows.length > 0 ? (
                <div className="recent-list" role="list">
                  {recentRows.map((item) => {
                    const cat = getMeta(item.media_type);
                    const code = (item.jav_number || item.media_type || `#${item.id}`)
                      .trim()
                      .toUpperCase();
                    const title = (
                      item.jav_title ||
                      item.original_name ||
                      item.jav_number ||
                      `#${item.id}`
                    ).trim();
                    return (
                      <button
                        key={item.id}
                        type="button"
                        role="listitem"
                        className="recent-row"
                        onClick={() => onOpenLibrary({ focusId: item.id })}
                        title={title}
                      >
                        <RecentMiniCover item={item} />
                        <span className="recent-code mono trunc">{code}</span>
                        <span className="recent-title trunc">{title}</span>
                        <span
                          className="prism-badge cat-pill recent-cat"
                          style={{
                            background: cat.colorMeta.bg,
                            color: cat.colorMeta.text,
                            borderColor: cat.colorMeta.border,
                          }}
                        >
                          {cat.name}
                        </span>
                        <span className="recent-size mono tnum">
                          {item.file_size && item.file_size > 0
                            ? formatBytes(item.file_size)
                            : '—'}
                        </span>
                        <span className="recent-time mono tnum">
                          {formatShortTime(item.ts)}
                        </span>
                      </button>
                    );
                  })}
                </div>
              ) : (
                <div className="recent-empty-inline">
                  <span>暂无入库记录，开始整理或手动整理后将显示在这里。</span>
                  <button
                    type="button"
                    className="p-btn is-xs"
                    onClick={() => onNavigate('organize', 'inbox')}
                  >
                    <Inbox size={13} />
                    手动整理
                  </button>
                </div>
              )}
            </article>

            {/* Row 3 Right: 任务与维护状态 */}
            <article
              className="crystal-lens overview-card overview-status-card"
              data-testid="overview-offline-panel"
              onPointerMove={handleLensPointerMove}
            >
              <div className="lens-head">
                <span className="lens-title">
                  <Activity size={15} />
                  任务与维护状态
                </span>
                <span className={`prism-badge tnum ${attentionTotal > 0 ? 'b-warn' : 'b-ok'}`}>
                  {attentionTotal > 0 ? `待关注 ${numberFmt.format(attentionTotal)}` : '运行正常'}
                </span>
              </div>

              <div className="status-stack">
                {/* 1. 离线下载区 */}
                <section className="status-section" aria-label="离线下载">
                  <div className="status-sec-head">
                    <div className="status-sec-title">
                      <Download size={13} />
                      <span>离线下载</span>
                      <button
                        type="button"
                        className={`prism-badge tnum lens-chip-btn ${
                          activeOffline.length > 0 ? 'b-accent' : ''
                        }`}
                        data-testid="kpi-offline"
                        onClick={() => onNavigate('offline')}
                      >
                        {offlineTasks === undefined || offlineTasks === null
                          ? '读取中'
                          : activeOffline.length > 0
                            ? `${activeOffline.length} 进行中`
                            : '0 进行中'}
                      </button>
                    </div>
                    <div className="status-sec-actions">
                      <button
                        type="button"
                        className="prism-badge b-accent lens-chip-btn"
                        onClick={onNewOffline}
                      >
                        <Plus size={11} />
                        新建离线
                      </button>
                      <button
                        type="button"
                        className="overview-link-btn"
                        onClick={() => onNavigate('offline')}
                      >
                        队列 ›
                      </button>
                    </div>
                  </div>

                  {activeOffline.length > 0 ? (
                    <div className="offline-mini-list">
                      {activeOffline.slice(0, 3).map((task) => {
                        const pct = taskProgressPct(task);
                        return (
                          <button
                            key={task.info_hash || task.url || task.name}
                            type="button"
                            className="off-mini-row"
                            onClick={() => onNavigate('offline')}
                          >
                            <div className="off-mini-head">
                              <span className="mono trunc">
                                {task.name || task.info_hash || '离线任务'}
                              </span>
                              <span className="mono tnum off-mini-pct">
                                {pct}%
                                {task.size > 0 ? ` · ${formatBytes(task.size)}` : ''}
                              </span>
                            </div>
                            <div className="prism-prog-bar is-thin">
                              <i style={{ width: `${pct}%` }} />
                            </div>
                          </button>
                        );
                      })}
                      {activeOfflineBytes > 0 ? (
                        <div className="status-sub-meta mono tnum">
                          活跃任务总计 {formatBytes(activeOfflineBytes)}
                        </div>
                      ) : null}
                    </div>
                  ) : (
                    <div className="status-inline-pill">
                      <span className="trunc">
                        {offlineTasks === undefined
                          ? '正在读取离线下载队列…'
                          : `暂无进行中的下载任务 · 历史记录 ${numberFmt.format(offlineTasks?.length ?? 0)} 条`}
                      </span>
                    </div>
                  )}
                </section>

                {/* 2. 待确认区 */}
                <section
                  className="status-section"
                  data-testid="overview-review-panel"
                  aria-label="待确认"
                >
                  <div className="status-sec-head">
                    <div className="status-sec-title">
                      <CheckCircle2 size={13} />
                      <span>待确认</span>
                      <button
                        type="button"
                        className={`prism-badge tnum lens-chip-btn ${
                          pendingCount > 0 ? 'b-warn' : ''
                        }`}
                        data-testid="kpi-pending"
                        onClick={() => onNavigate('review')}
                      >
                        {numberFmt.format(pendingCount)}
                      </button>
                    </div>
                    <button
                      type="button"
                      className="overview-link-btn"
                      onClick={() => onNavigate('review')}
                    >
                      进入审核 ›
                    </button>
                  </div>

                  {reviewItems.length > 0 ? (
                    <div className="review-mini-list">
                      {reviewItems.slice(0, 2).map((item) => {
                        const norm = normalizeReviewItem(item);
                        const title =
                          norm.movie?.title || item.manual_title || item.source_name;
                        return (
                          <div
                            key={item.id}
                            className={`review-mini-row${
                              clearingReviewId === item.id ? ' is-cleared' : ''
                            }`}
                          >
                            <ReviewMiniCover item={item} />
                            <div className="review-mini-meta">
                              <div className="review-mini-top">
                                <span className="prism-badge b-warn mono">
                                  {norm.effectiveNumber || '待识别'}
                                </span>
                                <strong className="trunc" title={title}>
                                  {title}
                                </strong>
                              </div>
                              <div className="review-mini-reason trunc" title={item.reason}>
                                {item.reason || '等待人工核验确认入库'}
                              </div>
                            </div>
                            <div className="review-mini-actions">
                              <button
                                type="button"
                                className="p-btn is-xs is-ok"
                                disabled={approvingId === item.id}
                                onClick={(e) => void handleQuickApprove(item, e)}
                              >
                                <Check size={12} />
                                {approvingId === item.id ? '处理中' : '批准'}
                              </button>
                              <button
                                type="button"
                                className="p-btn is-xs"
                                onClick={() => onOpenReview(item.id)}
                              >
                                查看
                              </button>
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  ) : reviewFailed ? (
                    <div className="status-inline-pill is-warn">
                      <span>待确认队列读取失败</span>
                      <button
                        type="button"
                        className="overview-link-btn"
                        onClick={() => onNavigate('review')}
                      >
                        前往处理 ›
                      </button>
                    </div>
                  ) : pendingCount > 0 ? (
                    <div className="status-inline-pill">
                      <span>正在读取待确认队列…</span>
                    </div>
                  ) : (
                    <div className="status-inline-pill is-ok">
                      <CheckCircle2 size={14} />
                      <span>全部已处理，暂无待确认项</span>
                    </div>
                  )}
                </section>

                {/* 3. 资产维护速览 */}
                <section className="status-section" aria-label="资产维护速览">
                  <div className="status-sec-head">
                    <div className="status-sec-title">
                      <ShieldCheck size={13} />
                      <span>资产维护速览</span>
                    </div>
                    <button
                      type="button"
                      className="overview-link-btn"
                      onClick={() => onNavigate('maintenance', 'backfill')}
                    >
                      前往维护 ›
                    </button>
                  </div>

                  <div className="maint-grid-2x2">
                    <button
                      type="button"
                      className="maint-cell"
                      onClick={() => onNavigate('maintenance', 'backfill')}
                      title={`缺海报 ${numberFmt.format(missingPoster)} · 缺 NFO ${numberFmt.format(missingNfo)}`}
                    >
                      <span className="maint-cell-label">缺封面/元数据</span>
                      <strong className={`tnum${missingCore > 0 ? ' is-warn' : ''}`}>
                        {numberFmt.format(missingCore)}
                      </strong>
                    </button>

                    <button
                      type="button"
                      className="maint-cell"
                      onClick={() => onNavigate('maintenance', 'cleanup')}
                    >
                      <span className="maint-cell-label">重复文件</span>
                      <strong className={`tnum${dupCount > 0 ? ' is-warn' : ''}`}>
                        {numberFmt.format(dupCount)}
                      </strong>
                    </button>

                    <button
                      type="button"
                      className="maint-cell"
                      onClick={() => onNavigate('maintenance', 'cleanup:deadlinks')}
                    >
                      <span className="maint-cell-label">失效链接</span>
                      <strong className={`tnum${deadlinkCount > 0 ? ' is-warn' : ''}`}>
                        {numberFmt.format(deadlinkCount)}
                      </strong>
                    </button>

                    <button
                      type="button"
                      className="maint-cell"
                      onClick={() =>
                        panel.emby_enabled
                          ? onNavigate('maintenance', 'emby')
                          : onNavigate('settings', 'notify')
                      }
                    >
                      <span className="maint-cell-label">待同步 Emby</span>
                      {panel.emby_enabled ? (
                        <strong className={`tnum${embyPendingCount > 0 ? ' is-accent' : ''}`}>
                          {numberFmt.format(embyPendingCount)}
                        </strong>
                      ) : (
                        <span className="maint-cell-muted">未启用</span>
                      )}
                    </button>
                  </div>
                </section>
              </div>
            </article>
          </div>

          {ledgerOpen ? <CapacityDialog close={() => setLedgerOpen(false)} /> : null}
          {shortcutsOpen ? (
            <ShortcutsModal
              chosen={shortcutIds}
              onSave={setShortcutIds}
              onClose={() => setShortcutsOpen(false)}
            />
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
