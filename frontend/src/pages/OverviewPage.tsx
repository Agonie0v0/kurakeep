import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from 'react';
import { ArrowRight, Play, TestTube2, Square } from 'lucide-react';
import { useToast } from '../components/Toast';
import {
  Badge,
  Button,
  Chip,
  ConfirmDialog,
  KpiStrip,
  PageHeader,
  Panel,
  Skeleton,
  StatusDot,
} from '../components/ui';
import { api, buildCnCoverUrl } from '../lib/api';
import {
  actionLabel,
  formatBytes,
  formatShortTime,
  formatTimestamp,
  isTruthyFlag,
  normalizeReviewItem,
  phaseLabel,
  routeHintLabel,
} from '../lib/format';
import type {
  DailyStat,
  DashboardResponse,
  DiagnosticsResult,
  HistoryItem,
  InboxInfo,
  LibraryCountItem,
  LogEntry,
  NavPage,
  ReviewItem,
  SystemStatus,
} from '../types/api';
import { CoverArt, TypeBadge } from './inbox/shared';

export interface OverviewPageProps {
  status: SystemStatus | null;
  liveLogs?: LogEntry[];
  sseConnected?: boolean;
  dupCount?: number;
  deadlinkCount?: number;
  embyPendingCount?: number;
  learnCount?: number;
  onNavigate: (page: NavPage, subTab?: string) => void;
  onTriggerRun: (dryRun: boolean) => Promise<void>;
  onCancelRun: () => Promise<void>;
  /** 跳转媒体库并聚焦某条入库记录 / 按演员筛选 */
  onOpenLibrary?: (opts: { actor?: string; focusId?: number }) => void;
  /** 跳转待整理并选中某条待确认项 */
  onOpenReview?: (reviewId: number) => void;
  /** 待确认数量变化（入库后同步侧栏角标） */
  onPendingCountChange?: (count: number) => void;
  /** 命令面板「全链路体检」触发：进入页面后自动执行一次体检 */
  autoDiagnose?: boolean;
  onAutoDiagnoseHandled?: () => void;
}

type StepTone = 'ok' | 'warn' | 'danger' | 'idle';

interface PipelineStep {
  name: string;
  meta: string;
  tone: StepTone;
}

const STEP_ICON: Record<StepTone, { text: string; style?: CSSProperties }> = {
  ok: { text: '✓' },
  warn: { text: '!', style: { background: 'var(--warn-soft)', color: 'var(--warn)' } },
  danger: { text: '✕', style: { background: 'var(--danger-soft)', color: 'var(--danger)' } },
  idle: { text: '·', style: { background: 'var(--surface-3)', color: 'var(--muted)' } },
};

function niceScaleMax(rawMax: number): number {
  if (rawMax <= 4) return 4;
  if (rawMax <= 8) return 8;
  if (rawMax <= 10) return 10;
  return Math.ceil(rawMax / 4) * 4;
}

function formatShortDate(raw: string): string {
  const clean = raw.trim();
  if (/^\d{4}-\d{2}-\d{2}$/.test(clean)) {
    return `${clean.slice(5, 7)}/${clean.slice(8, 10)}`;
  }
  return clean;
}

function normLogLevel(raw: string): string {
  const upper = (raw || 'INFO').toUpperCase();
  return upper === 'WARNING' ? 'WARN' : upper;
}

function levelBadgeClass(level: string): string {
  if (level === 'ERROR') return 'b-danger';
  if (level === 'WARN') return 'b-warn';
  if (level === 'INFO') return 'b-accent';
  return '';
}

function formatClockTime(ts: number | string | null | undefined): string {
  const full = formatTimestamp(ts);
  if (full.length >= 19 && full[10] === ' ') return full.slice(11, 19);
  return full;
}

function reviewSize(item: ReviewItem): string {
  const total = normalizeReviewItem(item).files.reduce(
    (sum, f) => sum + (f.size ?? 0),
    0,
  );
  return total > 0 ? formatBytes(total) : '';
}

function buildPipeline(
  status: SystemStatus | null,
  data: DashboardResponse | null,
  diag: DiagnosticsResult | null,
  probing: boolean,
): PipelineStep[] {
  const backend = (status?.backend || '').toUpperCase() || '云盘';
  const configured = Boolean(status?.configured);
  const probingMeta = '探测中…';

  // 1. 云盘收件箱
  let storage: PipelineStep;
  if (probing) {
    storage = { name: '云盘收件箱', meta: `${backend} · ${probingMeta}`, tone: 'idle' };
  } else if (diag) {
    storage = {
      name: '云盘收件箱',
      meta: diag.storage.ok
        ? `${backend} · ${diag.storage.latency_ms} ms`
        : `${backend} · 连接失败`,
      tone: diag.storage.ok ? 'ok' : 'danger',
    };
  } else if (data?.storage_ok) {
    storage = { name: '云盘收件箱', meta: `${backend} · 在线`, tone: 'ok' };
  } else {
    storage = {
      name: '云盘收件箱',
      meta: configured ? `${backend} · 异常` : '尚未配置',
      tone: configured ? 'warn' : 'idle',
    };
  }

  // 2. 洗名与 AI
  let wash: PipelineStep = { name: '洗名与 AI', meta: '规则洗名 · 就绪', tone: 'ok' };
  if (diag?.ai.enabled) {
    wash = diag.ai.configured
      ? { name: '洗名与 AI', meta: `AI ${diag.ai.model || '已启用'} · 就绪`, tone: 'ok' }
      : { name: '洗名与 AI', meta: 'AI 已启用 · 未配置密钥', tone: 'warn' };
  }

  // 3. MetaTube
  let meta: PipelineStep;
  if (!status?.metatube_enabled) {
    meta = { name: 'MetaTube', meta: '未启用', tone: 'idle' };
  } else if (probing) {
    meta = { name: 'MetaTube', meta: probingMeta, tone: 'idle' };
  } else if (diag) {
    const svc = diag.metatube_service;
    if (!svc.ok) {
      meta = { name: 'MetaTube', meta: '服务离线', tone: 'danger' };
    } else if (!diag.metatube_scrape.ok) {
      meta = { name: 'MetaTube', meta: `${svc.providers_count} 个源 · 刮削异常`, tone: 'warn' };
    } else {
      meta = {
        name: 'MetaTube',
        meta: `${svc.providers_count} 个源 · ${svc.latency_ms} ms`,
        tone: 'ok',
      };
    }
  } else {
    meta = {
      name: 'MetaTube',
      meta: data?.metatube_ok ? '服务在线' : '服务离线',
      tone: data?.metatube_ok ? 'ok' : 'danger',
    };
  }

  // 4. 封面与 NFO
  let cover: PipelineStep = { name: '封面与 NFO', meta: 'FFmpeg · 待体检', tone: 'idle' };
  if (probing) {
    cover = { name: '封面与 NFO', meta: probingMeta, tone: 'idle' };
  } else if (diag) {
    cover = diag.ffmpeg.ok
      ? { name: '封面与 NFO', meta: 'FFmpeg · 三帧抽图', tone: 'ok' }
      : { name: '封面与 NFO', meta: 'FFmpeg 不可用', tone: 'warn' };
  }

  // 5. Emby 媒体库
  const library: PipelineStep = {
    name: 'Emby 媒体库',
    meta: '日区 / 国产 · 分流归档',
    tone: storage.tone === 'danger' ? 'warn' : storage.tone === 'ok' ? 'ok' : 'idle',
  };

  return [storage, wash, meta, cover, library];
}

function Trend({ items }: { items: DailyStat[] }) {
  const series = items.slice(-14);
  const padded: Array<DailyStat | null> = [
    ...Array.from({ length: Math.max(0, 14 - series.length) }, () => null),
    ...series,
  ];
  const totals = padded.map((d) =>
    d ? Math.max(0, d.jav || 0) + Math.max(0, d.cn || 0) + Math.max(0, d.review || 0) : 0,
  );
  const scaleMax = niceScaleMax(Math.max(0, ...totals));

  return (
    <div className="chart">
      <div className="bars">
        {padded.map((d, i) => {
          const tot = totals[i] ?? 0;
          if (!d || tot === 0) {
            return (
              <div className="bar" key={i}>
                <div className="bar-zero" />
              </div>
            );
          }
          const jav = Math.max(0, d.jav || 0);
          const cn = Math.max(0, d.cn || 0);
          const review = Math.max(0, d.review || 0);
          const h = Math.max(14, Math.round((tot / scaleMax) * 100));
          return (
            <div
              className="bar"
              key={i}
              title={`${formatShortDate(d.date)} · 日区 ${jav} · 国产 ${cn} · 待确认 ${review}`}
            >
              <span className="bar-n">{tot}</span>
              <div className="bar-stack" style={{ height: `${h}%` }}>
                {jav ? <i className="j" style={{ flex: jav }} /> : null}
                {cn ? <i className="c" style={{ flex: cn }} /> : null}
                {review ? <i className="r" style={{ flex: review }} /> : null}
              </div>
            </div>
          );
        })}
      </div>
      <div className="dates">
        {padded.map((d, i) => (
          <span key={i}>{d ? formatShortDate(d.date) : ''}</span>
        ))}
      </div>
    </div>
  );
}

function EmptyLine({ children }: { children: ReactNode }) {
  return (
    <div className="panel-body t-meta" style={{ textAlign: 'center', padding: '1.5rem 1.25rem' }}>
      {children}
    </div>
  );
}

export function OverviewPage({
  status: liveStatus,
  liveLogs = [],
  sseConnected = false,
  dupCount = 0,
  deadlinkCount = 0,
  embyPendingCount = 0,
  learnCount = 0,
  onNavigate,
  onTriggerRun,
  onCancelRun,
  onOpenLibrary,
  onOpenReview,
  onPendingCountChange,
  autoDiagnose = false,
  onAutoDiagnoseHandled,
}: OverviewPageProps) {
  const toast = useToast();
  const [data, setData] = useState<DashboardResponse | null>(null);
  const [loadFailed, setLoadFailed] = useState(false);
  const [pendingItems, setPendingItems] = useState<ReviewItem[]>([]);
  const [historyLogs, setHistoryLogs] = useState<LogEntry[]>([]);
  const [inboxes, setInboxes] = useState<InboxInfo[] | null>(null);
  const [inboxState, setInboxState] = useState<'loading' | 'ok' | 'unconfigured' | 'error'>('loading');
  const [actors, setActors] = useState<LibraryCountItem[]>([]);
  const [diag, setDiag] = useState<DiagnosticsResult | null>(null);
  const [diagBusy, setDiagBusy] = useState(false);
  const [triggerBusy, setTriggerBusy] = useState<'dry' | 'live' | 'cancel' | null>(null);
  const [approveTarget, setApproveTarget] = useState<ReviewItem | null>(null);
  const [approveBusy, setApproveBusy] = useState(false);
  const [approveError, setApproveError] = useState('');
  const wasRunningRef = useRef(false);
  const lastObservedRunRef = useRef<string | number | null>(null);
  const diagBusyRef = useRef(false);

  const loadDashboard = useCallback(async () => {
    try {
      const [res, reviewRes, logsRes, summary] = await Promise.all([
        api.getDashboard(),
        api.listReview('pending').catch(() => null),
        api.getLogs({ limit: 12 }).catch(() => null),
        api.getLibrarySummary().catch(() => null),
      ]);
      setData(res);
      setLoadFailed(false);
      if (reviewRes) setPendingItems(Array.isArray(reviewRes.items) ? reviewRes.items : []);
      if (logsRes) setHistoryLogs(Array.isArray(logsRes.items) ? logsRes.items : []);
      if (summary) setActors(Array.isArray(summary.actors) ? summary.actors : []);
    } catch (err) {
      setLoadFailed(true);
      toast.error('加载概览失败', err instanceof Error ? err.message : undefined);
    }
  }, [toast]);

  const loadInboxes = useCallback(async () => {
    try {
      const res = await api.listInbox();
      if (!res.configured) {
        setInboxState('unconfigured');
        setInboxes([]);
        return;
      }
      setInboxes(Array.isArray(res.inboxes) ? res.inboxes : []);
      setInboxState('ok');
    } catch {
      setInboxState('error');
    }
  }, []);

  useEffect(() => {
    void loadDashboard();
    void loadInboxes();
  }, [loadDashboard, loadInboxes]);

  useEffect(() => {
    if (!liveStatus) return;
    const finishedRun = wasRunningRef.current && !liveStatus.running;
    const runAtChanged =
      lastObservedRunRef.current !== null &&
      liveStatus.last_run_at !== lastObservedRunRef.current;

    wasRunningRef.current = liveStatus.running;
    if (liveStatus.last_run_at !== undefined) {
      lastObservedRunRef.current = liveStatus.last_run_at;
    }
    if (finishedRun || runAtChanged) {
      void loadDashboard();
      void loadInboxes();
    }
  }, [liveStatus, loadDashboard, loadInboxes]);

  const runDiagnostics = useCallback(async () => {
    if (diagBusyRef.current) return;
    diagBusyRef.current = true;
    setDiagBusy(true);
    try {
      const res = await api.runDiagnostics();
      setDiag(res);
      const failed: string[] = [];
      if (!res.storage.ok) failed.push('云盘存储');
      if (!res.metatube_service.ok) failed.push('MetaTube 服务');
      else if (!res.metatube_scrape.ok) failed.push('MetaTube 刮削');
      if (!res.ffmpeg.ok) failed.push('FFmpeg');
      if (failed.length === 0) {
        toast.success('全链路体检通过', '存储、MetaTube、FFmpeg 均正常');
      } else {
        toast.warning('体检发现异常', failed.join('、'));
      }
    } catch (err) {
      toast.error('全链路体检失败', err instanceof Error ? err.message : undefined);
    } finally {
      diagBusyRef.current = false;
      setDiagBusy(false);
    }
  }, [toast]);

  useEffect(() => {
    if (!autoDiagnose) return;
    onAutoDiagnoseHandled?.();
    void runDiagnostics();
  }, [autoDiagnose, onAutoDiagnoseHandled, runDiagnostics]);

  const status = liveStatus ?? data?.status ?? null;
  const isRunning = Boolean(status?.running);
  const totals = data?.totals ?? {
    total_ingested: 0,
    jav_ingested: 0,
    cn_ingested: 0,
    pending_review: 0,
    deleted_junk: 0,
  };

  const mergedLogs = useMemo(() => {
    const byKey = new Map<string, LogEntry>();
    for (const item of [...historyLogs, ...liveLogs]) {
      const key = item.id > 0 ? `id:${item.id}` : `${item.ts}-${item.module}-${item.message}`;
      byKey.set(key, item);
    }
    return Array.from(byKey.values())
      .sort((a, b) => (a.id > 0 && b.id > 0 ? a.id - b.id : 0))
      .slice(-6)
      .reverse();
  }, [historyLogs, liveLogs]);

  const recentItems = useMemo<HistoryItem[]>(
    () =>
      (data?.recent ?? [])
        .filter((it) => it.action === 'ingested' && !isTruthyFlag(it.dry_run))
        .slice(0, 4),
    [data],
  );

  const pipeline = useMemo(
    () => buildPipeline(status, data, diag, diagBusy),
    [status, data, diag, diagBusy],
  );

  const handleQuickRun = async (dryRun: boolean) => {
    setTriggerBusy(dryRun ? 'dry' : 'live');
    try {
      await onTriggerRun(dryRun);
    } finally {
      setTriggerBusy(null);
    }
  };

  const handleCancel = async () => {
    setTriggerBusy('cancel');
    try {
      await onCancelRun();
    } finally {
      setTriggerBusy(null);
    }
  };

  const confirmApprove = async () => {
    if (!approveTarget) return;
    setApproveBusy(true);
    setApproveError('');
    try {
      await api.approveReview(approveTarget.id, false);
      toast.success('已正式入库', approveTarget.source_name);
      const remaining = pendingItems.filter((it) => it.id !== approveTarget.id);
      setPendingItems(remaining);
      onPendingCountChange?.(remaining.length);
      setApproveTarget(null);
      void loadDashboard();
      void loadInboxes();
    } catch (err) {
      setApproveError(err instanceof Error ? err.message : '入库失败');
    } finally {
      setApproveBusy(false);
    }
  };

  const openLibrary = (opts: { actor?: string; focusId?: number }) => {
    if (onOpenLibrary) onOpenLibrary(opts);
    else onNavigate('library');
  };

  const openReview = (id: number) => {
    if (onOpenReview) onOpenReview(id);
    else onNavigate('inbox', 'queue');
  };

  if (!data && !loadFailed) {
    return (
      <>
        <PageHeader title="概览" />
        <Skeleton style={{ height: '10.5rem', borderRadius: 'var(--r-panel)' }} />
        <Skeleton style={{ height: '6.5rem', borderRadius: 'var(--r-panel)' }} />
        <div className="dash-cols">
          <Skeleton style={{ height: '16rem', borderRadius: 'var(--r-panel)' }} />
          <Skeleton style={{ height: '16rem', borderRadius: 'var(--r-panel)' }} />
        </div>
      </>
    );
  }

  if (!data) {
    return (
      <>
        <PageHeader title="概览" />
        <Panel>
          <EmptyLine>
            概览数据加载失败。
            <Button size="sm" style={{ marginLeft: '0.75rem' }} onClick={() => void loadDashboard()}>
              重试
            </Button>
          </EmptyLine>
        </Panel>
      </>
    );
  }

  const processed = status?.processed ?? 0;
  const totalItems = status?.total ?? 0;
  const itemPct =
    totalItems > 0 ? Math.min(100, Math.round((processed / totalItems) * 100)) : isRunning ? 8 : 0;
  const opsUsed = status?.ops_used ?? 0;
  const maxOps = status?.max_ops ?? 0;
  const opsPct = maxOps > 0 ? Math.min(100, Math.round((opsUsed / maxOps) * 100)) : 0;

  const engineTone: 'ok' | 'warn' | 'danger' = status?.last_error
    ? 'danger'
    : status?.configured === false
      ? 'warn'
      : 'ok';
  const engineTitle = isRunning
    ? `运行中 · ${phaseLabel(status?.phase ?? '')}`
    : status?.last_error
      ? '运行异常'
      : status && !status.configured
        ? '待配置存储'
        : '引擎就绪';
  const scheduleText = `上次整理 ${formatShortTime(status?.last_run_at)} · ${
    status?.scheduler_enabled ? `下次 ${formatShortTime(status.next_run_at)}` : '手动模式'
  }`;

  const jav = totals.total_ingested > 0 ? Math.round((totals.jav_ingested / totals.total_ingested) * 100) : 0;
  const cn = totals.total_ingested > 0 ? Math.round((totals.cn_ingested / totals.total_ingested) * 100) : 0;

  const daily = (data.daily_14d ?? []).slice(-14);
  const trendSum = daily.reduce((acc, d) => acc + Math.max(0, d.jav || 0) + Math.max(0, d.cn || 0), 0);
  const trendAny = daily.some((d) => (d.jav || 0) + (d.cn || 0) + (d.review || 0) > 0);

  return (
    <>
      <PageHeader
        title="概览"
        actions={
          <Button loading={diagBusy} onClick={() => void runDiagnostics()}>
            {diagBusy ? '体检中…' : '全链路体检'}
          </Button>
        }
      />

      {/* 引擎面板 + 5 步管线 */}
      <section className="panel" aria-label="整理引擎">
        <div className="engine-top">
          <div className="engine-state">
            <StatusDot tone={engineTone} live={isRunning} />
            <div style={{ minWidth: 0 }}>
              <div className="engine-title" style={{ display: 'flex', alignItems: 'center', gap: '0.5rem', flexWrap: 'wrap' }}>
                {engineTitle}
                {isRunning && status?.dry_run ? <Badge variant="warn">干跑</Badge> : null}
                {isRunning && totalItems > 0 ? (
                  <span className="t-meta tnum">
                    {processed} / {totalItems}
                  </span>
                ) : null}
              </div>
              <div className="t-meta">
                {status && !status.configured ? (
                  <>
                    尚未配置云盘存储 ·{' '}
                    <button
                      type="button"
                      className="text-button"
                      onClick={() => onNavigate('settings', 'storage')}
                    >
                      前往设置
                    </button>
                  </>
                ) : (
                  scheduleText
                )}
              </div>
            </div>
          </div>

          <div style={{ display: 'grid', gap: '0.625rem', minWidth: 0 }}>
            {isRunning ? (
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: '0.375rem' }}>
                  <span className="t-label">条目处理进度</span>
                  <span className="t-label mono tnum">
                    {processed} / {totalItems}
                  </span>
                </div>
                <div className="progress" role="progressbar" aria-valuenow={itemPct} aria-valuemin={0} aria-valuemax={100}>
                  <i style={{ width: `${Math.max(itemPct, 2)}%` }} />
                </div>
              </div>
            ) : null}
            <div>
              <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: '0.375rem' }}>
                <span className="t-label">风控操作配额</span>
                <span className="t-label mono tnum">
                  {opsUsed} / {maxOps > 0 ? maxOps : '∞'}
                </span>
              </div>
              <div className="progress" role="progressbar" aria-valuenow={opsPct} aria-valuemin={0} aria-valuemax={100}>
                <i
                  style={{
                    width: `${Math.max(opsPct, 2)}%`,
                    background: opsPct >= 85 ? 'var(--warn)' : undefined,
                  }}
                />
              </div>
            </div>
          </div>

          <div className="engine-actions">
            <Button
              loading={triggerBusy === 'dry'}
              disabled={isRunning || triggerBusy !== null}
              onClick={() => void handleQuickRun(true)}
            >
              <TestTube2 aria-hidden="true" />
              干跑预览
            </Button>
            <Button
              variant="primary"
              loading={triggerBusy === 'live'}
              disabled={isRunning || triggerBusy !== null}
              onClick={() => void handleQuickRun(false)}
            >
              <Play aria-hidden="true" />
              正式整理
            </Button>
            {isRunning ? (
              <Button
                variant="danger"
                loading={triggerBusy === 'cancel'}
                disabled={triggerBusy !== null}
                onClick={() => void handleCancel()}
              >
                <Square aria-hidden="true" />
                中止
              </Button>
            ) : null}
          </div>
        </div>

        {status?.last_error ? (
          <div
            role="alert"
            className="t-meta"
            style={{
              padding: '0.625rem 1.5rem',
              borderTop: '1px solid var(--line-soft)',
              background: 'var(--danger-soft)',
              color: 'var(--danger)',
            }}
          >
            {status.last_error}
          </div>
        ) : null}

        <ol className="pipeline" aria-label="整理管线">
          {pipeline.map((step) => {
            const icon = STEP_ICON[step.tone];
            return (
              <li className="step" key={step.name}>
                <div className="step-head">
                  <span className="step-ico" style={icon.style}>
                    {icon.text}
                  </span>
                  <span className="trunc">{step.name}</span>
                </div>
                <div className="t-meta trunc" style={{ paddingLeft: '1.875rem' }} title={step.meta}>
                  {step.meta}
                </div>
              </li>
            );
          })}
        </ol>
      </section>

      {/* 核心入库 + 资产治理与学习 KPI */}
      <Panel flush>
        <KpiStrip
          items={[
            {
              key: 'total',
              label: '总入库',
              value: totals.total_ingested,
              foot: (
                <>
                  <Badge variant={data.storage_ok ? 'ok' : 'warn'}>
                    {data.storage_ok ? '在线' : status?.configured ? '异常' : '未配置'}
                  </Badge>
                  <span className="t-meta">含 NFO 与封面</span>
                </>
              ),
            },
            {
              key: 'jav',
              label: '日区 JAV',
              value: totals.jav_ingested,
              foot: (
                <>
                  <Badge variant="neutral" className="b-jav">{jav}%</Badge>
                  <span className="t-meta">FANZA / JAVBUS / JAVDB</span>
                </>
              ),
            },
            {
              key: 'cn',
              label: '国产',
              value: totals.cn_ingested,
              foot: (
                <>
                  <Badge variant="neutral" className="b-cn">{cn}%</Badge>
                  <span className="t-meta">繁简洗名 + 抽帧封面</span>
                </>
              ),
            },
            {
              key: 'pending',
              label: '待确认',
              value: <span style={{ color: 'var(--warn)' }}>{totals.pending_review}</span>,
              foot: (
                <button
                  type="button"
                  className="text-button"
                  onClick={() => onNavigate('inbox', 'queue')}
                  style={{ fontSize: '0.8125rem' }}
                >
                  去处理 <ArrowRight size={13} aria-hidden="true" />
                </button>
              ),
            },
          ]}
        />
        <div style={{ borderTop: '1px solid var(--line-soft)' }}>
          <KpiStrip
            items={[
              {
                key: 'gov-dup',
                label: '重复组待处置',
                value: <span style={{ color: dupCount > 0 ? 'var(--accent)' : undefined }}>{dupCount}</span>,
                foot: (
                  <button
                    type="button"
                    className="text-button"
                    onClick={() => onNavigate('governance', 'duplicates')}
                    style={{ fontSize: '0.8125rem' }}
                  >
                    重复检测 <ArrowRight size={13} aria-hidden="true" />
                  </button>
                ),
              },
              {
                key: 'gov-dead',
                label: '失效死链',
                value: <span style={{ color: deadlinkCount > 0 ? 'var(--danger)' : undefined }}>{deadlinkCount}</span>,
                foot: (
                  <button
                    type="button"
                    className="text-button"
                    onClick={() => onNavigate('governance', 'deadlinks')}
                    style={{ fontSize: '0.8125rem' }}
                  >
                    死链巡检 <ArrowRight size={13} aria-hidden="true" />
                  </button>
                ),
              },
              {
                key: 'gov-emby',
                label: 'Emby 待验收',
                value: <span style={{ color: embyPendingCount > 0 ? 'var(--warn)' : undefined }}>{embyPendingCount}</span>,
                foot: (
                  <button
                    type="button"
                    className="text-button"
                    onClick={() => onNavigate('governance', 'emby')}
                    style={{ fontSize: '0.8125rem' }}
                  >
                    入库验收 <ArrowRight size={13} aria-hidden="true" />
                  </button>
                ),
              },
              {
                key: 'rules-learn',
                label: '学习建议待审',
                value: <span style={{ color: learnCount > 0 ? 'var(--cn)' : undefined }}>{learnCount}</span>,
                foot: (
                  <button
                    type="button"
                    className="text-button"
                    onClick={() => onNavigate('inbox', 'learn')}
                    style={{ fontSize: '0.8125rem' }}
                  >
                    审核词条 <ArrowRight size={13} aria-hidden="true" />
                  </button>
                ),
              },
            ]}
          />
        </div>
      </Panel>

      {/* 快捷导航矩阵 */}
      <Panel title="能力直达" badge={<span className="t-meta">快速进入治理、规则与运维模块</span>}>
        <div className="matrix-grid">
          {(
            [
              { page: 'governance', tab: 'duplicates', title: '重复检测', desc: dupCount > 0 ? `${dupCount} 组待处置` : '本地指纹零云端扫描' },
              { page: 'governance', tab: 'rewash', title: '存量库回洗', desc: '干跑预览重命名与 STRM 同步' },
              { page: 'governance', tab: 'deadlinks', title: '死链巡检', desc: deadlinkCount > 0 ? `${deadlinkCount} 条待清理` : '游标轮转限速检测' },
              { page: 'governance', tab: 'emby', title: 'Emby 入库验收', desc: embyPendingCount > 0 ? `${embyPendingCount} 条待同步` : '定点刷新与可见性复核' },
              { page: 'lab', tab: 'replay', title: '规则回放验证', desc: '词表修改前离线对比 100/500 条' },
              { page: 'inbox', tab: 'learn', title: '修正学习建议', desc: learnCount > 0 ? `${learnCount} 条待审核` : '自动沉淀手动改名特征词' },
              { page: 'lab', tab: 'aliases', title: '别名映射库', desc: '统一同物异名与厂牌规范名' },
              { page: 'inbox', tab: 'blacklist', title: '来源黑名单', desc: '域名 / 发布组拦截策略管理' },
              { page: 'ops', tab: 'runs', title: '运行记录与回滚', desc: '审计流水与保留文件有限回滚' },
              { page: 'ops', tab: 'backup', title: '备份与配置迁移', desc: 'SQLite 一致性快照与 JSON 迁移' },
              { page: 'settings', tab: 'notify', title: '推送与 TG 交互', desc: 'Telegram / Bark / Webhook 通知' },
              { page: 'settings', tab: 'emby', title: 'Emby 联动设置', desc: '路径映射与刷新延迟配置' },
            ] as const
          ).map((item) => (
            <button
              key={`${item.page}:${item.tab}`}
              type="button"
              className="kv"
              style={{ textAlign: 'left', cursor: 'pointer' }}
              onClick={() => onNavigate(item.page, item.tab)}
            >
              <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '0.5rem' }}>
                <span className="t-item">{item.title}</span>
                <ArrowRight size={13} aria-hidden="true" style={{ color: 'var(--muted)', flexShrink: 0 }} />
              </div>
              <span className="t-meta trunc">{item.desc}</span>
            </button>
          ))}
        </div>
      </Panel>

      <div className="dash-cols">
        <div className="stack">
          <Panel
            title="需要你处理"
            badge={<Badge variant="warn" className="tnum">{pendingItems.length}</Badge>}
            actions={
              <Button size="sm" variant="ghost" onClick={() => onNavigate('inbox', 'queue')}>
                全部 →
              </Button>
            }
            flush
          >
            {pendingItems.length === 0 ? (
              <EmptyLine>没有需要你处理的条目，收件箱很干净。</EmptyLine>
            ) : (
              <div className="list">
                {pendingItems.slice(0, 5).map((item) => {
                  const norm = normalizeReviewItem(item);
                  const size = reviewSize(item);
                  const sub = [routeHintLabel(item.route_hint), size, item.reason]
                    .filter(Boolean)
                    .join(' · ');
                  return (
                    <div className="row" key={item.id}>
                      <div className="row-main">
                        <div className="row-title">
                          <TypeBadge type={norm.effectiveType} />
                          {norm.effectiveNumber ? (
                            <span className="badge mono">{norm.effectiveNumber}{item.jav_suffix ? `-${item.jav_suffix.replace(/^-/, '')}` : ''}</span>
                          ) : null}
                          <span className="t-item trunc" title={item.source_name}>{item.source_name}</span>
                        </div>
                        <div className="t-meta trunc" title={sub}>{sub}</div>
                      </div>
                      <div className="row-act">
                        <Button size="sm" onClick={() => openReview(item.id)}>
                          核验
                        </Button>
                        <Button
                          size="sm"
                          variant="primary"
                          disabled={isRunning}
                          title={isRunning ? '整理引擎运行中，暂不可入库' : undefined}
                          onClick={() => {
                            setApproveError('');
                            setApproveTarget(item);
                          }}
                        >
                          入库
                        </Button>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </Panel>

          <Panel
            title="14 天入库趋势"
            actions={
              <div className="legend">
                <span><i style={{ background: 'var(--jav)' }} />日区</span>
                <span><i style={{ background: 'var(--cn)' }} />国产</span>
                <span><i style={{ background: 'var(--warn)' }} />待确认</span>
                <span className="tnum">合计 {trendSum} 部</span>
              </div>
            }
            flush
          >
            {trendAny ? (
              <Trend items={daily} />
            ) : (
              <EmptyLine>近 14 天暂无入库记录。</EmptyLine>
            )}
          </Panel>

          <Panel
            title="收件箱来源"
            actions={
              <Button size="sm" variant="ghost" onClick={() => onNavigate('explorer')}>
                云盘浏览器 →
              </Button>
            }
            flush
          >
            {inboxState === 'loading' ? (
              <div style={{ padding: '1rem 1.25rem', display: 'grid', gap: '0.75rem' }}>
                <Skeleton style={{ height: '1.5rem' }} />
                <Skeleton style={{ height: '1.5rem' }} />
              </div>
            ) : inboxState === 'unconfigured' ? (
              <EmptyLine>
                尚未配置收件箱路径 ·{' '}
                <button type="button" className="text-button" onClick={() => onNavigate('settings', 'storage')}>
                  前往设置
                </button>
              </EmptyLine>
            ) : inboxState === 'error' || !inboxes || inboxes.length === 0 ? (
              <EmptyLine>
                {inboxState === 'error' ? '读取收件箱失败，请检查云盘连接。' : '暂无收件箱来源。'}
              </EmptyLine>
            ) : (
              <div className="list">
                {inboxes.map((box, idx) => (
                  <div className="row" key={`${box.route}-${box.id || box.ref}-${idx}`}>
                    <div className="row-main">
                      <div className="t-item">{routeHintLabel(box.route)}</div>
                      <div className="t-meta mono trunc" title={box.error || box.ref}>
                        {box.error || box.ref || '—'}
                      </div>
                    </div>
                    <span
                      className={`badge ${box.error ? 'b-danger' : box.count > 0 ? 'b-warn' : 'b-ok'}`}
                    >
                      {box.error ? '路径异常' : box.count > 0 ? `${box.count} 待处理` : '已清空'}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </Panel>
        </div>

        <div className="stack">
          <Panel
            title="最近入库"
            actions={
              <Button size="sm" variant="ghost" onClick={() => openLibrary({})}>
                媒体库 →
              </Button>
            }
            flush
          >
            {recentItems.length === 0 ? (
              <EmptyLine>还没有入库记录，整理完成后会出现在这里。</EmptyLine>
            ) : (
              <div className="list">
                {recentItems.map((item) => {
                  const isJav = item.media_type === 'jav';
                  const title = item.jav_title || item.original_name;
                  const actorText = Array.isArray(item.jav_actors)
                    ? item.jav_actors.filter(Boolean).join('、')
                    : '';
                  const sub = [actorText, item.jav_provider, formatShortTime(item.ts)]
                    .filter(Boolean)
                    .join(' · ');
                  return (
                    <div
                      className="row"
                      key={item.id}
                      role="button"
                      tabIndex={0}
                      style={{ cursor: 'pointer' }}
                      onClick={() => openLibrary({ focusId: item.id })}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.preventDefault();
                          openLibrary({ focusId: item.id });
                        }
                      }}
                    >
                      <div className="row-lead">
                        {isJav && item.jav_provider && item.jav_id ? (
                          <CoverArt
                            provider={item.jav_provider}
                            movieId={item.jav_id}
                            code={item.jav_number || 'JAV'}
                            alt={title}
                          />
                        ) : !isJav && item.cover_file ? (
                          <CoverArt
                            src={buildCnCoverUrl(item.id, item.cover_file)}
                            code={item.jav_number || 'CN'}
                            seed={String(item.id)}
                            alt={title}
                          />
                        ) : (
                          <CoverArt
                            code={item.jav_number || (isJav ? 'JAV' : 'CN')}
                            seed={item.jav_number || String(item.id)}
                            alt={title}
                          />
                        )}
                        <div className="row-main">
                          <div className="row-title">
                            <TypeBadge type={item.media_type} />
                            <span className="t-item trunc" title={title}>{title}</span>
                          </div>
                          <div className="t-meta trunc" title={sub}>{sub}</div>
                        </div>
                      </div>
                      <span className="badge b-ok">{actionLabel(item.action)}</span>
                    </div>
                  );
                })}
              </div>
            )}
          </Panel>

          <Panel
            title="实时日志"
            badge={<StatusDot tone={sseConnected ? 'ok' : 'warn'} live={sseConnected && isRunning} />}
            actions={
              <Button size="sm" variant="ghost" onClick={() => onNavigate('ops', 'logs')}>
                完整日志 →
              </Button>
            }
            flush
          >
            {mergedLogs.length === 0 ? (
              <EmptyLine>暂无运行日志。</EmptyLine>
            ) : (
              <div className="list">
                {mergedLogs.map((entry, idx) => {
                  const lvl = normLogLevel(entry.level);
                  return (
                    <div
                      className="log-row"
                      key={entry.id > 0 ? `id-${entry.id}` : `log-${entry.ts}-${idx}`}
                    >
                      <span className="mono t-meta tnum" title={formatTimestamp(entry.ts)}>
                        {formatClockTime(entry.ts)}
                      </span>
                      <span className={`badge ${levelBadgeClass(lvl)}`} style={{ justifySelf: 'start' }}>
                        {lvl}
                      </span>
                      <span
                        className="trunc"
                        title={entry.module ? `[${entry.module}] ${entry.message}` : entry.message}
                      >
                        {entry.message}
                      </span>
                    </div>
                  );
                })}
              </div>
            )}
          </Panel>

          {actors.length > 0 ? (
            <Panel
              title="演员 Top"
              actions={
                <Button size="sm" variant="ghost" onClick={() => openLibrary({})}>
                  全部 →
                </Button>
              }
            >
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.5rem' }}>
                {actors.slice(0, 8).map((a) => (
                  <Chip key={a.name} onClick={() => openLibrary({ actor: a.name })}>
                    {a.name}{' '}
                    <span className="tnum" style={{ color: 'var(--muted)' }}>
                      {a.count}
                    </span>
                  </Chip>
                ))}
              </div>
            </Panel>
          ) : null}
        </div>
      </div>

      <ConfirmDialog
        open={approveTarget !== null}
        title="确认正式入库"
        tone="primary"
        confirmLabel="确认正式入库"
        busyLabel="正在入库…"
        busy={approveBusy}
        error={approveError}
        description={`确定将「${approveTarget?.source_name ?? ''}」正式整理到媒体库吗？`}
        onCancel={() => {
          if (!approveBusy) {
            setApproveTarget(null);
            setApproveError('');
          }
        }}
        onConfirm={() => void confirmApprove()}
      />
    </>
  );
}
