import { lazy, Suspense, useEffect, useRef, useState, type ReactNode } from 'react';
import {
  Activity, ArrowRight, ArrowUpRight, CalendarDays, Check, ChevronRight, CircleCheck,
  Clapperboard, Cloud, Download, FileCheck2, FlaskConical, FolderOpen, HardDrive,
  HeartPulse, Inbox, Library, ListChecks, Pencil, Play, Plus, RefreshCw, Settings2,
  ShieldCheck, Square, Tags, Terminal, TestTube2, Timer, WandSparkles, Zap,
  type LucideIcon,
} from 'lucide-react';
import { Button, Callout, ConfirmDialog, Modal, ProgressBar, Skeleton } from '../components/ui';
import { useToast } from '../components/Toast';
import { api } from '../lib/api';
import { useCategories } from '../lib/categories';
import { useDiagnostics } from '../lib/diagnostics';
import { formatBytes, formatShortTime, phaseLabel } from '../lib/format';
import { isOfflineTaskActive, taskProgressPct } from '../lib/offline';
import type {
  NavPage, OfflineTask, PanelConnections, PanelResponse, ReviewItem, SystemStatus,
} from '../types/api';
import { IngestTrend } from './overview/IngestTrend';
import { useLibraryRequest } from './library/useLibraryRequest';
import '../styles/overview.css';

const MediaCover = lazy(() => import('../components/HistoryDetailDrawer').then(m => ({ default: m.MediaCover })));

export interface OverviewPageProps {
  username: string;
  status: SystemStatus | null;
  panel: PanelResponse | null;
  error: string;
  offlineTasks: OfflineTask[] | null | undefined;
  sseConnected: boolean;
  onRefresh: () => Promise<void>;
  onNewOffline: () => void;
  onNavigate: (page: NavPage, tab?: string) => void;
  onTriggerRun: (dryRun: boolean) => Promise<void>;
  onCancelRun: () => Promise<void>;
  onOpenLibrary: (opts: { focusId: number }) => void;
  onOpenReview: (id: number) => void;
}

const number = new Intl.NumberFormat('zh-CN');
const calendar = new Intl.DateTimeFormat('zh-CN', { month: 'long', day: 'numeric', weekday: 'long' });

function EngineBanner({ username, status, onTriggerRun, onCancelRun, onNavigate }: OverviewPageProps) {
  const [busy, setBusy] = useState<'dry' | 'live' | 'stop' | null>(null);
  const [confirm, setConfirm] = useState(false);
  const [date, setDate] = useState(() => new Date());
  useEffect(() => {
    const timer = window.setInterval(() => setDate(new Date()), 60_000);
    return () => window.clearInterval(timer);
  }, []);
  const hour = date.getHours();
  const greeting = hour < 6 ? '夜深了' : hour < 12 ? '上午好' : hour < 18 ? '下午好' : '晚上好';
  const running = Boolean(status?.running);
  const configured = Boolean(status?.configured);
  const schedule = status?.scheduler_enabled && status.next_run_at
    ? `下次整理 ${formatShortTime(status.next_run_at)}`
    : status?.last_run_at ? `上次整理 ${formatShortTime(status.last_run_at)}` : '手动调度';

  const run = async (action: 'dry' | 'live' | 'stop') => {
    if (busy) return;
    setBusy(action);
    try {
      if (action === 'stop') await onCancelRun();
      else await onTriggerRun(action === 'dry');
    } finally {
      setConfirm(false);
      setBusy(null);
    }
  };

  return (
    <>
      <section className="lake-banner" data-testid="overview-engine-bar" aria-label="整理控制台">
        <div className="lake-copy">
          <div className="lake-date"><CalendarDays />{calendar.format(date)}</div>
          <h1 className="trunc">{greeting}，{username}</h1>
          <div className="lake-summary" role="status">
            {!status ? '正在连接整理引擎…' : running ? (
              <><Activity />{phaseLabel(status.phase)} · {status.processed} / {status.total || '—'}</>
            ) : !configured ? '连接云盘后即可整理媒体库' : (
              <><span className={`dot ${status.last_error ? 'danger' : 'ok'}`} />
                {status.last_error ? '上次整理异常' : '引擎就绪'} · {schedule}</>
            )}
          </div>
          {running && status && status.total > 0 && (
            <ProgressBar value={100 * status.processed / status.total} ariaLabel="整理进度" />
          )}
          <div className="lake-actions">
            {running ? (
              <Button variant="danger" data-testid="overview-cancel-run" loading={busy === 'stop'} onClick={() => void run('stop')}>
                <Square />安全中止
              </Button>
            ) : configured ? (
              <>
                <Button variant="primary" disabled={!!busy} data-testid="overview-live-run" onClick={() => setConfirm(true)}>
                  <Play fill="currentColor" />立即整理
                </Button>
                <Button data-testid="overview-dry-run" disabled={!!busy} loading={busy === 'dry'} onClick={() => void run('dry')}>
                  <TestTube2 />试运行
                </Button>
              </>
            ) : (
              <Button variant="primary" onClick={() => onNavigate('settings', 'storage')}>
                <Cloud />连接云盘
              </Button>
            )}
            {(!configured || running) && (
              <Button data-testid="overview-goto-auto-organize" onClick={() => onNavigate('auto-organize')}>
                <Zap />自动整理
              </Button>
            )}
          </div>
        </div>
        {configured && status && (
          <button className="lake-mode" title="查看调度与风控" onClick={() => onNavigate('auto-organize', 'schedule')}>
            <ShieldCheck />{status.dry_run ? '默认试运行' : '默认正式整理'}
            <span>操作 {status.ops_used} / {status.max_ops || '∞'}</span>
          </button>
        )}
      </section>
      {status?.last_error && (
        <Callout role="alert" tone="danger" actions={<Button size="sm" onClick={() => onNavigate('logs')}>查看日志</Button>}>
          {status.last_error}
        </Callout>
      )}
      <ConfirmDialog open={confirm} tone="warning" title="确认正式整理" busy={busy === 'live'}
        description="将按配置移动、重命名文件，并把符合清理规则的文件移入回收站。可先试运行预览结果。"
        confirmLabel="开始正式整理" onCancel={() => setConfirm(false)} onConfirm={() => void run('live')} />
    </>
  );
}

type Shortcut = { name: string; icon: LucideIcon; page: NavPage | 'new'; tab?: string };
const shortcuts: Shortcut[] = [
  { name: '手动整理', icon: Inbox, page: 'inbox' },
  { name: '离线下载', icon: Download, page: 'new' },
  { name: '云盘浏览', icon: FolderOpen, page: 'explorer' },
  { name: '库治理', icon: ShieldCheck, page: 'governance' },
  { name: '命名规则', icon: Tags, page: 'naming' },
  { name: '测试沙盒', icon: FlaskConical, page: 'sandbox' },
  { name: '自动整理', icon: Zap, page: 'auto-organize' },
  { name: '学习建议', icon: WandSparkles, page: 'learning' },
  { name: '运行日志', icon: Terminal, page: 'logs' },
  { name: '系统备份', icon: HardDrive, page: 'health', tab: 'backup' },
  { name: '调度设置', icon: Timer, page: 'auto-organize', tab: 'schedule' },
  { name: '系统设置', icon: Settings2, page: 'settings' },
];

const shortcutKey = 'kurakeep.shortcuts.v1';
function loadShortcuts() {
  try {
    const saved: unknown = JSON.parse(localStorage.getItem(shortcutKey) ?? 'null');
    if (Array.isArray(saved) && saved.length === 6 && new Set(saved).size === 6 &&
        saved.every(id => Number.isInteger(id) && shortcuts[id])) return saved as number[];
  } catch { /* Use the default order if storage is unavailable. */ }
  return [0, 1, 2, 3, 4, 5];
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
            data-testid={page === 'inbox' ? 'overview-goto-manual-inbox' : undefined}>
            <span className={`tool-icon tint-${id % 6}`}><Icon /></span>{name}
          </button>;
        })}
      </div>
      {draft && (
        <Modal title={`编辑快捷操作（${draft.length}/6）`} onClose={() => setDraft(null)}
          footer={<><Button onClick={() => setDraft(null)}>取消</Button>
            <Button variant="primary" onClick={save} disabled={draft.length !== 6}>保存</Button></>}>
          <p>按选中顺序排列。取消一个选项后即可添加新的操作。</p>
          <div className="tool-choices">
            {shortcuts.map(({ name, icon: Icon }, id) => {
              const picked = draft.includes(id);
              return <button key={name} aria-pressed={picked} disabled={!picked && draft.length >= 6}
                onClick={() => setDraft(picked ? draft.filter(value => value !== id) : [...draft, id])}>
                <Icon />{name}{picked && <Check />}
              </button>;
            })}
          </div>
        </Modal>
      )}
    </section>
  );
}

function Metric({ icon: Icon, title, value, note, onClick, id }: {
  icon: LucideIcon; title: string; value: ReactNode; note: string; onClick: () => void; id: string;
}) {
  return (
    <button className="desk-panel desk-metric" data-testid={`kpi-${id}`} onClick={onClick}>
      <span className="metric-title"><Icon />{title}<ArrowUpRight /></span>
      <strong className="trunc">{value}</strong>
      <span className="metric-note trunc" title={note}>{note}</span>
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
          <p>正式入库 {number.format(data.totals.total_ingested)} 部 · 已记录大小 {totalBytes ? formatBytes(totalBytes) : '0 B'}</p>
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

function Services({ panel, sseConnected, onNavigate }: Pick<OverviewPageProps, 'panel' | 'sseConnected' | 'onNavigate'>) {
  const { diagnostics, runCheck, loading, error } = useDiagnostics();
  const [probe, setProbe] = useState<PanelConnections | 'error' | null>(null);
  const autoProbe = useRef<AbortController | null>(null);
  const toast = useToast();
  useEffect(() => {
    if (!panel) return;
    const controller = new AbortController();
    autoProbe.current = controller;
    setProbe(null);
    if (panel.status.configured || panel.metatube_enabled) {
      void api.getConnections(controller.signal).then(result => {
        if (!controller.signal.aborted) setProbe(result);
      }).catch(() => {
        if (!controller.signal.aborted) setProbe('error');
      });
    }
    return () => controller.abort();
  }, [panel]);

  const check = async () => {
    autoProbe.current?.abort();
    const result = await runCheck(true);
    if (result) {
      setProbe({ storage_ok: result.storage.ok, metatube_ok: result.metatube_service.ok });
      toast.info('体检完成', '可前往体检与备份查看详细结果');
    } else setProbe('error');
  };
  const state = (key: keyof PanelConnections, enabled: boolean, fallback: string) => {
    if (!enabled) return fallback;
    if (!probe || loading) return '检测中';
    if (probe === 'error') return '检测失败';
    return probe[key] ? '已连接' : '连接异常';
  };
  const rows: [LucideIcon, string, string, NavPage, string?][] = [
    [Cloud, panel?.backend === '115' ? '115 网盘' : 'CloudDrive2', state('storage_ok', !!panel?.status.configured, '待配置'), 'settings', 'storage'],
    [Clapperboard, 'MetaTube', state('metatube_ok', !!panel?.metatube_enabled, '未启用'), 'settings', 'storage'],
    [Activity, '实时事件', sseConnected ? '已连接' : '轮询中', 'logs'],
    [HeartPulse, '系统体检', loading ? '体检中' : error ? '检测失败' : diagnostics ? `${formatShortTime(diagnostics.checked_at).slice(0, 11)}${diagnostics.stale ? ' 已过期' : ''}` : '尚未体检', 'health'],
  ];
  return (
    <section className="desk-panel desk-services" data-testid="overview-connectivity-matrix">
      <header><h2>服务状态</h2>
        <button className="desk-link" disabled={loading} data-testid="overview-diagnose-btn" onClick={() => void check()}>
          <HeartPulse />{loading ? '体检中…' : '运行体检'}
        </button>
      </header>
      {error && <p role="alert">{error}</p>}
      {rows.map(([Icon, name, value, page, tab]) => (
        <button className="service-row" key={name} onClick={() => onNavigate(page, tab)}>
          <Icon />{name}
          <span className={value === '已连接' ? 'is-good' : /异常|失败/.test(value) ? 'is-bad' : ''}>
            <i />{value}
          </span><ChevronRight />
        </button>
      ))}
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
    ['重复组', duplicates, 'governance', 'duplicates'], ['失效链接', deadlinks, 'governance', 'deadlinks'],
    ['Emby 待验收', panel.emby_enabled ? emby : 0, 'governance', 'emby'], ['学习建议', learn, 'learning', 'learn'],
  ];
  const tasks = offlineTasks?.filter(isOfflineTaskActive).slice(0, 3) ?? [];
  if (!pending && !tasks.length && !alerts.some(([, count]) => count > 0)) return null;
  return (
    <section className="desk-panel desk-queue">
      <header><h2>任务与提醒</h2>
        <div className="queue-links">
          {alerts.map(([name, count, page, tab]) => count > 0 && (
            <button key={tab} onClick={() => onNavigate(page, tab)}>{name} {number.format(count)}<ChevronRight /></button>
          ))}
        </div>
      </header>
      <div className="queue-body">
        {!!pending && <div data-testid="overview-review-panel">
          <button className="desk-link" onClick={() => onNavigate('review')}>待确认 {number.format(pending)}<ArrowRight /></button>
          {failed && <p>预览加载失败，请打开待确认列表重试。</p>}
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
  const { getMeta } = useCategories();
  const refresh = async () => {
    setRefreshing(true);
    try { await onRefresh(); } finally { setRefreshing(false); }
  };
  const refreshButton = <button className="desk-link" disabled={refreshing} onClick={() => void refresh()}>
    <RefreshCw className={refreshing ? 'kk-spin' : ''} />{refreshing ? '刷新中' : '刷新数据'}
  </button>;
  const active = offlineTasks?.filter(isOfflineTaskActive).length;
  const total = panel?.totals.total_ingested ?? 0;
  const risk = panel ? panel.counts.duplicates + panel.counts.deadlinks + (panel.emby_enabled ? panel.counts.emby : 0) : 0;
  return (
    <div className="desk">
      <EngineBanner {...props} />
      {error && <Callout tone="danger" role="alert" actions={refreshButton}>
        {panel ? '刷新失败，显示上次数据。' : '概览暂时不可用。'}{error}
      </Callout>}
      {!panel && !error && <div role="status" aria-label="正在读取概览"><Skeleton panel /></div>}
      {panel && <>
        <div className="desk-metrics" data-testid="overview-kpi-grid">
          <Metric icon={Library} id="library" title="累计入库" value={number.format(total)}
            note={`4K 影片 ${number.format(panel.count_4k)} 部`} onClick={() => onNavigate('library')} />
          <Metric icon={HardDrive} id="storage" title="媒体容量" value={total ? formatBytes(panel.total_bytes) : '0 B'}
            note={`${Object.keys(panel.totals.by_category ?? {}).length} 个入库分类`} onClick={() => setLedgerOpen(true)} />
          <Metric icon={ListChecks} id="pending" title="待确认" value={number.format(panel.counts.pending)}
            note={panel.counts.pending ? '等待人工核验' : '暂无待确认项'} onClick={() => onNavigate('review')} />
          <Metric icon={Download} id="offline" title="离线任务" value={active === undefined ? '—' : number.format(active)}
            note={offlineTasks === undefined ? '正在读取' : offlineTasks === null ? '读取本地任务失败' : active ? '正在下载' : '暂无进行中任务'} onClick={() => onNavigate('offline')} />
        </div>
        <div className="desk-grid">
          <IngestTrend days={panel.daily_14d} />
          <Shortcuts onNavigate={onNavigate} onNewOffline={props.onNewOffline} />
        </div>
        <Queue {...props} />
        <div className="desk-grid">
          <section className="desk-panel desk-recent">
            <header><h2>最近入库</h2><button className="desk-link" onClick={() => onNavigate('library')}>媒体库<ArrowRight /></button></header>
            {panel.recent?.length ? (
              <div className="recent-strip" data-testid="overview-poster-wall">
                {panel.recent.map(item => (
                  <button key={item.id} data-testid="overview-poster-card" title={item.jav_title || item.original_name}
                    onClick={() => onOpenLibrary({ focusId: item.id })}>
                    <Suspense fallback={<Skeleton panel />}><MediaCover variant="poster" item={item} /></Suspense>
                    <span className="trunc">{item.jav_title || item.original_name}</span>
                    <small>{item.quality_tier || getMeta(item.media_type).name}</small>
                  </button>
                ))}
              </div>
            ) : <div className="recent-empty">
              <Clapperboard />
              <strong>还没有入库记录</strong>
              <button className="desk-link" onClick={() => onNavigate('inbox')}><Plus />从收件箱选片</button>
            </div>}
          </section>
          <Services panel={panel} sseConnected={props.sseConnected} onNavigate={onNavigate} />
        </div>
        <div className="desk-end">
          <button className="desk-link" data-testid="kpi-governance" onClick={() => onNavigate('governance')}>
            <CircleCheck />库治理 · {number.format(risk)} 项待处理<ChevronRight />
          </button>
          {!error && refreshButton}
        </div>
        {ledgerOpen && <CapacityDialog close={() => setLedgerOpen(false)} />}
      </>}
    </div>
  );
}
