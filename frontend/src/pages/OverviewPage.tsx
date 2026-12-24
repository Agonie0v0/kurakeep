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
  Cloud,
  Download,
  FlaskConical,
  FolderOpen,
  HardDrive,
  HeartPulse,
  Inbox,
  Pencil,
  Plus,
  RefreshCw,
  ScanEye,
  ShieldCheck,
  Sparkles,
  Square,
  Subtitles,
  Tags,
  Timer,
  Workflow,
  Zap,
  type LucideIcon,
} from 'lucide-react';
import { Button, Callout, Modal, ProgressBar, Skeleton } from '../components/ui';
import { SECTION_META } from '../components/Navigation';
import { OpticVeil } from '../components/OpticVeil';
import { useToast } from '../components/Toast';
import { api, resolveScrapeImageUrl } from '../lib/api';
import { useDiagnostics } from '../lib/diagnostics';
import {
  formatBytes,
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

// Browser preferences use array indices (0..15 preserved). Append new entries without reordering.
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
    /* Use the default order if storage is unavailable. */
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
  onClose,
  onNavigate,
  onNewOffline,
}: {
  onClose: () => void;
  onNavigate: OverviewPageProps['onNavigate'];
  onNewOffline: OverviewPageProps['onNewOffline'];
}) {
  const [chosen, setChosen] = useState<number[]>(loadShortcuts);
  const [draft, setDraft] = useState<number[] | null>(null);
  const toast = useToast();

  const save = () => {
    if (!draft || draft.length !== 6) return;
    try {
      localStorage.setItem(shortcutKey, JSON.stringify(draft));
    } catch {
      toast.warning('浏览器存储不可用，快捷操作仅本次生效');
    }
    setChosen(draft);
    setDraft(null);
  };

  if (draft) {
    return (
      <Modal
        title={`编辑快捷入口（${draft.length}/6）`}
        onClose={() => setDraft(null)}
        footer={
          <>
            <Button onClick={() => setDraft(null)}>返回</Button>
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

  return (
    <Modal
      title="快捷入口"
      onClose={onClose}
      footer={
        <>
          <Button onClick={() => setDraft(chosen)}>
            <Pencil size={14} />
            自定义 6 项
          </Button>
          <Button variant="primary" onClick={onClose}>
            完成
          </Button>
        </>
      }
    >
      <div className="tool-grid">
        {chosen.map((id) => {
          const entry = shortcuts[id];
          if (!entry) return null;
          const { name, icon: Icon, page, tab } = entry;
          return (
            <button
              key={id}
              type="button"
              data-testid={
                page === 'organize' && tab === 'inbox'
                  ? 'overview-goto-manual-inbox'
                  : undefined
              }
              onClick={() => {
                onClose();
                if (page === 'new') onNewOffline();
                else onNavigate(page, tab);
              }}
            >
              <span className={`tool-icon tint-${id % 6}`}>
                <Icon />
              </span>
              {name}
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
          <Clapperboard size={16} className="rev-mini-fallback" aria-hidden="true" />
        )}
      </div>
    </OpticVeil>
  );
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
  const { diagnostics, runCheck, loading: diagLoading, error: diagError } = useDiagnostics();

  const [refreshing, setRefreshing] = useState(false);
  const [engineBusy, setEngineBusy] = useState(false);
  const [ledgerOpen, setLedgerOpen] = useState(false);
  const [shortcutsOpen, setShortcutsOpen] = useState(false);

  const [lens2Tab, setLens2Tab] = useState<'offline' | 'wave'>('offline');
  const [lens3Tab, setLens3Tab] = useState<'review' | 'maint'>('review');

  const [heroItems, setHeroItems] = useState<HistoryItem[]>([]);
  const [reviewItems, setReviewItems] = useState<ReviewItem[]>([]);
  const [reviewFailed, setReviewFailed] = useState(false);
  const [clearingReviewId, setClearingReviewId] = useState<number | null>(null);
  const [approvingId, setApprovingId] = useState<number | null>(null);
  const [backfill, setBackfill] = useState<BackfillSummary | null>(null);

  // 拉取最新 7 条真实入库影片供 3D 光学剧场使用（若无则返回 panel.recent）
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

  // 拉取待审队列（最多 4 条，驱动物理层叠玻璃卡片）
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

  // 拉取缺失资产摘要（驱动维护快办计数）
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
      }, 280);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '批准入库失败，请前往审片室处理');
    } finally {
      setApprovingId(null);
    }
  };

  const effectiveHeroItems = heroItems.length > 0 ? heroItems : (panel?.recent ?? []).slice(0, 7);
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
  const topReview = reviewItems[0];
  const nextReview = reviewItems[1];
  const topReviewNorm = useMemo(
    () => (topReview ? normalizeReviewItem(topReview) : null),
    [topReview],
  );
  const nextReviewNorm = useMemo(
    () => (nextReview ? normalizeReviewItem(nextReview) : null),
    [nextReview],
  );

  const missingCore = backfill?.items_missing_core ?? 0;
  const missingSub = backfill?.missing_by_kind?.['subtitle'] ?? 0;
  const missingPoster = backfill?.missing_by_kind?.['poster'] ?? 0;
  const missingNfo = backfill?.missing_by_kind?.['nfo'] ?? 0;
  const dupCount = panel?.counts.duplicates ?? 0;
  const deadlinkCount = panel?.counts.deadlinks ?? 0;
  const maintTotal = missingCore + dupCount + deadlinkCount;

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
          {panel ? '刷新失败，显示上次数据。' : '概览暂时不可用。'}
          {error}
        </Callout>
      ) : null}

      {!panel && !error ? (
        <div role="status" aria-label="正在读取概览">
          <Skeleton panel />
        </div>
      ) : null}

      {panel ? (
        <>
          {/* UPPER HERO: 7-Card 3D Curved Cinema Coverflow + Floating Capsule Hero Ribbon */}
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

          {/* LOWER STAGE: Three Baseline-Aligned Crystal Lenses (No Scraper Sources widget) */}
          <section className="lens-trio" data-testid="overview-kpi-grid" aria-label="核心工作台透镜">
            {/* LENS 1: 液态资产与引擎 */}
            <article
              className="crystal-lens overview-lens"
              onPointerMove={handleLensPointerMove}
            >
              <div className="lens-body">
                <div className="lens-head">
                  <span className="lens-title">
                    <Sparkles size={15} />
                    液态资产与引擎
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
                        ? '引擎就绪'
                        : '待配置'}
                  </span>
                </div>

                <div className="liquid-row">
                  <LiquidStorageOrb
                    totalBytes={panel.total_bytes}
                    onClick={() => setLedgerOpen(true)}
                  />
                  <div className="lens-odo-col">
                    <div className="lens-caption">馆藏总计（实时联动）</div>
                    <button
                      type="button"
                      className="big-odo tnum"
                      data-testid="kpi-library"
                      onClick={() => onNavigate('library')}
                      title="进入全息媒体库"
                    >
                      {numberFmt.format(rollingTotal)}
                    </button>
                    {totalVideos > totalIngested && totalIngested > 0 ? (
                      <div className="lens-sub-note trunc">
                        {numberFmt.format(totalIngested)} 个合集/作品
                      </div>
                    ) : null}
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
                    title={diagnostics?.storage.message || `点击检测 ${storageName} 连通性`}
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
                        ? diagnostics?.emby?.message || '点击检测 Emby 连通性'
                        : 'Emby 未启用，点击前往配置'
                    }
                  >
                    <span className={`hp-dot ${embyDotClass}`} />
                    Emby
                    {!panel.emby_enabled ? ' 未启' : ''}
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
                    title="检测 115/CD2、Emby 与 STRM 健康状态"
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

              <div className="lens-dual-actions">
                {status?.running ? (
                  <>
                    <button
                      type="button"
                      className="p-btn is-sm"
                      onClick={() => onNavigate('organize', 'run')}
                    >
                      流水线监控
                    </button>
                    <button
                      type="button"
                      className="p-btn is-sm is-danger"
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
                      disabled={engineBusy}
                      onClick={onConfirmRun}
                    >
                      <Zap size={14} />
                      点火整理
                    </button>
                    <button
                      type="button"
                      className="p-btn is-sm"
                      data-testid="overview-dry-run"
                      disabled={engineBusy}
                      onClick={() => void runEngineAction(onPreview)}
                    >
                      <ScanEye size={14} />
                      干跑预览
                    </button>
                  </>
                ) : (
                  <>
                    {panel.storage_configured ? (
                      <button
                        type="button"
                        className="p-btn is-sm is-prism"
                        onClick={() => onNavigate('organize', 'routes')}
                      >
                        <FolderOpen size={14} />
                        设置目录
                      </button>
                    ) : (
                      <button
                        type="button"
                        className="p-btn is-sm is-prism"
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

            {/* LENS 2: 离线实时流与光波 */}
            <article
              className="crystal-lens overview-lens"
              data-testid="overview-offline-panel"
              onPointerMove={handleLensPointerMove}
            >
              <div className="lens-body">
                <div className="lens-head">
                  <span className="lens-title">
                    <Download size={15} />
                    离线实时流与光波
                  </span>
                  <div className="lens-seg-mini" role="tablist" aria-label="离线与光波切换">
                    <button
                      type="button"
                      role="tab"
                      aria-selected={lens2Tab === 'offline'}
                      className={lens2Tab === 'offline' ? 'is-active' : ''}
                      onClick={() => setLens2Tab('offline')}
                    >
                      离线 {activeOffline.length}
                    </button>
                    <button
                      type="button"
                      role="tab"
                      aria-selected={lens2Tab === 'wave'}
                      className={lens2Tab === 'wave' ? 'is-active' : ''}
                      onClick={() => setLens2Tab('wave')}
                    >
                      光波
                    </button>
                  </div>
                </div>

                {lens2Tab === 'offline' ? (
                  <>
                    <div className="offline-summary-bar">
                      <button
                        type="button"
                        className="offline-spark-stat"
                        data-testid="kpi-offline"
                        onClick={() => onNavigate('offline')}
                      >
                        <svg
                          className="speed-spark"
                          viewBox="0 0 46 18"
                          aria-hidden="true"
                        >
                          <path
                            d="M1 14 Q9 12 15 9 T29 8 T40 3 L45 5"
                            fill="none"
                            stroke="var(--dyn-b)"
                            strokeWidth="2"
                            strokeLinecap="round"
                          />
                        </svg>
                        <strong className="mono tnum">
                          {offlineTasks === undefined || offlineTasks === null
                            ? '读取中…'
                            : activeOffline.length > 0
                              ? `${activeOffline.length} 项进行中${activeOfflineBytes > 0 ? ` · ${formatBytes(activeOfflineBytes)}` : ''}`
                              : '离线通道空闲'}
                        </strong>
                      </button>
                      <button
                        type="button"
                        className="prism-badge b-accent lens-chip-btn"
                        onClick={onNewOffline}
                      >
                        <Plus size={12} />
                        新建离线
                      </button>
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
                      </div>
                    ) : (
                      <div className="lens-empty-state">
                        <span>暂无活跃离线任务</span>
                        <button
                          type="button"
                          className="p-btn is-sm"
                          onClick={onNewOffline}
                        >
                          <Plus size={14} />
                          提交磁力 / 种子
                        </button>
                      </div>
                    )}
                  </>
                ) : (
                  <IngestTrend days={panel.daily_14d} compact />
                )}
              </div>

              {lens2Tab === 'offline' ? (
                <div className="lens-foot">
                  <span className="trunc">
                    {offlineTasks?.length
                      ? `队列记录共 ${numberFmt.format(offlineTasks.length)} 项`
                      : '支持 Magnet / ED2K / Torrent'}
                  </span>
                  <button
                    type="button"
                    className="prism-badge lens-chip-btn"
                    onClick={() => onNavigate('offline')}
                  >
                    队列管理 ›
                  </button>
                </div>
              ) : null}
            </article>

            {/* LENS 3: 决策与维护快办 */}
            <article
              className="crystal-lens overview-lens"
              data-testid="overview-review-panel"
              onPointerMove={handleLensPointerMove}
            >
              <div className="lens-body">
                <div className="lens-head">
                  <span className="lens-title">
                    <Activity size={15} />
                    决策与维护快办
                  </span>
                  <div className="lens-seg-mini" role="tablist" aria-label="待审与维护切换">
                    <button
                      type="button"
                      role="tab"
                      aria-selected={lens3Tab === 'review'}
                      className={lens3Tab === 'review' ? 'is-active' : ''}
                      onClick={() => setLens3Tab('review')}
                    >
                      待审 {pendingCount}
                    </button>
                    <button
                      type="button"
                      role="tab"
                      aria-selected={lens3Tab === 'maint'}
                      className={lens3Tab === 'maint' ? 'is-active' : ''}
                      onClick={() => setLens3Tab('maint')}
                    >
                      维护 {maintTotal}
                    </button>
                  </div>
                </div>

                {lens3Tab === 'review' ? (
                  topReview && topReviewNorm ? (
                    <div className="stack-wrap">
                      <div
                        className={`decision-card${
                          clearingReviewId === topReview.id ? ' is-cleared' : ''
                        }`}
                      >
                        <div className="decision-top">
                          <ReviewMiniCover item={topReview} />
                          <div className="decision-meta">
                            <div className="decision-badges">
                              <span className="prism-badge b-warn mono">
                                {topReviewNorm.effectiveNumber || '待识别'}
                              </span>
                              {topReviewNorm.effectiveType ? (
                                <span className="prism-badge mono">
                                  {topReviewNorm.effectiveType.toUpperCase()}
                                </span>
                              ) : null}
                            </div>
                            <div
                              className="decision-title trunc"
                              title={
                                topReviewNorm.movie?.title ||
                                topReview.manual_title ||
                                topReview.source_name
                              }
                            >
                              {topReviewNorm.movie?.title ||
                                topReview.manual_title ||
                                topReview.source_name}
                            </div>
                            <div className="decision-reason trunc" title={topReview.reason}>
                              {topReview.reason || '等待人工核验确认入库'}
                            </div>
                          </div>
                        </div>

                        <div className="decision-actions">
                          <button
                            type="button"
                            className="p-btn is-sm is-ok"
                            disabled={approvingId === topReview.id}
                            onClick={(e) => void handleQuickApprove(topReview, e)}
                          >
                            <Check size={14} />
                            {approvingId === topReview.id
                              ? '入库中…'
                              : topReview.plan_id > 0
                                ? '批准入库'
                                : '核验入库'}
                          </button>
                          <button
                            type="button"
                            className="p-btn is-sm"
                            onClick={() => onOpenReview(topReview.id)}
                          >
                            审片室
                          </button>
                        </div>
                      </div>
                      {reviewItems.length > 1 || pendingCount > 1 ? (
                        <div className="stack-slip-1" aria-hidden="true" />
                      ) : null}
                      {reviewItems.length > 2 || pendingCount > 2 ? (
                        <div className="stack-slip-2" aria-hidden="true" />
                      ) : null}
                    </div>
                  ) : reviewFailed ? (
                    <div className="lens-empty-state">
                      <span>待审队列读取失败</span>
                      <button
                        type="button"
                        className="p-btn is-sm"
                        onClick={() => onNavigate('review')}
                      >
                        前往审片室
                      </button>
                    </div>
                  ) : pendingCount > 0 ? (
                    <div className="lens-empty-state">
                      <span>正在读取待审队列…</span>
                    </div>
                  ) : (
                    <div className="lens-empty-state is-ok">
                      <CheckCircle2 size={22} />
                      <strong>全部待审已清空</strong>
                      <button
                        type="button"
                        className="p-btn is-sm"
                        onClick={() => setLens3Tab('maint')}
                      >
                        查看维护巡检 ›
                      </button>
                    </div>
                  )
                ) : (
                  <>
                    <div className="maint-grid">
                      <button
                        type="button"
                        className="maint-tile"
                        onClick={() => onNavigate('maintenance', 'backfill')}
                      >
                        <strong className="tnum">{numberFmt.format(missingCore)}</strong>
                        <span>缺核心</span>
                      </button>
                      <button
                        type="button"
                        className="maint-tile"
                        onClick={() => onNavigate('maintenance', 'cleanup')}
                      >
                        <strong className="tnum">{numberFmt.format(dupCount)}</strong>
                        <span>重复</span>
                      </button>
                      <button
                        type="button"
                        className="maint-tile"
                        onClick={() => onNavigate('maintenance', 'cleanup:deadlinks')}
                      >
                        <strong className={`tnum${deadlinkCount > 0 ? ' is-warn' : ''}`}>
                          {numberFmt.format(deadlinkCount)}
                        </strong>
                        <span>死链</span>
                      </button>
                    </div>

                    <div className="maint-quick-row">
                      <button
                        type="button"
                        className="p-btn is-sm"
                        onClick={() => onNavigate('subtitles')}
                      >
                        <Subtitles size={14} />
                        字幕{missingSub > 0 ? ` (${numberFmt.format(missingSub)})` : '中心'}
                      </button>
                      <button
                        type="button"
                        className="p-btn is-sm is-prism"
                        onClick={() => setShortcutsOpen(true)}
                      >
                        <Sparkles size={14} />
                        快捷入口
                      </button>
                    </div>
                  </>
                )}
              </div>

              <div className="lens-foot">
                {lens3Tab === 'review' ? (
                  <>
                    <span className="trunc">
                      {nextReview && nextReviewNorm
                        ? `下一项：${nextReviewNorm.effectiveNumber || nextReview.source_name}`
                        : pendingCount > 1
                          ? `还有 ${pendingCount - 1} 项待审`
                          : '队列已清空'}
                    </span>
                    <button
                      type="button"
                      className="prism-badge lens-chip-btn mono"
                      data-testid="kpi-pending"
                      onClick={() => onNavigate('review')}
                    >
                      {numberFmt.format(pendingCount)} 待办 ›
                    </button>
                  </>
                ) : (
                  <>
                    <span className="trunc">
                      缺海报 {numberFmt.format(missingPoster)} · 缺 NFO{' '}
                      {numberFmt.format(missingNfo)}
                      {panel.counts.learn > 0 ? ` · 学习 ${panel.counts.learn}` : ''}
                    </span>
                    <button
                      type="button"
                      className="prism-badge b-accent lens-chip-btn"
                      onClick={() => onNavigate('maintenance', 'backfill')}
                    >
                      维护中心 ›
                    </button>
                  </>
                )}
              </div>
            </article>
          </section>

          {ledgerOpen ? <CapacityDialog close={() => setLedgerOpen(false)} /> : null}
          {shortcutsOpen ? (
            <ShortcutsModal
              onClose={() => setShortcutsOpen(false)}
              onNavigate={onNavigate}
              onNewOffline={onNewOffline}
            />
          ) : null}
        </>
      ) : null}
    </div>
  );
}
