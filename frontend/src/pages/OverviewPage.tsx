import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Activity,
  ArrowRight,
  CheckCircle2,
  Clapperboard,
  Download,
  Inbox,
  Play,
  Sparkles,
  Square,
  Stethoscope,
  TestTube2,
} from 'lucide-react';
import { MediaCover } from '../components/HistoryDetailDrawer';
import {
  isOfflineTaskActive,
  normalizeOfflineStatus,
  taskProgressPct,
} from '../components/OfflineAddModal';
import { useToast } from '../components/Toast';
import {
  Badge,
  Button,
  Callout,
  ConfirmDialog,
  EmptyState,
  InlineRow,
  PageHeader,
  Panel,
  ProgressBar,
  Skeleton,
  StatusDot,
  type BadgeVariant,
} from '../components/ui';
import { api } from '../lib/api';
import {
  formatBytes,
  formatShortTime,
  normalizeReviewItem,
  phaseLabel,
} from '../lib/format';
import type {
  DailyStat,
  DashboardResponse,
  DiagnosticsResult,
  HistoryItem,
  LibrarySummary,
  LogEntry,
  NavPage,
  OfflineListResponse,
  OfflineTask,
  ReviewItem,
  StorageBucket,
  SystemStatus,
} from '../types/api';
import { TypeBadge } from './inbox/shared';

export interface OverviewPageProps {
  status: SystemStatus | null;
  liveLogs?: LogEntry[];
  sseConnected?: boolean;
  dupCount?: number;
  deadlinkCount?: number;
  embyPendingCount?: number;
  learnCount?: number;
  offlineRefreshNonce?: number;
  onNavigate: (page: NavPage, subTab?: string) => void;
  onTriggerRun: (dryRun: boolean) => Promise<void>;
  onCancelRun: () => Promise<void>;
  /** 跳转媒体库并聚焦某条入库记录 / 按演员筛选 */
  onOpenLibrary?: (opts: { actor?: string; focusId?: number }) => void;
  /** 跳转待整理并选中某条待确认项 */
  onOpenReview?: (reviewId: number) => void;
  /** 待确认数量变化（入库后同步侧栏角标） */
  onPendingCountChange?: (count: number) => void;
  /** 离线活跃任务数量变化（同步侧栏角标） */
  onOfflineCountChange?: (count: number) => void;
  /** 命令面板「全链路体检」触发：进入页面后自动执行一次体检 */
  autoDiagnose?: boolean;
  onAutoDiagnoseHandled?: () => void;
}

interface ConnCell {
  key: string;
  label: string;
  badge: string;
  variant: BadgeVariant;
  detail: string;
  onAction?: () => void;
}

const DEFAULT_LEDGER_BUCKETS: StorageBucket[] = [
  { key: 'jav_4k', label: '日区 4K', count: 0, total_bytes: 0 },
  { key: 'jav_hd', label: '日区 HD', count: 0, total_bytes: 0 },
  { key: 'cn_4k', label: '国产 4K', count: 0, total_bytes: 0 },
  { key: 'cn_hd', label: '国产 HD', count: 0, total_bytes: 0 },
];

const LEDGER_CLASS_MAP: Record<string, string> = {
  jav_4k: 'is-jav-4k',
  jav_hd: 'is-jav-hd',
  cn_4k: 'is-cn-4k',
  cn_hd: 'is-cn-hd',
};

function reviewSize(item: ReviewItem): string {
  const total = normalizeReviewItem(item).files.reduce(
    (sum, f) => sum + (f.size ?? 0),
    0,
  );
  return total > 0 ? formatBytes(total) : '';
}

function niceScaleMax(rawMax: number): number {
  if (rawMax <= 4) return 4;
  if (rawMax <= 8) return 8;
  if (rawMax <= 12) return 12;
  return Math.ceil(rawMax / 4) * 4;
}

function formatShortDate(raw: string): string {
  const clean = raw.trim();
  if (/^\d{4}-\d{2}-\d{2}$/.test(clean)) {
    return `${clean.slice(5, 7)}/${clean.slice(8, 10)}`;
  }
  return clean;
}

function buildConnectivityCells(
  status: SystemStatus | null,
  data: DashboardResponse,
  diag: DiagnosticsResult | null,
  diagBusy: boolean,
  diagError: string,
  sseConnected: boolean,
  backendLabel: string,
  metatubeEnabled: boolean,
  onOpenStorage: () => void,
  onRunDiagnostics: () => void,
): ConnCell[] {
  const storageCell = (): ConnCell => {
    if (diagBusy) {
      return {
        key: 'storage',
        label: '存储后端',
        badge: '探测中',
        variant: 'neutral',
        detail: `${backendLabel} 检测中`,
      };
    }
    if (diag) {
      return {
        key: 'storage',
        label: '存储后端',
        badge: diag.storage.ok ? '在线' : '异常',
        variant: diag.storage.ok ? 'ok' : 'danger',
        detail: diag.storage.ok
          ? `${backendLabel} · ${diag.storage.latency_ms} ms`
          : diag.storage.message || `${backendLabel} 连接失败`,
      };
    }
    if (!status?.configured) {
      return {
        key: 'storage',
        label: '存储后端',
        badge: '未配置',
        variant: 'warn',
        detail: '配置存储 →',
        onAction: onOpenStorage,
      };
    }
    return {
      key: 'storage',
      label: '存储后端',
      badge: data.storage_ok ? '在线' : '离线',
      variant: data.storage_ok ? 'ok' : 'danger',
      detail: `${backendLabel} · ${data.storage_ok ? '连接正常' : '连接异常'}`,
    };
  };

  const metatubeCell = (): ConnCell => {
    if (!metatubeEnabled) {
      return { key: 'metatube', label: 'MetaTube', badge: '未启用', variant: 'neutral', detail: '本地规则模式' };
    }
    if (diagBusy) {
      return { key: 'metatube', label: 'MetaTube', badge: '探测中', variant: 'neutral', detail: '检测刮削服务' };
    }
    if (diag) {
      if (!diag.metatube_service.ok) {
        return {
          key: 'metatube',
          label: 'MetaTube',
          badge: '离线',
          variant: 'danger',
          detail: diag.metatube_service.message || '服务不可达',
        };
      }
      if (!diag.metatube_scrape.ok) {
        return {
          key: 'metatube',
          label: 'MetaTube',
          badge: '受限',
          variant: 'warn',
          detail: `${diag.metatube_service.providers_count} 个源`,
        };
      }
      return {
        key: 'metatube',
        label: 'MetaTube',
        badge: '在线',
        variant: 'ok',
        detail: `${diag.metatube_service.providers_count} 个源 · ${diag.metatube_service.latency_ms} ms`,
      };
    }
    return {
      key: 'metatube',
      label: 'MetaTube',
      badge: data.metatube_ok ? '在线' : '离线',
      variant: data.metatube_ok ? 'ok' : 'danger',
      detail: data.metatube_ok ? '服务可达' : '服务离线',
    };
  };

  const diagOk = Boolean(
    diag &&
      diag.storage.ok &&
      (!metatubeEnabled || (diag.metatube_service.ok && diag.metatube_scrape.ok)) &&
      diag.ffmpeg.ok,
  );
  const diagCell: ConnCell = diagBusy
    ? { key: 'diag', label: '链路体检', badge: '体检中', variant: 'brand', detail: '校验全链路依赖' }
    : diag
      ? {
          key: 'diag',
          label: '链路体检',
          badge: diagOk ? '通过' : '异常',
          variant: diagOk ? 'ok' : 'warn',
          detail: `${formatShortTime(diag.checked_at)} · FFmpeg ${diag.ffmpeg.ok ? '就绪' : '缺失'}`,
        }
      : diagError
        ? { key: 'diag', label: '链路体检', badge: '失败', variant: 'danger', detail: diagError }
        : {
            key: 'diag',
            label: '链路体检',
            badge: '待检测',
            variant: 'neutral',
            detail: '立即检测 →',
            onAction: onRunDiagnostics,
          };

  return [
    storageCell(),
    metatubeCell(),
    {
      key: 'sse',
      label: '实时事件流',
      badge: sseConnected ? '已连接' : '轮询',
      variant: sseConnected ? 'ok' : 'warn',
      detail: sseConnected ? 'SSE 实时同步' : '8s 定时同步',
    },
    diagCell,
  ];
}

function EngineControlBar({
  status,
  triggerBusy,
  onDryRun,
  onLiveConfirm,
  onCancelRun,
}: {
  status: SystemStatus | null;
  triggerBusy: 'dry' | 'live' | 'cancel' | null;
  onDryRun: () => void;
  onLiveConfirm: () => void;
  onCancelRun: () => void;
}) {
  const isRunning = Boolean(status?.running);
  const processed = status?.processed ?? 0;
  const totalItems = status?.total ?? 0;
  const opsUsed = status?.ops_used ?? 0;
  const maxOps = status?.max_ops ?? 0;
  const itemPct =
    totalItems > 0 ? Math.min(100, Math.round((processed / totalItems) * 100)) : isRunning ? 8 : 0;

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

  return (
    <section
      className="panel overview-engine-bar"
      data-testid="overview-engine-bar"
      aria-label="引擎状态与控制"
    >
      <div className="overview-engine-row">
        <div className="overview-engine-status">
          <StatusDot tone={engineTone} live={isRunning} />
          <span className="overview-engine-title">{engineTitle}</span>
          <Badge variant={status?.dry_run ? 'warn' : 'ok'}>
            {status?.dry_run ? '干跑' : '正式'}
          </Badge>
          <Badge variant={status?.scheduler_enabled ? 'brand' : 'neutral'}>
            {status?.scheduler_enabled ? '定时' : '手动'}
          </Badge>
          <span className="t-meta mono tnum">
            上次 {formatShortTime(status?.last_run_at)} · 配额 {opsUsed}/{maxOps > 0 ? maxOps : '∞'}
          </span>
        </div>

        {isRunning ? (
          <div className="overview-engine-progress">
            <ProgressBar value={itemPct} tone="accent" minVisible ariaLabel="整理进度" />
            <span className="t-meta mono tnum">
              {processed}/{totalItems}
            </span>
          </div>
        ) : null}

        <div className="overview-engine-actions">
          {isRunning ? (
            <Button
              size="sm"
              variant="danger"
              loading={triggerBusy === 'cancel'}
              disabled={triggerBusy !== null}
              data-testid="overview-cancel-run"
              onClick={onCancelRun}
            >
              <Square size={13} aria-hidden="true" />
              安全中止
            </Button>
          ) : (
            <>
              <Button
                size="sm"
                loading={triggerBusy === 'dry'}
                disabled={triggerBusy !== null}
                data-testid="overview-dry-run"
                onClick={onDryRun}
              >
                <TestTube2 size={13} aria-hidden="true" />
                干跑预览
              </Button>
              <Button
                size="sm"
                variant="primary"
                loading={triggerBusy === 'live'}
                disabled={triggerBusy !== null}
                data-testid="overview-live-run"
                onClick={onLiveConfirm}
              >
                <Play size={13} aria-hidden="true" />
                立即整理
              </Button>
            </>
          )}
        </div>
      </div>
      {status?.last_error ? (
        <div className="u-px-5 u-py-2 u-border-t">
          <Callout tone="danger" role="alert">
            {status.last_error}
          </Callout>
        </div>
      ) : null}
    </section>
  );
}

function TrendSvgChart({ items }: { items: DailyStat[] }) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const series = items.slice(-14);
  const padded: Array<DailyStat | null> = [
    ...Array.from({ length: Math.max(0, 14 - series.length) }, () => null),
    ...series,
  ];
  const totals = padded.map((d) =>
    d ? Math.max(0, d.jav || 0) + Math.max(0, d.cn || 0) + Math.max(0, d.review || 0) : 0,
  );
  const scaleMax = niceScaleMax(Math.max(0, ...totals));

  const [vbW, vbH, padL, padR, padT, padB] = [560, 160, 28, 8, 12, 24];
  const plotW = vbW - padL - padR;
  const plotH = vbH - padT - padB;
  const slotW = plotW / 14;
  const barW = Math.min(20, slotW * 0.56);
  const baseY = padT + plotH;
  const hovered = hoverIdx !== null ? padded[hoverIdx] : null;

  return (
    <div className="overview-trend-wrap">
      <div className="overview-trend-meta t-meta tnum" aria-live="polite">
        {hovered ? (
          <span>
            {formatShortDate(hovered.date)} · 日区 {hovered.jav || 0} · 国产{' '}
            {hovered.cn || 0} · 待确认 {hovered.review || 0}
          </span>
        ) : (
          <span>
            日区 {series.reduce((s, d) => s + (d.jav || 0), 0)} · 国产{' '}
            {series.reduce((s, d) => s + (d.cn || 0), 0)} · 待确认{' '}
            {series.reduce((s, d) => s + (d.review || 0), 0)}
          </span>
        )}
      </div>
      <svg
        viewBox={`0 0 ${vbW} ${vbH}`}
        className="overview-trend-svg"
        role="img"
        aria-label="最近 14 日入库趋势图"
        onMouseLeave={() => setHoverIdx(null)}
      >
        {[0, 0.5, 1].map((ratio) => {
          const y = baseY - plotH * ratio;
          return (
            <g key={ratio}>
              <line
                x1={padL}
                y1={y}
                x2={vbW - padR}
                y2={y}
                stroke="var(--line-soft)"
                strokeDasharray={ratio === 0 ? undefined : '3 3'}
                strokeWidth={1}
              />
              <text x={padL - 5} y={y + 4} textAnchor="end" className="overview-svg-axis">
                {Math.round(scaleMax * ratio)}
              </text>
            </g>
          );
        })}

        {padded.map((d, i) => {
          const xCenter = padL + i * slotW + slotW / 2;
          const x = xCenter - barW / 2;
          const jav = d ? Math.max(0, d.jav || 0) : 0;
          const cn = d ? Math.max(0, d.cn || 0) : 0;
          const review = d ? Math.max(0, d.review || 0) : 0;
          const tot = jav + cn + review;
          const [hJav, hCn, hReview] = [
            (jav / scaleMax) * plotH,
            (cn / scaleMax) * plotH,
            (review / scaleMax) * plotH,
          ];
          const yJav = baseY - hJav;
          const yCn = yJav - hCn;
          const yReview = yCn - hReview;
          const showLabel = Boolean(d) && (i % 2 === 0 || i === 13);

          return (
            <g
              key={d ? d.date : `empty-${i}`}
              className="overview-svg-col"
              onMouseEnter={() => setHoverIdx(i)}
            >
              <title>
                {d ? `${formatShortDate(d.date)}: 日区 ${jav} · 国产 ${cn} · 待确认 ${review}` : ''}
              </title>
              <rect
                x={padL + i * slotW}
                y={padT}
                width={slotW}
                height={plotH}
                fill={hoverIdx === i ? 'var(--surface-3)' : 'transparent'}
                rx={4}
              />
              {tot === 0 ? (
                <rect x={x} y={baseY - 2} width={barW} height={2} rx={1} fill="var(--line)" />
              ) : (
                <>
                  {jav > 0 ? <rect x={x} y={yJav} width={barW} height={Math.max(2, hJav)} rx={2} fill="var(--jav)" /> : null}
                  {cn > 0 ? <rect x={x} y={yCn} width={barW} height={Math.max(2, hCn)} rx={2} fill="var(--cn)" /> : null}
                  {review > 0 ? <rect x={x} y={yReview} width={barW} height={Math.max(2, hReview)} rx={2} fill="var(--warn)" /> : null}
                </>
              )}
              {showLabel && d ? (
                <text x={xCenter} y={vbH - 6} textAnchor="middle" className="overview-svg-axis">
                  {formatShortDate(d.date)}
                </text>
              ) : null}
            </g>
          );
        })}
      </svg>
    </div>
  );
}

function StorageLedgerPanel({
  buckets,
  totalBytes,
}: {
  buckets: StorageBucket[];
  totalBytes?: number;
}) {
  const bytesTotal = buckets.reduce((s, b) => s + Math.max(0, b.total_bytes || 0), 0);
  const countsTotal = buckets.reduce((s, b) => s + Math.max(0, b.count || 0), 0);
  const useBytes = bytesTotal > 0;
  const denominator = useBytes ? bytesTotal : countsTotal;

  return (
    <Panel
      title="空间账本"
      badge={totalBytes ? <span className="badge mono tnum">{formatBytes(totalBytes)}</span> : undefined}
    >
      <div className="ledger-wrap" data-testid="overview-storage-ledger">
        <div className="ledger-bar" role="img" aria-label="媒体库空间分布">
          {denominator > 0 ? (
            buckets.map((bucket) => {
              const weight = useBytes
                ? Math.max(0, bucket.total_bytes || 0)
                : Math.max(0, bucket.count || 0);
              if (weight <= 0) return null;
              const cls = LEDGER_CLASS_MAP[bucket.key] ?? 'is-jav-4k';
              return (
                <div
                  key={bucket.key}
                  className={`ledger-seg ${cls}`}
                  style={{ flexGrow: weight }}
                  title={`${bucket.label}: ${bucket.count} 部 · ${formatBytes(bucket.total_bytes)}`}
                />
              );
            })
          ) : (
            <div className="ledger-bar-empty" />
          )}
        </div>

        <div className="ledger-legend">
          {buckets.map((bucket) => {
            const weight = useBytes
              ? Math.max(0, bucket.total_bytes || 0)
              : Math.max(0, bucket.count || 0);
            const share = denominator > 0 ? Math.round((weight / denominator) * 100) : 0;
            const cls = LEDGER_CLASS_MAP[bucket.key] ?? 'is-jav-4k';
            return (
              <div key={bucket.key} className="ledger-item">
                <span className={`ledger-dot ${cls}`} aria-hidden="true" />
                <span className="ledger-label">{bucket.label}</span>
                <span className="ledger-stat tnum">
                  {bucket.count} 部 · {formatBytes(bucket.total_bytes)} · {share}%
                </span>
              </div>
            );
          })}
        </div>
      </div>
    </Panel>
  );
}

function OfflineMonitorPanel({
  offlineData,
  tasks,
  onNavigate,
}: {
  offlineData: OfflineListResponse | null;
  tasks: OfflineTask[];
  onNavigate: (page: NavPage, subTab?: string) => void;
}) {
  const rank = { running: 0, failed: 1, done: 2 } as const;
  const monitorTasks = [...tasks]
    .sort(
      (a, b) =>
        rank[normalizeOfflineStatus(a)] - rank[normalizeOfflineStatus(b)] ||
        (b.update_time || 0) - (a.update_time || 0),
    )
    .slice(0, 4);
  const quotaKnown = typeof offlineData?.quota_total === 'number' && offlineData.quota_total > 0;

  return (
    <Panel
      title="离线监控"
      badge={
        offlineData?.configured && offlineData.supported ? (
          <span className="badge mono tnum">{tasks.length}</span>
        ) : undefined
      }
      actions={
        <Button
          size="sm"
          variant="ghost"
          data-testid="overview-offline-manage"
          onClick={() => onNavigate('offline')}
        >
          管理
          <ArrowRight size={13} aria-hidden="true" />
        </Button>
      }
      flush
    >
      <div data-testid="overview-offline-panel">
        {!offlineData ? (
          <div className="panel-body">
            <Skeleton size="row" width="full" />
            <Skeleton size="row" width="80" />
          </div>
        ) : !offlineData.configured ? (
          <div className="u-p-4">
            <EmptyState
              compact
              icon={<Download size={18} />}
              title="尚未配置存储"
              actions={
                <Button size="sm" onClick={() => onNavigate('settings', 'storage')}>
                  存储设置
                </Button>
              }
            />
          </div>
        ) : !offlineData.supported ? (
          <div className="u-p-4">
            <EmptyState compact icon={<Download size={18} />} title="当前后端不支持离线任务" />
          </div>
        ) : (
          <>
            {quotaKnown ? (
              <div className="overview-offline-quota t-meta tnum">
                <span>月配额</span>
                <span className="mono u-fw-semibold u-ink">
                  {offlineData.quota_remain ?? 0} / {offlineData.quota_total}
                </span>
              </div>
            ) : null}
            {monitorTasks.length === 0 ? (
              <div className="u-p-4">
                <EmptyState compact icon={<Download size={18} />} title="暂无离线任务" />
              </div>
            ) : (
              <div className="list">
                {monitorTasks.map((task) => {
                  const st = normalizeOfflineStatus(task);
                  const pct = taskProgressPct(task);
                  const variant: BadgeVariant = st === 'done' ? 'ok' : st === 'failed' ? 'danger' : 'brand';
                  const tone = st === 'done' ? 'ok' : st === 'failed' ? 'danger' : 'accent';
                  const label = st === 'done' ? '已完成' : st === 'failed' ? '失败' : '进行中';
                  const title = task.name || task.url || task.info_hash;
                  return (
                    <button
                      key={task.info_hash || title}
                      type="button"
                      className="row overview-offline-row"
                      onClick={() => onNavigate('offline')}
                    >
                      <div className="overview-offline-main">
                        <InlineRow justify="between" gap="2">
                          <InlineRow gap="2" className="u-min-w-0">
                            <Badge variant={variant}>{label}</Badge>
                            <span className="t-item trunc" title={title}>
                              {title}
                            </span>
                          </InlineRow>
                          <span className="t-meta mono tnum u-shrink-0">{pct}%</span>
                        </InlineRow>
                        <InlineRow gap="2">
                          <ProgressBar value={pct} tone={tone} ariaLabel={`${title} 进度 ${pct}%`} />
                          <span className="t-meta mono tnum u-nowrap u-shrink-0">
                            {formatBytes(task.size)}
                          </span>
                        </InlineRow>
                      </div>
                    </button>
                  );
                })}
              </div>
            )}
          </>
        )}
      </div>
    </Panel>
  );
}

export function OverviewPage({
  status: liveStatus,
  sseConnected = false,
  dupCount = 0,
  deadlinkCount = 0,
  embyPendingCount = 0,
  learnCount = 0,
  offlineRefreshNonce = 0,
  onNavigate,
  onTriggerRun,
  onCancelRun,
  onOpenLibrary,
  onOpenReview,
  onPendingCountChange,
  onOfflineCountChange,
  autoDiagnose = false,
  onAutoDiagnoseHandled,
}: OverviewPageProps) {
  const toast = useToast();
  const [data, setData] = useState<DashboardResponse | null>(null);
  const [summary, setSummary] = useState<LibrarySummary | null>(null);
  const [offlineData, setOfflineData] = useState<OfflineListResponse | null>(null);
  const [pendingItems, setPendingItems] = useState<ReviewItem[]>([]);
  const [loadFailed, setLoadFailed] = useState(false);

  const [diag, setDiag] = useState<DiagnosticsResult | null>(null);
  const [diagBusy, setDiagBusy] = useState(false);
  const [diagError, setDiagError] = useState('');
  const [triggerBusy, setTriggerBusy] = useState<'dry' | 'live' | 'cancel' | null>(null);
  const [confirmLiveOpen, setConfirmLiveOpen] = useState(false);

  const wasRunningRef = useRef(false);
  const lastObservedRunRef = useRef<string | number | null>(null);
  const diagBusyRef = useRef(false);
  const onPendingCountChangeRef = useRef(onPendingCountChange);
  onPendingCountChangeRef.current = onPendingCountChange;
  const onOfflineCountChangeRef = useRef(onOfflineCountChange);
  onOfflineCountChangeRef.current = onOfflineCountChange;

  const loadOverview = useCallback(async () => {
    try {
      const [dashRes, summaryRes, reviewRes, offlineRes] = await Promise.all([
        api.getDashboard(),
        api.getLibrarySummary().catch(() => null),
        api.listReview('pending').catch(() => null),
        api.listOfflineTasks().catch(() => null),
      ]);
      setData(dashRes);
      setLoadFailed(false);
      onPendingCountChangeRef.current?.(dashRes.totals?.pending_review ?? 0);
      if (summaryRes) setSummary(summaryRes);
      if (reviewRes) {
        setPendingItems(Array.isArray(reviewRes.items) ? reviewRes.items : []);
      }
      if (offlineRes) {
        setOfflineData(offlineRes);
        const tasks = Array.isArray(offlineRes.tasks) ? offlineRes.tasks : [];
        onOfflineCountChangeRef.current?.(tasks.filter(isOfflineTaskActive).length);
      }
    } catch (err) {
      setLoadFailed(true);
      toast.error('加载概览失败', err instanceof Error ? err.message : undefined);
    }
  }, [toast]);

  useEffect(() => {
    void loadOverview();
  }, [loadOverview, offlineRefreshNonce]);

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
      void loadOverview();
    }
  }, [liveStatus, loadOverview]);

  const status = liveStatus ?? data?.status ?? null;
  const metatubeEnabled = status?.metatube_enabled ?? true;

  const runDiagnostics = useCallback(async () => {
    if (diagBusyRef.current) return;
    diagBusyRef.current = true;
    setDiagBusy(true);
    setDiagError('');
    try {
      const res = await api.runDiagnostics();
      setDiag(res);
      const failed: string[] = [];
      if (!res.storage.ok) failed.push('云盘存储');
      if (metatubeEnabled) {
        if (!res.metatube_service.ok) failed.push('MetaTube');
        else if (!res.metatube_scrape.ok) failed.push('MetaTube 刮削');
      }
      if (!res.ffmpeg.ok) failed.push('FFmpeg');
      if (failed.length === 0) toast.success('全链路体检通过');
      else toast.warning('体检发现异常', failed.join('、'));
    } catch (err) {
      const msg = err instanceof Error ? err.message : '体检请求失败';
      setDiagError(msg);
      toast.error('全链路体检失败', msg);
    } finally {
      diagBusyRef.current = false;
      setDiagBusy(false);
    }
  }, [metatubeEnabled, toast]);

  useEffect(() => {
    if (!autoDiagnose) return;
    onAutoDiagnoseHandled?.();
    void runDiagnostics();
  }, [autoDiagnose, onAutoDiagnoseHandled, runDiagnostics]);

  const runEngineAction = async (kind: 'dry' | 'live' | 'cancel', fn: () => Promise<void>) => {
    setTriggerBusy(kind);
    try {
      await fn();
    } finally {
      setTriggerBusy(null);
    }
  };

  const openLibrary = (focusId?: number) =>
    onOpenLibrary ? onOpenLibrary(focusId !== undefined ? { focusId } : {}) : onNavigate('library');
  const openReview = (id: number) =>
    onOpenReview ? onOpenReview(id) : onNavigate('inbox', 'queue');

  const recentPosters = useMemo<HistoryItem[]>(() => {
    const all = data?.recent ?? [];
    const ingested = all.filter((it) => it.action === 'ingested');
    return (ingested.length > 0 ? ingested : all).slice(0, 6);
  }, [data]);

  const offlineTasks = useMemo(
    () => (Array.isArray(offlineData?.tasks) ? offlineData.tasks : []),
    [offlineData],
  );

  const ledgerBuckets = useMemo(() => {
    const src = summary?.storage_ledger;
    return Array.isArray(src) && src.length > 0 ? src : DEFAULT_LEDGER_BUCKETS;
  }, [summary]);

  if (!data && !loadFailed) {
    return (
      <>
        <PageHeader title="概览" />
        <Skeleton size="row-lg" panel />
        <Skeleton size="hero" panel />
        <Skeleton size="xl" panel />
      </>
    );
  }

  if (!data) {
    return (
      <>
        <PageHeader title="概览" />
        <Panel>
          <EmptyState
            compact
            icon={<Activity size={20} />}
            title="概览数据加载失败"
            actions={
              <Button size="sm" variant="primary" onClick={() => void loadOverview()}>
                重试
              </Button>
            }
          />
        </Panel>
      </>
    );
  }

  const backendLabel = (status?.backend || '').toUpperCase() || '云盘';
  const pendingCount = data.totals?.pending_review ?? 0;
  const totalIngested = data.totals?.total_ingested ?? 0;
  const offlineActiveCount = offlineTasks.filter(isOfflineTaskActive).length;
  const offlineQuotaKnown =
    typeof offlineData?.quota_total === 'number' && offlineData.quota_total > 0;

  const daily14d = Array.isArray(data.daily_14d) ? data.daily_14d : [];
  const auto14d = daily14d.reduce((s, d) => s + Math.max(0, d.jav || 0) + Math.max(0, d.cn || 0), 0);
  const review14d = daily14d.reduce((s, d) => s + Math.max(0, d.review || 0), 0);
  const automationRate =
    auto14d + review14d > 0
      ? Math.round((auto14d / (auto14d + review14d)) * 100)
      : totalIngested + pendingCount > 0
        ? Math.round((totalIngested / (totalIngested + pendingCount)) * 100)
        : null;

  const connectivityCells = buildConnectivityCells(
    status,
    data,
    diag,
    diagBusy,
    diagError,
    sseConnected,
    backendLabel,
    metatubeEnabled,
    () => onNavigate('settings', 'storage'),
    () => void runDiagnostics(),
  );

  return (
    <>
      <PageHeader title="概览" />

      <EngineControlBar
        status={status}
        triggerBusy={triggerBusy}
        onDryRun={() => void runEngineAction('dry', () => onTriggerRun(true))}
        onLiveConfirm={() => setConfirmLiveOpen(true)}
        onCancelRun={() => void runEngineAction('cancel', onCancelRun)}
      />

      <section className="overview-kpi-grid" data-testid="overview-kpi-grid" aria-label="核心指标">
        <button
          type="button"
          className="bento-tile overview-kpi-card"
          data-testid="kpi-pending"
          onClick={() => onNavigate('inbox', 'queue')}
        >
          <div className="bento-tile-head">
            <span>待确认</span>
            <Inbox size={15} className="u-muted" aria-hidden="true" />
          </div>
          <div className={`bento-tile-value${pendingCount > 0 ? ' u-warn' : ''}`}>{pendingCount}</div>
          <div className="bento-tile-foot tnum">
            <span>待核验</span>
            <span>{learnCount > 0 ? `建议 ${learnCount}` : '→'}</span>
          </div>
        </button>

        <button
          type="button"
          className="bento-tile overview-kpi-card"
          data-testid="kpi-offline"
          onClick={() => onNavigate('offline')}
        >
          <div className="bento-tile-head">
            <span>离线任务</span>
            <Download size={15} className="u-muted" aria-hidden="true" />
          </div>
          <div className="bento-tile-value">{offlineActiveCount}</div>
          <div className="bento-tile-foot tnum">
            <span>总计 {offlineTasks.length}</span>
            <span>
              {offlineQuotaKnown ? `${offlineData?.quota_remain ?? 0}/${offlineData?.quota_total}` : '→'}
            </span>
          </div>
        </button>

        <button
          type="button"
          className="bento-tile overview-kpi-card"
          data-testid="kpi-library"
          onClick={() => onNavigate('library')}
        >
          <div className="bento-tile-head">
            <span>媒体库</span>
            <Clapperboard size={15} className="u-muted" aria-hidden="true" />
          </div>
          <div className="bento-tile-value">{totalIngested}</div>
          <div className="bento-tile-foot tnum">
            <span>日 {data.totals.jav_ingested} · 国 {data.totals.cn_ingested}</span>
            <span>{summary?.total_bytes ? formatBytes(summary.total_bytes) : '→'}</span>
          </div>
        </button>

        <button
          type="button"
          className="bento-tile overview-kpi-card"
          data-testid="kpi-automation"
          onClick={() => onNavigate('ops', 'runs')}
        >
          <div className="bento-tile-head">
            <span>自动化命中</span>
            <Sparkles size={15} className="u-muted" aria-hidden="true" />
          </div>
          <div className="bento-tile-value">{automationRate !== null ? `${automationRate}%` : '—'}</div>
          <div className="bento-tile-foot tnum">
            <span>清理 {data.totals.deleted_junk}</span>
            <span>
              {dupCount + deadlinkCount + embyPendingCount > 0
                ? `待治 ${dupCount + deadlinkCount + embyPendingCount}`
                : '→'}
            </span>
          </div>
        </button>
      </section>

      <div className="overview-bento-grid">
        <div className="overview-bento-col">
          <Panel
            title="最近入库"
            badge={<span className="badge mono tnum">{recentPosters.length}</span>}
            actions={
              <Button size="sm" variant="ghost" onClick={() => openLibrary()}>
                媒体库
                <ArrowRight size={13} aria-hidden="true" />
              </Button>
            }
          >
            {recentPosters.length === 0 ? (
              <EmptyState compact icon={<Clapperboard size={18} />} title="暂无入库作品" />
            ) : (
              <div className="overview-poster-grid" data-testid="overview-poster-wall">
                {recentPosters.map((item) => {
                  const title = item.jav_title || item.original_name;
                  return (
                    <button
                      key={item.id}
                      type="button"
                      className="overview-poster-card"
                      data-testid="overview-poster-card"
                      title={title}
                      onClick={() => openLibrary(item.id)}
                    >
                      <div className="overview-poster-frame">
                        <MediaCover item={item} variant="poster" codeSize="sm">
                          {item.quality_tier || item.jav_suffix ? (
                            <div className="art-top">
                              <span className="chip-on-art">{item.quality_tier || item.jav_suffix}</span>
                            </div>
                          ) : null}
                          <span className="overview-poster-hover">详情 ↗</span>
                        </MediaCover>
                      </div>
                      <span className="overview-poster-title">{title}</span>
                      <span className="overview-poster-meta tnum">
                        {[item.jav_number, item.file_size ? formatBytes(item.file_size) : '']
                          .filter(Boolean)
                          .join(' · ') || formatShortTime(item.ts)}
                      </span>
                    </button>
                  );
                })}
              </div>
            )}
          </Panel>

          <Panel
            title="14 日入库趋势"
            actions={
              <div className="chart-legend">
                <span className="chart-legend-item">
                  <span className="chart-legend-dot u-dot-jav" aria-hidden="true" />
                  日区
                </span>
                <span className="chart-legend-item">
                  <span className="chart-legend-dot u-dot-cn" aria-hidden="true" />
                  国产
                </span>
                <span className="chart-legend-item">
                  <span className="chart-legend-dot u-dot-warn" aria-hidden="true" />
                  待确认
                </span>
              </div>
            }
          >
            <div data-testid="overview-trend-chart">
              <TrendSvgChart items={daily14d} />
            </div>
          </Panel>

          <StorageLedgerPanel buckets={ledgerBuckets} totalBytes={summary?.total_bytes} />
        </div>

        <div className="overview-bento-col">
          <OfflineMonitorPanel offlineData={offlineData} tasks={offlineTasks} onNavigate={onNavigate} />

          <Panel
            title="待确认优先处理"
            badge={pendingCount > 0 ? <Badge variant="warn" className="tnum">{pendingCount}</Badge> : undefined}
            actions={
              <Button size="sm" variant="ghost" onClick={() => onNavigate('inbox', 'queue')}>
                队列
                <ArrowRight size={13} aria-hidden="true" />
              </Button>
            }
            flush
          >
            <div data-testid="overview-review-panel">
              {pendingItems.length === 0 ? (
                <div className="u-p-4">
                  <EmptyState compact icon={<CheckCircle2 size={18} />} title="暂无待确认项" />
                </div>
              ) : (
                <div className="list">
                  {pendingItems.slice(0, 5).map((item) => {
                    const norm = normalizeReviewItem(item);
                    const sz = reviewSize(item);
                    return (
                      <button
                        key={item.id}
                        type="button"
                        className="row"
                        onClick={() => openReview(item.id)}
                      >
                        <div className="row-main">
                          <div className="row-title">
                            <TypeBadge type={norm.effectiveType} />
                            {norm.effectiveNumber ? (
                              <span className="badge mono">
                                {norm.effectiveNumber}
                                {item.jav_suffix ? `-${item.jav_suffix.replace(/^-/, '')}` : ''}
                              </span>
                            ) : null}
                            <span className="t-item trunc" title={item.source_name}>
                              {item.source_name}
                            </span>
                          </div>
                          {item.reason ? (
                            <div className="t-meta trunc" title={item.reason}>
                              {item.reason}
                            </div>
                          ) : null}
                        </div>
                        <div className="row-act">
                          {sz ? <span className="t-meta mono tnum">{sz}</span> : null}
                          <span className="t-meta mono tnum">
                            {formatShortTime(item.updated_at || item.created_at)}
                          </span>
                        </div>
                      </button>
                    );
                  })}
                </div>
              )}
            </div>
          </Panel>

          <Panel
            title="服务连通"
            actions={
              <>
                <Button
                  size="sm"
                  loading={diagBusy}
                  data-testid="overview-diagnose-btn"
                  onClick={() => void runDiagnostics()}
                >
                  <Stethoscope size={13} aria-hidden="true" />
                  体检
                </Button>
                <Button size="sm" variant="ghost" onClick={() => onNavigate('ops', 'health')}>
                  详情
                  <ArrowRight size={13} aria-hidden="true" />
                </Button>
              </>
            }
            flush
          >
            <div className="overview-conn-grid" data-testid="overview-connectivity-matrix">
              {connectivityCells.map((cell) => (
                <div className="overview-conn-cell" key={cell.key}>
                  <InlineRow justify="between" gap="2">
                    <span className="t-label">{cell.label}</span>
                    <Badge variant={cell.variant}>{cell.badge}</Badge>
                  </InlineRow>
                  <div className="t-meta trunc" title={cell.detail}>
                    {cell.onAction ? (
                      <button type="button" className="text-button" onClick={cell.onAction}>
                        {cell.detail}
                      </button>
                    ) : (
                      cell.detail
                    )}
                  </div>
                </div>
              ))}
            </div>
          </Panel>
        </div>
      </div>

      <ConfirmDialog
        open={confirmLiveOpen}
        title="确认立即整理"
        tone="warning"
        confirmLabel="立即整理"
        busyLabel="正在启动…"
        busy={triggerBusy === 'live'}
        description={`确定立即执行一次正式整理吗？引擎将扫描 ${backendLabel} 收件箱并执行刮削、重命名与归档操作。`}
        onCancel={() => {
          if (triggerBusy !== 'live') setConfirmLiveOpen(false);
        }}
        onConfirm={async () => {
          await runEngineAction('live', () => onTriggerRun(false));
          setConfirmLiveOpen(false);
        }}
      />
    </>
  );
}
