import { lazy, Suspense, useEffect, useState, type ReactNode } from 'react';
import {
  Activity, ArrowRight, ArrowUpRight, ChevronRight,
  Clapperboard, Cloud, Download, FileCheck2, FlaskConical, FolderOpen, HardDrive,
  HeartPulse, Inbox, Library, ListChecks, Pencil, Play, Plus, Radar, RefreshCw,
  ScanEye, ShieldCheck, Sparkles, Square, Tags, Timer, Workflow,
  type LucideIcon,
} from 'lucide-react';
import { Button, Callout, Modal, ProgressBar, Skeleton } from '../components/ui';
import { SECTION_META } from '../components/Navigation';
import { useToast } from '../components/Toast';
import { api } from '../lib/api';
import { useDiagnostics } from '../lib/diagnostics';
import { formatBytes, formatShortTime, phaseLabel } from '../lib/format';
import { isOfflineTaskActive, taskProgressPct } from '../lib/offline';
import type {
  BackfillSummary, CanonicalNavPage, NavPage, OfflineTask, PanelResponse, ReviewItem, ScrapeJob, SystemStatus,
} from '../types/api';
import { IngestTrend } from './overview/IngestTrend';
import { useLibraryRequest } from './library/useLibraryRequest';
import '../styles/overview.css';

const MediaCover = lazy(() => import('../components/HistoryDetailDrawer').then(m => ({ default: m.MediaCover })));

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

const number = new Intl.NumberFormat('zh-CN');
function EngineBanner({
  status,
  panel,
  onPreview,
  onConfirmRun,
  onCancelRun,
  onNavigate,
  onOpenSetupWizard,
  onRefreshWorkbench,
  refreshingWorkbench,
}: OverviewPageProps & {
  onRefreshWorkbench: () => void;
  refreshingWorkbench: boolean;
}) {
  const [busy, setBusy] = useState(false);
  const run = async (action: () => Promise<void>) => {
    if (busy) return;
    setBusy(true);
    try { await action(); } finally { setBusy(false); }
  };
  if (!status || !panel) return null;

  const { running, configured, scheduler_enabled, next_run_at, last_run_at } = status;
  const showNext = scheduler_enabled && next_run_at;
  const hasDrive = panel.storage_configured;
  return (
    <>
      <section className="organize-banner" data-testid="overview-engine-bar" aria-label="整理收件箱">
        <div className="organize-content">
          <h1>{running ? phaseLabel(status.phase) : '整理收件箱'}</h1>
          {running ? (
            <div className="organize-status" role="status">
              {status.total > 0 && <ProgressBar value={100 * status.processed / status.total} ariaLabel="整理进度" />}
              {status.processed} / {status.total || '—'}
            </div>
          ) : configured && (showNext || last_run_at) ? (
            <button className="organize-status" onClick={() => onNavigate('organize', showNext ? 'schedule' : 'runs')}>
              {showNext ? '下次整理 ' + formatShortTime(next_run_at) : '上次整理 ' + formatShortTime(last_run_at)}
              <ChevronRight />
            </button>
          ) : null}
          <div className="organize-actions">
            {running ? (
              <>
                <Button variant="primary" onClick={() => onNavigate('organize', 'run')}>查看进度<ArrowRight /></Button>
                <Button variant="danger" data-testid="overview-cancel-run" loading={busy} onClick={() => void run(onCancelRun)}>
                  <Square />停止
                </Button>
              </>
            ) : configured ? (
              <>
                <Button variant="primary" data-testid="overview-dry-run" disabled={busy} loading={busy} onClick={() => void run(onPreview)}>
                  <ScanEye />预览整理
                </Button>
                <Button disabled={busy} data-testid="overview-live-run" onClick={onConfirmRun}>
                  <Play />开始整理
                </Button>
              </>
            ) : (
              <>
                {onOpenSetupWizard && (
                  <Button
                    variant="primary"
                    data-testid="overview-open-setup-wizard"
                    onClick={onOpenSetupWizard}
                  >
                    <Sparkles />首次配置引导
                  </Button>
                )}
                {hasDrive ? (
                  <Button
                    variant={onOpenSetupWizard ? undefined : 'primary'}
                    data-testid="overview-goto-auto-organize"
                    onClick={() => onNavigate('organize', 'routes')}
                  >
                    <FolderOpen />设置整理目录
                  </Button>
                ) : (
                  <Button
                    variant={onOpenSetupWizard ? undefined : 'primary'}
                    onClick={() => onNavigate('settings', 'storage')}
                  >
                    <Cloud />连接云盘
                  </Button>
                )}
              </>
            )}
            <Button data-testid="overview-goto-scraper" onClick={() => onNavigate('scraper', 'sources')}>
              <Radar />刮削中心
            </Button>
            <Button
              data-testid="overview-refresh-btn"
              disabled={refreshingWorkbench}
              loading={refreshingWorkbench}
              onClick={onRefreshWorkbench}
              aria-label="刷新工作台"
              title="刷新工作台"
            >
              <RefreshCw />刷新工作台
            </Button>
          </div>
        </div>
      </section>
      {status.last_error && (
        <Callout role="alert" tone="danger" actions={<Button size="sm" onClick={() => onNavigate('ops', 'logs')}>查看日志</Button>}>
          {status.last_error}
        </Callout>
      )}
    </>
  );
}

type Shortcut = { name: string; icon: LucideIcon; page: NavPage | 'new'; tab?: string };
function pageShortcut(page: CanonicalNavPage): Shortcut {
  const { name, icon } = SECTION_META[page];
  return { name, icon, page };
}

// Browser preferences use array indices (0..12 preserved). Append new entries without reordering.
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
function loadShortcuts() {
  try {
    const saved: unknown = JSON.parse(localStorage.getItem(shortcutKey) ?? 'null');
    if (Array.isArray(saved) && saved.length === 6 && new Set(saved).size === 6 &&
        saved.every(id => Number.isInteger(id) && shortcuts[id])) return saved as number[];
  } catch { /* Use the default order if storage is unavailable. */ }
  return DEFAULT_SHORTCUTS;
}

function Shortcuts({ onNavigate, onNewOffline }: Pick<OverviewPageProps, 'onNavigate' | 'onNewOffline'>) {
  const [chosen, setChosen] = useState(loadShortcuts);
  const [draft, setDraft] = useState<number[] | null>(null);
  const toast = useToast();
  const save = () => {
    if (!draft || draft.length !== 6) return;
    try { localStorage.setItem(shortcutKey, JSON.stringify(draft)); }
    catch { toast.warning('浏览器存储不可用，快捷操作仅本次生效'); }
    setChosen(draft);
    setDraft(null);
  };
  return (
    <section className="desk-panel desk-tools">
      <header><h2>快捷操作</h2><button className="desk-link" onClick={() => setDraft(chosen)}><Pencil />编辑</button></header>
      <div className="tool-grid">
        {chosen.map(id => {
          const { name, icon: Icon, page, tab } = shortcuts[id]!;
          return <button key={id} onClick={() => page === 'new' ? onNewOffline() : onNavigate(page, tab)}
            data-testid={page === 'organize' && tab === 'inbox' ? 'overview-goto-manual-inbox' : undefined}>
            <span className={`tool-icon tint-${id % 6}`}><Icon /></span>{name}
          </button>;
        })}
      </div>
      {draft && (
        <Modal title={`编辑快捷操作（${draft.length}/6）`} onClose={() => setDraft(null)}
          footer={<><Button onClick={() => setDraft(null)}>取消</Button>
            <Button variant="primary" onClick={save} disabled={draft.length !== 6}>保存</Button></>}>
          <div className="tool-choices">
            {shortcuts.map(({ name, icon: Icon }, id) => {
              const picked = draft.includes(id);
              return <button key={id} aria-pressed={picked} disabled={!picked && draft.length >= 6}
                onClick={() => setDraft(picked ? draft.filter(value => value !== id) : [...draft, id])}>
                <Icon />{name}{picked && <span>{draft.indexOf(id) + 1}</span>}
              </button>;
            })}
          </div>
        </Modal>
      )}
    </section>
  );
}

function Metric({ icon: Icon, title, value, subtitle, onClick, id }: {
  icon: LucideIcon; title: string; value: ReactNode; subtitle?: ReactNode; onClick: () => void; id: string;
}) {
  return (
    <button className="desk-panel desk-metric" data-testid={`kpi-${id}`} onClick={onClick}>
      <span className="metric-title"><Icon />{title}<ArrowUpRight /></span>
      <strong className="trunc">{value}</strong>
      {subtitle && (
        <span className="trunc u-muted" style={{ fontSize: 'var(--fs-meta)', lineHeight: 1.3 }}>
          {subtitle}
        </span>
      )}
    </button>
  );
}

function CapacityDialog({ close }: { close: () => void }) {
  const { data, error, reload } = useLibraryRequest(api.getLibrarySummary);
  const totalBytes = data?.total_bytes ?? 0;
  const buckets = data?.storage_ledger?.filter(bucket => bucket.count > 0) ?? [];
  return (
    <Modal title="媒体容量" onClose={close}>
      <div className="capacity-list" data-testid="overview-storage-ledger">
        {error && <Callout role="alert" tone="danger" actions={<Button onClick={reload}>重试</Button>}>{error}</Callout>}
        {!error && !data && <Skeleton panel />}
        {data && <>
          <p>已入库 {number.format(data.totals.total_ingested)} 部 · {totalBytes ? formatBytes(totalBytes) : '0 B'}</p>
          {buckets.map(bucket => (
            <div key={bucket.key}>
              <span>{bucket.label} · {number.format(bucket.count)} 部</span>
              <ProgressBar value={totalBytes ? 100 * bucket.total_bytes / totalBytes : 0} ariaLabel={`${bucket.label} 容量占比`} />
              <span>{formatBytes(bucket.total_bytes)}</span>
            </div>
          ))}
          <p>其中 4K 影片 {number.format(data.quality_counts?.['4K'] ?? 0)} 部 · 已清理冗余文件 {number.format(data.totals.deleted_junk)} 个</p>
        </>}
      </div>
    </Modal>
  );
}

function Services({ panel, onNavigate }: { panel: PanelResponse; onNavigate: OverviewPageProps['onNavigate'] }) {
  const { diagnostics, runCheck, loading, error } = useDiagnostics();
  const [backfill, setBackfill] = useState<BackfillSummary | null>(null);
  const [jobs, setJobs] = useState<ScrapeJob[]>([]);

  useEffect(() => {
    let active = true;
    void api.getBackfillSummary().then((sum) => {
      if (active) setBackfill(sum);
    }).catch(() => {});
    void api.listScrapeJobs({ limit: 50 }).then((res) => {
      if (active) setJobs(Array.isArray(res.items) ? res.items : []);
    }).catch(() => {});
    return () => { active = false; };
  }, [panel]);

  const state = (ok?: boolean) => ok === undefined ? '未检查' : ok ? '正常' : '连接失败';
  const storageLabel =
    panel.backend === '115'
      ? '115 网盘'
      : panel.backend === 'local'
        ? '本地目录'
        : 'CloudDrive2';
  const scraperStatus = !panel.scraper_enabled
    ? '未启用'
    : diagnostics
      ? diagnostics.scraper.ok
        ? `正常（${diagnostics.scraper.providers_count} 源）`
        : '连接失败'
      : panel.providers_count > 0
        ? `已就绪（${panel.providers_count} 源）`
        : '未检查';
  const scraperTone = !panel.scraper_enabled
    ? ''
    : diagnostics
      ? (diagnostics.scraper.ok ? 'is-good' : 'is-bad')
      : '';

  const failedJobs = jobs.filter((j) => j.status === 'failed' || j.status === 'partial_assets').length;
  const activeJobs = jobs.filter((j) => j.status === 'pending' || j.status === 'running').length;
  const backfillStatus = backfill
    ? `缺核心 ${backfill.items_missing_core} · 任务 ${jobs.length}${failedJobs > 0 ? `（${failedJobs} 异常）` : activeJobs > 0 ? `（${activeJobs} 运行中）` : ''}`
    : '—';
  const backfillTone = failedJobs > 0 ? 'is-bad' : backfill && backfill.items_missing_core === 0 && jobs.length > 0 ? 'is-good' : '';

  const rows: [LucideIcon, string, string, string, NavPage, string | undefined][] = [
    [
      Cloud,
      storageLabel,
      panel.storage_configured ? state(diagnostics?.storage.ok) : '未设置',
      panel.storage_configured
        ? diagnostics?.storage.ok === true
          ? 'is-good'
          : diagnostics?.storage.ok === false
            ? 'is-bad'
            : ''
        : '',
      'settings',
      'storage',
    ],
    [Clapperboard, '内置多源刮削', scraperStatus, scraperTone, 'scraper', 'sources'],
    [
      Activity,
      'Emby',
      panel.emby_enabled ? state(diagnostics?.emby?.ok) : '未启用',
      panel.emby_enabled
        ? diagnostics?.emby?.ok === true
          ? 'is-good'
          : diagnostics?.emby?.ok === false
            ? 'is-bad'
            : ''
        : '',
      'settings',
      'notify',
    ],
    [FileCheck2, '补齐与刮削任务', backfillStatus, backfillTone, 'maintenance', 'backfill'],
  ];

  return (
    <section className="desk-panel desk-services" data-testid="overview-connectivity-matrix">
      <header><h2>服务连接与任务</h2>
        <button className="desk-link" disabled={loading} data-testid="overview-diagnose-btn" onClick={() => void runCheck(false)}>
          <HeartPulse />{loading ? '检查中…' : '检查连接'}
        </button>
      </header>
      {error && <p role="alert">{error}</p>}
      {rows.map(([Icon, name, value, tone, page, tab]) => (
        <button className="service-row" key={name} onClick={() => onNavigate(page, tab)}>
          <Icon /><span className="service-name">{name}</span>
          <span className={`service-state${tone ? ` ${tone}` : ''}`} title={value}>
            <i /><span className="trunc">{value}</span>
          </span><ChevronRight />
        </button>
      ))}
      <div className="u-flex u-between u-items-center u-gap-2 u-mt-2">
        {diagnostics ? (
          <button className="desk-link" onClick={() => onNavigate('ops', 'health')}>
            上次检查 {formatShortTime(diagnostics.checked_at)}<ArrowRight />
          </button>
        ) : (
          <button className="desk-link" onClick={() => onNavigate('ops', 'health')}>
            系统体检<ArrowRight />
          </button>
        )}
        <a
          className="desk-link"
          href={api.exportDiagnosticsUrl()}
          download="kurakeep-diagnostics.json"
        >
          导出诊断
        </a>
      </div>
    </section>
  );
}

function Queue({ panel, offlineTasks, onOpenReview, onNavigate }: Pick<OverviewPageProps, 'panel' | 'offlineTasks' | 'onOpenReview' | 'onNavigate'>) {
  const [items, setItems] = useState<ReviewItem[]>([]);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    setItems([]);
    setFailed(false);
    if (!panel?.counts.pending) return;
    let active = true;
    void api.listReview('pending', 3).then(res => {
      if (active) setItems(res.items ?? []);
    }).catch(() => { if (active) setFailed(true); });
    return () => { active = false; };
  }, [panel]);
  if (!panel) return null;
  const { pending, duplicates, deadlinks, emby, learn } = panel.counts;
  const alerts: [string, number, NavPage, string][] = [
    ['重复文件', duplicates, 'maintenance', 'cleanup'], ['失效文件', deadlinks, 'maintenance', 'cleanup:deadlinks'],
    ['Emby 待同步', panel.emby_enabled ? emby : 0, 'maintenance', 'emby'], ['学习建议', learn, 'rules', 'learning'],
  ];
  const tasks = offlineTasks?.filter(isOfflineTaskActive).slice(0, 3) ?? [];
  if (!pending && !tasks.length && !alerts.some(([, count]) => count > 0)) return null;
  return (
    <section className="desk-panel desk-queue">
      <header><h2>任务与提醒</h2>
        <div className="queue-links">
          {alerts.map(([name, count, page, tab]) => count > 0 && (
            <button key={name} onClick={() => onNavigate(page, tab)}>{name} {number.format(count)}<ChevronRight /></button>
          ))}
        </div>
      </header>
      <div className="queue-body">
        {!!pending && <div data-testid="overview-review-panel">
          <button className="desk-link" onClick={() => onNavigate('review')}>待确认 {number.format(pending)}<ArrowRight /></button>
          {failed && <p>读取失败</p>}
          {items.map(item => <button key={item.id} className="queue-row" onClick={() => onOpenReview(item.id)}>
            <FileCheck2 /><span className="trunc">{item.source_name}</span><small className="trunc">{item.reason}</small><ChevronRight />
          </button>)}
        </div>}
        {!!tasks.length && <div data-testid="overview-offline-panel">
          <button className="desk-link" onClick={() => onNavigate('offline')}>离线任务<ArrowRight /></button>
          {tasks.map(task => <button key={task.info_hash || task.url} className="queue-row" onClick={() => onNavigate('offline')}>
            <Download /><span className="trunc">{task.name || task.info_hash || '离线任务'}</span>
            <ProgressBar value={taskProgressPct(task)} ariaLabel="下载进度" />{taskProgressPct(task)}%
          </button>)}
        </div>}
      </div>
    </section>
  );
}

export function OverviewPage(props: OverviewPageProps) {
  const { panel, error, onRefresh, onNavigate, offlineTasks, onOpenLibrary } = props;
  const [refreshing, setRefreshing] = useState(false);
  const [ledgerOpen, setLedgerOpen] = useState(false);
  const refresh = async () => {
    setRefreshing(true);
    try { await onRefresh(); } finally { setRefreshing(false); }
  };
  const refreshButton = <button className="desk-link" aria-label="刷新工作台" title="刷新工作台" disabled={refreshing} onClick={() => void refresh()}>
    <RefreshCw className={refreshing ? 'kk-spin' : ''} />
  </button>;
  const active = offlineTasks?.filter(isOfflineTaskActive).length;
  const totalIngested = panel?.totals.total_ingested ?? 0;
  const totalVideos = panel ? (panel.total_videos ?? totalIngested) : 0;
  const librarySubtitle =
    totalVideos > totalIngested && totalIngested > 0
      ? `${number.format(totalIngested)} 个合集/作品`
      : undefined;
  return (
    <div className="desk">
      <EngineBanner
        {...props}
        onRefreshWorkbench={() => void refresh()}
        refreshingWorkbench={refreshing}
      />
      {error && <Callout tone="danger" role="alert" actions={refreshButton}>
        {panel ? '刷新失败，显示上次数据。' : '概览暂时不可用。'}{error}
      </Callout>}
      {!panel && !error && <div role="status" aria-label="正在读取概览"><Skeleton panel /></div>}
      {panel && <>
        <div className="desk-metrics" data-testid="overview-kpi-grid">
          <Metric icon={Library} id="library" title="已入库" value={number.format(totalVideos)}
            subtitle={librarySubtitle}
            onClick={() => onNavigate('library')} />
          <Metric icon={HardDrive} id="storage" title="媒体容量" value={totalIngested ? formatBytes(panel.total_bytes) : '0 B'}
            onClick={() => setLedgerOpen(true)} />
          <Metric icon={ListChecks} id="pending" title="待确认" value={number.format(panel.counts.pending)}
            onClick={() => onNavigate('review')} />
          <Metric icon={Download} id="offline" title="下载中" value={active === undefined ? '—' : number.format(active)}
            onClick={() => onNavigate('offline')} />
        </div>
        <div className="desk-grid">
          <IngestTrend days={panel.daily_14d} />
          <Shortcuts onNavigate={onNavigate} onNewOffline={props.onNewOffline} />
        </div>
        <Queue {...props} />
        <div className="desk-grid">
          <section className="desk-panel desk-recent">
            <header><div className="recent-heading"><h2>最近入库</h2></div><button className="desk-link" onClick={() => onNavigate('library')}>媒体库<ArrowRight /></button></header>
            {panel.recent?.length ? (
              <div className="recent-strip" data-testid="overview-poster-wall">
                {panel.recent.map(item => (
                  <button key={item.id} data-testid="overview-poster-card" title={item.jav_title || item.original_name}
                    onClick={() => onOpenLibrary({ focusId: item.id })}>
                    <Suspense fallback={<Skeleton panel />}><MediaCover variant="poster" item={item} /></Suspense>
                    <span className="trunc">{item.jav_title || item.original_name}</span>
                  </button>
                ))}
              </div>
            ) : <div className="recent-empty">
              <Clapperboard />
              <strong>还没有入库记录</strong>
              <button className="desk-link" onClick={() => onNavigate('organize', 'inbox')}><Plus />手动整理</button>
            </div>}
          </section>
          <Services panel={panel} onNavigate={onNavigate} />
        </div>
        {ledgerOpen && <CapacityDialog close={() => setLedgerOpen(false)} />}
      </>}
    </div>
  );
}
