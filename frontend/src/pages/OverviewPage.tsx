import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Activity,
  AlertTriangle,
  ArrowRight,
  Clock,
  Film,
  FlaskConical,
  FolderCheck,
  HardDrive,
  History as HistoryIcon,
  Inbox,
  Play,
  RefreshCw,
  ScrollText,
  Server,
  Sparkles,
  Square,
  TestTube2,
  Trash2,
} from 'lucide-react';
import { CoverThumb } from '../components/CoverThumb';
import { useToast } from '../components/Toast';
import { Badge, Button, EmptyState, IconChip, Skeleton } from '../components/ui';
import { api, buildCnCoverUrl } from '../lib/api';
import {
  actionLabel,
  formatDuration,
  formatShortTime,
  formatTimestamp,
  isTruthyFlag,
  normalizeReviewItem,
  phaseLabel,
} from '../lib/format';
import type {
  DailyStat,
  DashboardResponse,
  LogEntry,
  NavPage,
  PublicAppConfig,
  ReviewItem,
  RunRecord,
  SystemStatus,
} from '../types/api';

export interface OverviewPageProps {
  status: SystemStatus | null;
  liveLogs?: LogEntry[];
  sseConnected?: boolean;
  onNavigate: (page: NavPage, subTab?: string) => void;
  onTriggerRun: (dryRun: boolean) => Promise<void>;
  onCancelRun: () => Promise<void>;
}

function formatShortDate(raw: string): string {
  const clean = raw.trim();
  if (/^\d{4}-\d{2}-\d{2}$/.test(clean)) {
    return `${clean.slice(5, 7)}/${clean.slice(8, 10)}`;
  }
  return clean;
}

function actionBadgeVariant(action: string): 'ok' | 'danger' | 'warn' | 'neutral' {
  if (action === 'ingested') return 'ok';
  if (action === 'error') return 'danger';
  if (action === 'review') return 'warn';
  return 'neutral';
}

const RUN_STATUS_META: Record<string, [string, string]> = {
  completed: ['已完成', 'is-ok'],
  success: ['已完成', 'is-ok'],
  running: ['运行中', 'is-running'],
  cancelled: ['已中止', 'is-warn'],
  failed: ['异常终止', 'is-error'],
  error: ['异常终止', 'is-error'],
};

function normLogLevel(raw: string): string {
  const upper = (raw || 'INFO').toUpperCase();
  return upper === 'WARNING' ? 'WARN' : upper;
}

function logBadgeVariant(level: string): 'danger' | 'warn' | 'brand' | 'neutral' {
  if (level === 'ERROR') return 'danger';
  if (level === 'WARN') return 'warn';
  if (level === 'INFO') return 'brand';
  return 'neutral';
}

function logEntryClass(level: string): string {
  if (level === 'ERROR') return 'is-error';
  if (level === 'WARN') return 'is-warn';
  if (level === 'DEBUG') return 'is-debug';
  return 'is-info';
}

function formatClockTime(ts: number | string | null | undefined): string {
  const full = formatTimestamp(ts);
  if (full.length >= 19 && full[10] === ' ') return full.slice(11, 19);
  return full;
}

export function OverviewPage({
  status: liveStatus,
  liveLogs = [],
  sseConnected = false,
  onNavigate,
  onTriggerRun,
  onCancelRun,
}: OverviewPageProps) {
  const toast = useToast();
  const [data, setData] = useState<DashboardResponse | null>(null);
  const [pendingItems, setPendingItems] = useState<ReviewItem[]>([]);
  const [recentRuns, setRecentRuns] = useState<RunRecord[]>([]);
  const [historyLogs, setHistoryLogs] = useState<LogEntry[]>([]);
  const [appConfig, setAppConfig] = useState<PublicAppConfig | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [triggerBusy, setTriggerBusy] = useState<'dry' | 'live' | 'cancel' | null>(null);
  const wasRunningRef = useRef(false);
  const lastObservedRunRef = useRef<string | number | null>(null);

  const loadDashboard = useCallback(
    async (manual = false) => {
      if (manual) setRefreshing(true);
      try {
        const [res, reviewRes, runsRes, logsRes, cfgRes] = await Promise.all([
          api.getDashboard(),
          api.listReview('pending').catch(() => null),
          api.getRuns(8).catch(() => null),
          api.getLogs({ limit: 18 }).catch(() => null),
          api.getConfig().catch(() => null),
        ]);
        setData(res);
        if (reviewRes) {
          setPendingItems(Array.isArray(reviewRes.items) ? reviewRes.items : []);
        }
        if (runsRes) {
          setRecentRuns(Array.isArray(runsRes.items) ? runsRes.items : []);
        }
        if (logsRes) {
          setHistoryLogs(Array.isArray(logsRes.items) ? logsRes.items : []);
        }
        if (cfgRes) {
          setAppConfig(cfgRes);
        }
      } catch (err) {
        toast.error('加载状态总览失败', err instanceof Error ? err.message : undefined);
      } finally {
        setLoading(false);
        setRefreshing(false);
      }
    },
    [toast],
  );

  useEffect(() => {
    void loadDashboard(false);
  }, [loadDashboard]);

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
      void loadDashboard(false);
    }
  }, [liveStatus, loadDashboard]);

  const effectiveStatus = liveStatus ?? data?.status ?? null;
  const isRunning = Boolean(effectiveStatus?.running);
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
      const key =
        item.id > 0
          ? `id:${item.id}`
          : `${item.ts}-${item.module}-${item.message}`;
      byKey.set(key, item);
    }
    return Array.from(byKey.values())
      .sort((a, b) => (a.id > 0 && b.id > 0 ? a.id - b.id : 0))
      .slice(-12);
  }, [historyLogs, liveLogs]);

  const latestLogs = useMemo(() => mergedLogs.slice(-10).reverse(), [mergedLogs]);

  const configuredRoutes = useMemo(() => {
    if (!appConfig) return [];
    const routes: Array<{
      key: string;
      label: string;
      tone: 'neutral' | 'coral' | 'brand';
      path: string;
    }> = [];
    const mixedInbox = appConfig.mixed_inbox?.trim();
    if (mixedInbox) {
      routes.push({
        key: 'mixed',
        label: '混合',
        tone: 'neutral',
        path: mixedInbox,
      });
    }
    const javPath = [appConfig.jav_inbox?.trim(), appConfig.jav_library?.trim()]
      .filter(Boolean)
      .join(' → ');
    if (javPath) {
      routes.push({
        key: 'jav',
        label: '日区',
        tone: 'coral',
        path: javPath,
      });
    }
    const cnPath = [appConfig.cn_inbox?.trim(), appConfig.cn_library?.trim()]
      .filter(Boolean)
      .join(' → ');
    if (cnPath) {
      routes.push({
        key: 'cn',
        label: '国产',
        tone: 'brand',
        path: cnPath,
      });
    }
    return routes;
  }, [appConfig]);

  const topProviders = useMemo(
    () => (appConfig?.metatube?.provider_priority ?? []).filter(Boolean).slice(0, 5),
    [appConfig],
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

  if (loading && !data) {
    return (
      <div className="view" data-testid="overview-page">
        <div className="overview-top-grid">
          <Skeleton style={{ height: '9.5rem', borderRadius: '1.125rem' }} />
          <div className="overview-health-row">
            <Skeleton style={{ height: '9.5rem', borderRadius: '1rem' }} />
            <Skeleton style={{ height: '9.5rem', borderRadius: '1rem' }} />
            <Skeleton style={{ height: '9.5rem', borderRadius: '1rem' }} />
          </div>
        </div>
        <div className="bento-grid-5">
          <Skeleton style={{ height: '6.75rem', borderRadius: '1rem' }} />
          <Skeleton style={{ height: '6.75rem', borderRadius: '1rem' }} />
          <Skeleton style={{ height: '6.75rem', borderRadius: '1rem' }} />
          <Skeleton style={{ height: '6.75rem', borderRadius: '1rem' }} />
          <Skeleton style={{ height: '6.75rem', borderRadius: '1rem' }} />
        </div>
        <div className="overview-bottom-grid">
          <Skeleton style={{ height: '21.25rem', borderRadius: '1rem' }} />
          <Skeleton style={{ height: '21.25rem', borderRadius: '1rem' }} />
        </div>
        <div className="overview-ops-grid">
          <Skeleton style={{ height: '22.5rem', borderRadius: '1rem' }} />
          <Skeleton style={{ height: '22.5rem', borderRadius: '1rem' }} />
          <Skeleton style={{ height: '22.5rem', borderRadius: '1rem' }} />
        </div>
      </div>
    );
  }

  const processed = effectiveStatus?.processed ?? 0;
  const totalItems = effectiveStatus?.total ?? 0;
  const itemPct =
    totalItems > 0
      ? Math.min(100, Math.round((processed / totalItems) * 100))
      : isRunning
        ? 12
        : 0;

  const opsUsed = effectiveStatus?.ops_used ?? 0;
  const maxOps = effectiveStatus?.max_ops ?? 0;
  const opsPct =
    maxOps > 0
      ? Math.min(100, Math.round((opsUsed / maxOps) * 100))
      : opsUsed > 0
        ? 18
        : 0;

  const engineDotClass = isRunning
    ? 'is-running'
    : effectiveStatus?.last_error
      ? 'is-error'
      : effectiveStatus?.configured
        ? 'is-ready'
        : 'is-warn';

  const enginePhaseText = isRunning
    ? phaseLabel(effectiveStatus?.phase ?? '')
    : effectiveStatus?.last_error
      ? '运行异常'
      : effectiveStatus?.configured
        ? '引擎就绪'
        : '待配置';

  const scheduleMeta = effectiveStatus?.scheduler_enabled
    ? `下次 ${formatShortTime(effectiveStatus.next_run_at)}`
    : `上次 ${formatShortTime(effectiveStatus?.last_run_at)}`;

  const storageStatusCls = data?.storage_ok
    ? 'is-ok'
    : effectiveStatus?.configured
      ? 'is-warn'
      : 'is-idle';
  const storageStatusText = data?.storage_ok
    ? '在线'
    : effectiveStatus?.configured
      ? '异常'
      : '未配置';

  const metatubeStatusCls = !effectiveStatus?.metatube_enabled
    ? 'is-idle'
    : data?.metatube_ok
      ? 'is-ok'
      : 'is-error';
  const metatubeStatusText = !effectiveStatus?.metatube_enabled
    ? '未启用'
    : data?.metatube_ok
      ? '在线'
      : '离线';

  const schedStatusCls = isRunning
    ? 'is-running'
    : effectiveStatus?.scheduler_enabled
      ? 'is-ok'
      : 'is-idle';
  const schedStatusText = isRunning
    ? '执行中'
    : effectiveStatus?.scheduler_enabled
      ? '已开启'
      : '手动模式';

  const reviewBase = Math.max(1, totals.total_ingested + totals.pending_review);
  const junkBase = Math.max(1, totals.total_ingested + totals.deleted_junk);
  const javPct =
    totals.total_ingested > 0
      ? Math.min(100, Math.round((totals.jav_ingested / totals.total_ingested) * 100))
      : 0;
  const cnPct =
    totals.total_ingested > 0
      ? Math.min(100, Math.round((totals.cn_ingested / totals.total_ingested) * 100))
      : 0;
  const reviewPct =
    totals.pending_review > 0
      ? Math.min(100, Math.round((totals.pending_review / reviewBase) * 100))
      : 0;
  const recentItems = (data?.recent ?? []).slice(0, 6);

  const daily14d = (data?.daily_14d ?? []).slice(-14);
  const dailyTotals = daily14d.map(
    (d) =>
      Math.max(0, d.jav || 0) +
      Math.max(0, d.cn || 0) +
      Math.max(0, d.review || 0),
  );
  const sum14d = dailyTotals.reduce((acc, n) => acc + n, 0);
  const activeDays = dailyTotals.filter((n) => n > 0).length;
  const peakDay = dailyTotals.length > 0 ? Math.max(...dailyTotals) : 0;

  const mixTotal = totals.jav_ingested + totals.cn_ingested + totals.pending_review;
  const mixJavPct = mixTotal > 0 ? (totals.jav_ingested / mixTotal) * 100 : 0;
  const mixCnPct = mixTotal > 0 ? (totals.cn_ingested / mixTotal) * 100 : 0;
  const mixReviewPct = mixTotal > 0 ? (totals.pending_review / mixTotal) * 100 : 0;

  return (
    <div className="view" data-testid="overview-page">
      {/* 1. 顶部 12 栅格：左 7fr 引擎控制台 + 右 5fr 三项健康状态 */}
      <div className="overview-top-grid">
        <section className="bento-hero" aria-label="整理引擎控制台">
          <div className="kk-bar">
            <div className="kk-bar-group">
              <span className={`engine-status-dot ${engineDotClass}`} aria-hidden="true" />
              <strong style={{ fontSize: '0.9375rem' }}>{enginePhaseText}</strong>
              {isRunning && effectiveStatus?.dry_run ? (
                <Badge variant="warn">干跑</Badge>
              ) : null}
              {effectiveStatus?.backend ? (
                <Badge variant="neutral" className="kk-mono">
                  {effectiveStatus.backend.toUpperCase()}
                </Badge>
              ) : null}
              <span className="kk-bar-meta tabular-nums">{scheduleMeta}</span>
            </div>

            <div className="kk-bar-group">
              <Button
                size="sm"
                variant="secondary"
                loading={triggerBusy === 'dry'}
                disabled={isRunning || triggerBusy !== null}
                onClick={() => void handleQuickRun(true)}
              >
                <TestTube2 size={14} aria-hidden="true" />
                干跑
              </Button>
              <Button
                size="sm"
                variant="primary"
                loading={triggerBusy === 'live'}
                disabled={isRunning || triggerBusy !== null}
                onClick={() => void handleQuickRun(false)}
              >
                <Play size={14} aria-hidden="true" />
                正式整理
              </Button>
              {isRunning ? (
                <Button
                  size="sm"
                  variant="danger"
                  loading={triggerBusy === 'cancel'}
                  disabled={triggerBusy !== null}
                  onClick={() => void handleCancel()}
                >
                  <Square size={13} aria-hidden="true" />
                  中止
                </Button>
              ) : null}
              <Button
                size="sm"
                variant="ghost"
                loading={refreshing}
                disabled={refreshing}
                onClick={() => void loadDashboard(true)}
              >
                <RefreshCw
                  size={14}
                  className={refreshing ? 'kk-spin' : undefined}
                  aria-hidden="true"
                />
                刷新
              </Button>
            </div>
          </div>

          <div className="kk-split-2">
            <div className="kk-stack" style={{ gap: '0.375rem' }}>
              <div className="kk-bar">
                <span className="kk-bar-meta">条目处理进度</span>
                <strong className="kk-bar-meta tabular-nums">
                  {processed} / {totalItems}
                </strong>
              </div>
              <div className="bento-meter" role="progressbar" aria-valuenow={itemPct} aria-valuemin={0} aria-valuemax={100}>
                <div className="bento-meter-fill is-brand" style={{ width: `${itemPct}%` }} />
              </div>
            </div>

            <div className="kk-stack" style={{ gap: '0.375rem' }}>
              <div className="kk-bar">
                <span className="kk-bar-meta">风控操作配额</span>
                <strong className="kk-bar-meta tabular-nums">
                  {opsUsed} / {maxOps > 0 ? maxOps : '∞'}
                </strong>
              </div>
              <div className="bento-meter" role="progressbar" aria-valuenow={opsPct} aria-valuemin={0} aria-valuemax={100}>
                <div
                  className={`bento-meter-fill ${opsPct >= 85 ? 'is-warn' : 'is-ok'}`}
                  style={{ width: `${opsPct}%` }}
                />
              </div>
            </div>
          </div>

          {effectiveStatus?.last_error ? (
            <div className="update-alert" role="alert">
              <span className="kk-bar-group">
                <AlertTriangle size={14} aria-hidden="true" />
                <span>{effectiveStatus.last_error}</span>
              </span>
            </div>
          ) : null}
        </section>

        <section className="overview-health-row" aria-label="服务健康状态">
          <button
            type="button"
            className="bento-tile"
            onClick={() => onNavigate('settings', 'storage')}
          >
            <div className="bento-tile-head" style={{ flexWrap: 'wrap', gap: '0.375rem 0.5rem' }}>
              <div className="kk-bar-group" style={{ gap: '0.4375rem', flexWrap: 'nowrap' }}>
                <IconChip icon={<HardDrive size={15} />} tone="brand" size="md" />
                <h3>存储后端</h3>
              </div>
              <span className={`status-dot-label ${storageStatusCls}`}>
                <span className="status-dot" aria-hidden="true" />
                {storageStatusText}
              </span>
            </div>
            <div className="bento-tile-value tabular-nums" style={{ fontSize: 'clamp(1.125rem, 1.6vw, 1.55rem)' }}>
              {effectiveStatus?.backend ? effectiveStatus.backend.toUpperCase() : '—'}
            </div>
            <div className="bento-tile-foot">
              <span>{effectiveStatus?.configured ? '存储连接' : '前往配置'}</span>
              <ArrowRight size={13} aria-hidden="true" />
            </div>
          </button>

          <button
            type="button"
            className="bento-tile"
            onClick={() => onNavigate('settings', 'metatube')}
          >
            <div className="bento-tile-head" style={{ flexWrap: 'wrap', gap: '0.375rem 0.5rem' }}>
              <div className="kk-bar-group" style={{ gap: '0.4375rem', flexWrap: 'nowrap' }}>
                <IconChip icon={<Server size={15} />} tone="coral" size="md" />
                <h3>MetaTube</h3>
              </div>
              <span className={`status-dot-label ${metatubeStatusCls}`}>
                <span className="status-dot" aria-hidden="true" />
                {metatubeStatusText}
              </span>
            </div>
            <div className="bento-tile-value" style={{ fontSize: 'clamp(1.125rem, 1.6vw, 1.55rem)' }}>
              {metatubeStatusText}
            </div>
            <div className="bento-tile-foot">
              <span>{effectiveStatus?.metatube_enabled ? '刮削服务' : '点击配置'}</span>
              <ArrowRight size={13} aria-hidden="true" />
            </div>
          </button>

          <button
            type="button"
            className="bento-tile"
            onClick={() => onNavigate('settings', 'engine')}
          >
            <div className="bento-tile-head" style={{ flexWrap: 'wrap', gap: '0.375rem 0.5rem' }}>
              <div className="kk-bar-group" style={{ gap: '0.4375rem', flexWrap: 'nowrap' }}>
                <IconChip icon={<Clock size={15} />} tone="ok" size="md" />
                <h3>定时调度</h3>
              </div>
              <span className={`status-dot-label ${schedStatusCls}`}>
                <span className="status-dot" aria-hidden="true" />
                {schedStatusText}
              </span>
            </div>
            <div className="bento-tile-value" style={{ fontSize: 'clamp(1.125rem, 1.6vw, 1.55rem)' }}>
              {effectiveStatus?.scheduler_enabled ? '已开启' : '手动模式'}
            </div>
            <div className="bento-tile-foot">
              <span className="tabular-nums kk-truncate" title={scheduleMeta}>
                {scheduleMeta}
              </span>
              <ArrowRight size={13} aria-hidden="true" />
            </div>
          </button>
        </section>
      </div>

      {/* 2. 中部五项 KPI 统计卡片 */}
      <section className="bento-grid-5" aria-label="核心统计指标">
        <div className="bento-tile">
          <div className="bento-tile-head">
            <h3>总入库</h3>
            <IconChip icon={<FolderCheck size={14} />} tone="ok" size="sm" />
          </div>
          <div className="bento-tile-value tabular-nums">{totals.total_ingested}</div>
          <div className="bento-tile-foot">
            <div className="bento-meter">
              <div
                className="bento-meter-fill is-ok"
                style={{ width: totals.total_ingested > 0 ? '100%' : '0%' }}
              />
            </div>
          </div>
        </div>

        <div className="bento-tile">
          <div className="bento-tile-head">
            <h3>日区 JAV</h3>
            <IconChip icon={<Film size={14} />} tone="coral" size="sm" />
          </div>
          <div className="bento-tile-value tabular-nums">{totals.jav_ingested}</div>
          <div className="bento-tile-foot">
            <div className="bento-meter" style={{ flex: 1 }}>
              <div
                className="bento-meter-fill is-coral"
                style={{
                  width: `${totals.jav_ingested > 0 ? Math.max(8, javPct) : 0}%`,
                }}
              />
            </div>
            <span className="bento-tile-pct">{javPct}%</span>
          </div>
        </div>

        <div className="bento-tile">
          <div className="bento-tile-head">
            <h3>国产</h3>
            <IconChip icon={<Sparkles size={14} />} tone="brand" size="sm" />
          </div>
          <div className="bento-tile-value tabular-nums">{totals.cn_ingested}</div>
          <div className="bento-tile-foot">
            <div className="bento-meter" style={{ flex: 1 }}>
              <div
                className="bento-meter-fill is-brand"
                style={{
                  width: `${totals.cn_ingested > 0 ? Math.max(8, cnPct) : 0}%`,
                }}
              />
            </div>
            <span className="bento-tile-pct">{cnPct}%</span>
          </div>
        </div>

        <button
          type="button"
          className="bento-tile"
          onClick={() => onNavigate('inbox')}
        >
          <div className="bento-tile-head">
            <h3>待确认</h3>
            <IconChip icon={<Inbox size={14} />} tone="warn" size="sm" />
          </div>
          <div className="bento-tile-value tabular-nums">{totals.pending_review}</div>
          <div className="bento-tile-foot">
            <div className="bento-meter" style={{ flex: 1 }}>
              <div
                className="bento-meter-fill is-warn"
                style={{
                  width: `${totals.pending_review > 0 ? Math.max(12, reviewPct) : 0}%`,
                }}
              />
            </div>
            <span className="bento-tile-pct">{reviewPct}%</span>
            <ArrowRight size={12} aria-hidden="true" />
          </div>
        </button>

        <div className="bento-tile">
          <div className="bento-tile-head">
            <h3>清理垃圾</h3>
            <IconChip icon={<Trash2 size={14} />} tone="violet" size="sm" />
          </div>
          <div className="bento-tile-value tabular-nums">{totals.deleted_junk}</div>
          <div className="bento-tile-foot">
            <div className="bento-meter">
              <div
                className="bento-meter-fill is-coral"
                style={{
                  width: `${totals.deleted_junk > 0 ? Math.max(10, Math.round((totals.deleted_junk / junkBase) * 100)) : 0}%`,
                }}
              />
            </div>
          </div>
        </div>
      </section>

      {/* 3. 底部黄金比例：14 天走势 + 最近入库动态与快捷入口 */}
      <section className="overview-bottom-grid" aria-label="入库趋势与最近动态">
        <div className="bento-tile" style={{ minHeight: 0 }}>
          <div className="bento-tile-head" style={{ flexWrap: 'wrap', gap: '0.5rem 0.75rem' }}>
            <div className="kk-bar-group" style={{ gap: '0.625rem' }}>
              <h3>14 天入库走势</h3>
              <div className="chart-summary-pills" aria-label="14 天汇总">
                <span className="chart-summary-pill">14天合计 {sum14d}</span>
                <span className="chart-summary-pill">活跃 {activeDays} 天</span>
                <span className="chart-summary-pill">峰值 {peakDay}</span>
              </div>
            </div>
            <div className="chart-legend" aria-label="图例">
              <span className="chart-legend-item">
                <span className="chart-legend-dot is-jav" aria-hidden="true" />
                日区
              </span>
              <span className="chart-legend-item">
                <span className="chart-legend-dot is-cn" aria-hidden="true" />
                国产
              </span>
              <span className="chart-legend-item">
                <span className="chart-legend-dot is-review" aria-hidden="true" />
                待确认
              </span>
            </div>
          </div>
          <Chart14d items={daily14d} />
        </div>

        <div className="bento-tile" style={{ minHeight: 0 }}>
          <div className="bento-tile-head">
            <h3>最近入库动态</h3>
            <button
              type="button"
              className="text-button"
              onClick={() => onNavigate('history')}
            >
              查看全部
              <ArrowRight size={13} aria-hidden="true" />
            </button>
          </div>

          {recentItems.length === 0 ? (
            <div className="overview-recent-empty">
              <EmptyState
                compact
                icon={<Film size={18} />}
                title="暂无入库动态"
                actions={
                  <Button size="xs" variant="primary" onClick={() => onNavigate('inbox')}>
                    前往待整理
                  </Button>
                }
              />
            </div>
          ) : (
            <div className="overview-recent-list">
              {recentItems.map((item) => {
                const isJav = item.media_type === 'jav';
                const isDry = isTruthyFlag(item.dry_run);
                const title = item.jav_title || item.original_name;

                return (
                  <button
                    key={item.id}
                    type="button"
                    className="bento-recent-item"
                    style={{ width: '100%', textAlign: 'left' }}
                    onClick={() => onNavigate('history')}
                  >
                    {isJav && item.jav_provider && item.jav_id ? (
                      <CoverThumb
                        provider={item.jav_provider}
                        movieId={item.jav_id}
                        kind="thumb"
                        alt={title}
                        fallbackLabel={item.jav_number || 'CN'}
                      />
                    ) : !isJav && item.cover_file ? (
                      <CoverThumb
                        src={buildCnCoverUrl(item.id, item.cover_file)}
                        alt={title}
                        fallbackLabel={item.jav_number || 'CN'}
                      />
                    ) : (
                      <CoverThumb alt={title} fallbackLabel={item.jav_number || 'CN'} />
                    )}

                    <div className="bento-recent-meta">
                      <div className="kk-bar-group" style={{ gap: '0.375rem', flexWrap: 'nowrap' }}>
                        {item.jav_number ? (
                          <Badge variant="coral" className="kk-mono">
                            {item.jav_number}
                          </Badge>
                        ) : null}
                        <strong className="kk-truncate">{title}</strong>
                      </div>
                      <span className="kk-bar-meta tabular-nums">
                        {formatShortTime(item.ts)}
                      </span>
                    </div>

                    <Badge variant={isDry ? 'warn' : actionBadgeVariant(item.action)}>
                      {isDry ? '干跑' : actionLabel(item.action)}
                    </Badge>
                  </button>
                );
              })}
            </div>
          )}

          <div className="overview-quick-footer">
            <div className="kk-stack" style={{ gap: '0.375rem' }}>
              <div className="overview-mix-legend">
                <span className="chart-legend-item">
                  <span className="chart-legend-dot is-jav" aria-hidden="true" />
                  日区 {totals.jav_ingested}
                </span>
                <span className="chart-legend-item">
                  <span className="chart-legend-dot is-cn" aria-hidden="true" />
                  国产 {totals.cn_ingested}
                </span>
                <span className="chart-legend-item">
                  <span className="chart-legend-dot is-review" aria-hidden="true" />
                  待确认 {totals.pending_review}
                </span>
              </div>
              <div className="overview-mix-track" aria-hidden="true">
                {mixTotal > 0 ? (
                  <>
                    {totals.jav_ingested > 0 ? (
                      <span className="overview-mix-seg is-jav" style={{ width: `${mixJavPct}%` }} />
                    ) : null}
                    {totals.cn_ingested > 0 ? (
                      <span className="overview-mix-seg is-cn" style={{ width: `${mixCnPct}%` }} />
                    ) : null}
                    {totals.pending_review > 0 ? (
                      <span className="overview-mix-seg is-review" style={{ width: `${mixReviewPct}%` }} />
                    ) : null}
                  </>
                ) : null}
              </div>
            </div>

            <div className="overview-quick-actions">
              <button
                type="button"
                className="overview-quick-btn"
                onClick={() => onNavigate('inbox')}
              >
                <span className="kk-bar-group" style={{ gap: '0.375rem', minWidth: 0, flexWrap: 'nowrap' }}>
                  <Inbox size={14} aria-hidden="true" />
                  <span className="kk-truncate">待整理</span>
                </span>
                <Badge variant={totals.pending_review > 0 ? 'warn' : 'neutral'} className="tabular-nums">
                  {totals.pending_review}
                </Badge>
              </button>
              <button
                type="button"
                className="overview-quick-btn"
                onClick={() => onNavigate('sandbox')}
              >
                <span className="kk-bar-group" style={{ gap: '0.375rem', minWidth: 0, flexWrap: 'nowrap' }}>
                  <FlaskConical size={14} aria-hidden="true" />
                  <span className="kk-truncate">规则沙盒</span>
                </span>
                <ArrowRight size={13} className="muted" aria-hidden="true" />
              </button>
              <button
                type="button"
                className="overview-quick-btn"
                onClick={() => onNavigate('logs')}
              >
                <span className="kk-bar-group" style={{ gap: '0.375rem', minWidth: 0, flexWrap: 'nowrap' }}>
                  <ScrollText size={14} aria-hidden="true" />
                  <span className="kk-truncate">运行日志</span>
                </span>
                <ArrowRight size={13} className="muted" aria-hidden="true" />
              </button>
            </div>
          </div>
        </div>
      </section>

      {/* 4. 实战运维面板：待整理队列 + 近期任务批次 + 实时引擎日志与管线路由 */}
      <section
        className="overview-ops-grid"
        data-testid="overview-ops-grid"
        aria-label="实战运维面板"
      >
        <div className="bento-tile overview-ops-card">
          <div className="bento-tile-head">
            <div className="kk-bar-group" style={{ gap: '0.5rem', flexWrap: 'nowrap' }}>
              <IconChip icon={<Inbox size={14} />} tone="warn" size="sm" />
              <h3>待整理队列</h3>
              <Badge variant="warn" className="tabular-nums">
                {pendingItems.length}
              </Badge>
            </div>
            <button
              type="button"
              className="text-button"
              onClick={() => onNavigate('inbox')}
            >
              进入工作台
              <ArrowRight size={13} aria-hidden="true" />
            </button>
          </div>

          <div className="overview-ops-scroll">
            {pendingItems.length === 0 ? (
              <div className="overview-recent-empty">
                <EmptyState
                  compact
                  icon={<Inbox size={18} />}
                  title="暂无待确认条目"
                  actions={
                    <Button size="xs" variant="primary" onClick={() => onNavigate('inbox')}>
                      前往待整理
                    </Button>
                  }
                />
              </div>
            ) : (
              pendingItems.slice(0, 6).map((item) => {
                const norm = normalizeReviewItem(item);
                const isJav = norm.effectiveType === 'jav';
                const title = norm.movie?.title || item.source_name;
                return (
                  <button
                    key={item.id}
                    type="button"
                    className="bento-recent-item"
                    style={{ width: '100%', textAlign: 'left' }}
                    onClick={() => onNavigate('inbox')}
                  >
                    <IconChip
                      icon={isJav ? <Film size={14} /> : <Sparkles size={14} />}
                      tone={isJav ? 'coral' : 'brand'}
                      size="sm"
                    />
                    <div className="bento-recent-meta">
                      <div className="kk-bar-group" style={{ gap: '0.375rem', flexWrap: 'nowrap' }}>
                        <Badge variant={isJav ? 'coral-solid' : 'brand-solid'}>
                          {isJav ? '日区' : '国产'}
                        </Badge>
                        {norm.effectiveNumber ? (
                          <Badge variant="coral" className="kk-mono">
                            {norm.effectiveNumber}
                          </Badge>
                        ) : null}
                        <strong className="kk-truncate" title={title}>
                          {title}
                        </strong>
                      </div>
                      <span
                        className="kk-bar-meta kk-truncate"
                        title={item.reason || item.source_name}
                      >
                        {item.reason || item.source_name}
                      </span>
                    </div>
                    <ArrowRight size={13} className="muted" style={{ flexShrink: 0 }} aria-hidden="true" />
                  </button>
                );
              })
            )}
          </div>
        </div>

        <div className="bento-tile overview-ops-card">
          <div className="bento-tile-head">
            <div className="kk-bar-group" style={{ gap: '0.5rem', flexWrap: 'nowrap' }}>
              <IconChip icon={<HistoryIcon size={14} />} tone="brand" size="sm" />
              <h3>近期任务批次</h3>
              <Badge variant="neutral" className="tabular-nums">
                {recentRuns.length}
              </Badge>
            </div>
            <button
              type="button"
              className="text-button"
              onClick={() => onNavigate('logs', 'runs')}
            >
              查看日志
              <ArrowRight size={13} aria-hidden="true" />
            </button>
          </div>

          <div className="overview-ops-scroll">
            {recentRuns.length === 0 ? (
              <div className="overview-recent-empty">
                <EmptyState
                  compact
                  icon={<Activity size={18} />}
                  title="暂无任务批次"
                />
              </div>
            ) : (
              recentRuns.slice(0, 6).map((run) => {
                const isDry = run.mode === 'dry_run';
                const [stText, stDot] =
                  RUN_STATUS_META[(run.status || '').toLowerCase()] ?? [
                    run.status || '未知',
                    'is-warn',
                  ];
                return (
                  <button
                    key={run.id}
                    type="button"
                    className="bento-recent-item"
                    style={{
                      width: '100%',
                      textAlign: 'left',
                      flexDirection: 'column',
                      alignItems: 'stretch',
                      gap: '0.375rem',
                    }}
                    onClick={() => onNavigate('logs', 'runs')}
                  >
                    <div className="kk-bar">
                      <div className="kk-bar-group" style={{ gap: '0.375rem', flexWrap: 'nowrap' }}>
                        <strong className="kk-mono tabular-nums">#{run.id}</strong>
                        <Badge variant={isDry ? 'warn' : 'brand'}>
                          {isDry ? 'Dry-Run' : '正式'}
                        </Badge>
                        <span className="kk-health-chip">
                          <span className={`kk-health-dot ${stDot}`} aria-hidden="true" />
                          {stText}
                        </span>
                      </div>
                      <span className="kk-bar-meta tabular-nums">
                        {formatShortTime(run.started_at)} · {formatDuration(run.started_at, run.finished_at)}
                      </span>
                    </div>
                    <div className="kk-bar-group tabular-nums" style={{ gap: '0.3125rem' }}>
                      <Badge variant="coral">JAV {run.jav_count}</Badge>
                      <Badge variant="brand">CN {run.cn_count}</Badge>
                      <Badge variant={run.review_count > 0 ? 'warn' : 'neutral'}>
                        待确认 {run.review_count}
                      </Badge>
                      <Badge variant="neutral">ops {run.ops_used}</Badge>
                    </div>
                  </button>
                );
              })
            )}
          </div>
        </div>

        <div className="bento-tile overview-ops-card">
          <div className="bento-tile-head">
            <div className="kk-bar-group" style={{ gap: '0.5rem', flexWrap: 'nowrap' }}>
              <IconChip icon={<ScrollText size={14} />} tone="brand" size="sm" />
              <h3>实时引擎日志 & 管线路由</h3>
            </div>
            <span className="kk-health-chip">
              <span
                className={`kk-health-dot ${sseConnected ? (isRunning ? 'is-running' : 'is-ok') : 'is-error'}`}
                aria-hidden="true"
              />
              <span>{sseConnected ? 'SSE 在线' : 'SSE 重连'}</span>
            </span>
          </div>

          <div className="overview-ops-scroll">
            {latestLogs.length === 0 ? (
              <div className="overview-recent-empty">
                <EmptyState compact icon={<ScrollText size={18} />} title="暂无引擎日志" />
              </div>
            ) : (
              latestLogs.map((entry, idx) => {
                const lvl = normLogLevel(entry.level);
                return (
                  <div
                    key={entry.id > 0 ? `id-${entry.id}` : `log-${entry.ts}-${idx}`}
                    className={`overview-mini-log ${logEntryClass(lvl)}`}
                  >
                    <time
                      className="muted kk-mono tabular-nums"
                      dateTime={String(entry.ts)}
                      title={formatTimestamp(entry.ts)}
                    >
                      {formatClockTime(entry.ts)}
                    </time>
                    <Badge variant={logBadgeVariant(lvl)}>{lvl}</Badge>
                    <span
                      className="kk-truncate"
                      title={entry.module ? `[${entry.module}] ${entry.message}` : entry.message}
                    >
                      {entry.message}
                    </span>
                  </div>
                );
              })
            )}
          </div>

          <div className="overview-pipeline-strip">
            {configuredRoutes.length > 0 ? (
              <div className="kk-stack" style={{ gap: '0.375rem' }}>
                {configuredRoutes.map((route) => (
                  <div
                    key={route.key}
                    className="overview-route-pill"
                    title={`${route.label} → ${route.path}`}
                  >
                    <Badge variant={route.tone}>{route.label}</Badge>
                    <ArrowRight size={11} className="muted" style={{ flexShrink: 0 }} aria-hidden="true" />
                    <span className="kk-truncate kk-mono muted">{route.path}</span>
                  </div>
                ))}
              </div>
            ) : (
              <div className="overview-route-pill">
                <span className="kk-bar-meta">暂未配置路径映射</span>
                <div className="kk-bar-spacer" />
                <button
                  type="button"
                  className="text-button"
                  onClick={() => onNavigate('settings', 'storage')}
                >
                  前往配置
                  <ArrowRight size={12} aria-hidden="true" />
                </button>
              </div>
            )}

            {topProviders.length > 0 ? (
              <div className="kk-bar-group" style={{ gap: '0.3125rem' }}>
                <span className="kk-bar-meta">刮削源</span>
                {topProviders.map((provider, idx) => (
                  <Badge key={`${provider}-${idx}`} variant={idx === 0 ? 'brand' : 'neutral'}>
                    {provider}
                  </Badge>
                ))}
              </div>
            ) : null}
          </div>
        </div>
      </section>
    </div>
  );
}

function Chart14d({ items }: { items: DailyStat[] }) {
  function niceScaleMax(rawMax: number): number {
    if (rawMax <= 4) return 4;
    if (rawMax <= 8) return 8;
    if (rawMax <= 10) return 10;
    return Math.ceil(rawMax / 4) * 4;
  }

  if (!items || items.length === 0) {
    return (
      <div className="overview-recent-empty" style={{ flex: 1 }}>
        <EmptyState
          compact
          icon={<Film size={18} />}
          title="暂无 14 天走势数据"
        />
      </div>
    );
  }

  const series = items.slice(-14);
  const rawMax = Math.max(
    0,
    ...series.map(
      (d) =>
        Math.max(0, d.jav || 0) +
        Math.max(0, d.cn || 0) +
        Math.max(0, d.review || 0),
    ),
  );
  const scaleMax = niceScaleMax(rawMax);
  const yTicks = [scaleMax, Math.round(scaleMax / 2), 0];

  return (
    <div
      className="chart-14d"
      role="img"
      aria-label="14 天入库走势柱状图"
    >
      <div className="chart-14d-frame">
        <div className="chart-yaxis" aria-hidden="true">
          {yTicks.map((tick, idx) => (
            <span key={`${idx}-${tick}`}>{tick}</span>
          ))}
        </div>
        <div className="chart-plot">
          {series.map((day) => {
            const jav = Math.max(0, day.jav || 0);
            const cn = Math.max(0, day.cn || 0);
            const review = Math.max(0, day.review || 0);
            const total = jav + cn + review;
            const shortDate = formatShortDate(day.date);

            return (
              <div
                key={day.date}
                className="chart-col"
                title={`${shortDate} · 日区 ${jav} · 国产 ${cn} · 待确认 ${review}`}
              >
                <span className="chart-bar-val">
                  {total > 0 ? total : '\u00A0'}
                </span>
                <div className="chart-bars">
                  {total === 0 ? (
                    <span className="chart-empty-bar" aria-hidden="true" />
                  ) : (
                    <>
                      {review > 0 ? (
                        <span
                          className="chart-seg is-review"
                          style={{
                            height: `${(review / scaleMax) * 100}%`,
                            minHeight: 3,
                          }}
                        />
                      ) : null}
                      {cn > 0 ? (
                        <span
                          className="chart-seg is-cn"
                          style={{
                            height: `${(cn / scaleMax) * 100}%`,
                            minHeight: 3,
                          }}
                        />
                      ) : null}
                      {jav > 0 ? (
                        <span
                          className="chart-seg is-jav"
                          style={{
                            height: `${(jav / scaleMax) * 100}%`,
                            minHeight: 3,
                          }}
                        />
                      ) : null}
                    </>
                  )}
                </div>
                <span className="chart-date tabular-nums">{shortDate}</span>
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}
