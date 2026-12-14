import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import {
  Activity,
  ArrowRight,
  CheckCircle2,
  Clapperboard,
  Inbox,
  Play,
  RefreshCw,
  Square,
  TestTube2,
  Zap,
} from 'lucide-react';
import { MediaCover } from '../components/HistoryDetailDrawer';
import {
  isOfflineTaskActive,
  normalizeOfflineStatus,
  taskProgressPct,
} from '../components/OfflineAddModal';
import { useToast } from '../components/Toast';
import {
  Button,
  Callout,
  ConfirmDialog,
  EmptyState,
  ProgressBar,
  Skeleton,
  StatusDot,
} from '../components/ui';
import { api } from '../lib/api';
import { getCategoryMeta, useCategories } from '../lib/categories';
import { useDiagnostics } from '../lib/diagnostics';
import {
  formatBytes,
  formatShortTime,
  normalizeReviewItem,
  phaseLabel,
} from '../lib/format';
import '../styles/stitch-ingest.css';
import type {
  CategoryConfig,
  DailyStat,
  DashboardResponse,
  DashboardTotals,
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
  /** 跳转待确认队列并选中某条待确认项 */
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
  tone: 'ok' | 'warn' | 'danger' | 'neutral';
  statusText: string;
  detail: string;
  onAction?: () => void;
}

const LEDGER_CLASS_MAP: Record<string, string> = {
  jav_4k: 'is-jav-4k',
  jav_hd: 'is-jav-hd',
  cn_4k: 'is-cn-4k',
  cn_hd: 'is-cn-hd',
};

function dailyCategoryCounts(d: DailyStat | null): Record<string, number> {
  if (!d) return {};
  if (d.by_category && Object.keys(d.by_category).length > 0) {
    return d.by_category;
  }
  const fallback: Record<string, number> = {};
  if ((d.jav || 0) > 0) fallback.jav = d.jav;
  if ((d.cn || 0) > 0) fallback.cn = d.cn;
  return fallback;
}

function totalsCategoryCounts(totals: DashboardTotals | undefined): Record<string, number> {
  if (!totals) return {};
  if (totals.by_category && Object.keys(totals.by_category).length > 0) {
    return totals.by_category;
  }
  const fallback: Record<string, number> = {};
  if ((totals.jav_ingested || 0) > 0) fallback.jav = totals.jav_ingested;
  if ((totals.cn_ingested || 0) > 0) fallback.cn = totals.cn_ingested;
  return fallback;
}

function ledgerBucketColor(
  key: string,
  categories: readonly CategoryConfig[],
): string | undefined {
  if (key in LEDGER_CLASS_MAP) return undefined;
  const catId = key.replace(/_(4k|hd|sd|all)$/i, '').toLowerCase();
  return getCategoryMeta(categories, catId).colorMeta.dot;
}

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

/** 将折线坐标序列转换为平滑三次贝塞尔路径 */
function buildSmoothPath(points: Array<{ x: number; y: number }>): string {
  if (points.length === 0) return '';
  if (points.length === 1) return `M ${points[0]!.x} ${points[0]!.y}`;
  let d = `M ${points[0]!.x.toFixed(1)} ${points[0]!.y.toFixed(1)}`;
  for (let i = 0; i < points.length - 1; i += 1) {
    const p0 = points[Math.max(0, i - 1)]!;
    const p1 = points[i]!;
    const p2 = points[i + 1]!;
    const p3 = points[Math.min(points.length - 1, i + 2)]!;
    const cp1x = p1.x + (p2.x - p0.x) / 6;
    const cp1y = p1.y + (p2.y - p0.y) / 6;
    const cp2x = p2.x - (p3.x - p1.x) / 6;
    const cp2y = p2.y - (p3.y - p1.y) / 6;
    d += ` C ${cp1x.toFixed(1)} ${cp1y.toFixed(1)}, ${cp2x.toFixed(1)} ${cp2y.toFixed(1)}, ${p2.x.toFixed(1)} ${p2.y.toFixed(1)}`;
  }
  return d;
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
        label: backendLabel,
        tone: 'neutral',
        statusText: '探测中',
        detail: `${backendLabel} 探测中`,
      };
    }
    if (diag) {
      return {
        key: 'storage',
        label: backendLabel,
        tone: diag.storage.ok ? 'ok' : 'danger',
        statusText: diag.storage.ok ? `${diag.storage.latency_ms}ms` : '异常',
        detail: diag.storage.ok
          ? `${backendLabel} · ${diag.storage.latency_ms}ms`
          : diag.storage.message || `${backendLabel} 连接失败`,
      };
    }
    if (!status?.configured) {
      return {
        key: 'storage',
        label: backendLabel,
        tone: 'warn',
        statusText: '未配置',
        detail: '前往配置存储 →',
        onAction: onOpenStorage,
      };
    }
    return {
      key: 'storage',
      label: backendLabel,
      tone: data.storage_ok ? 'ok' : 'danger',
      statusText: data.storage_ok ? '已连接' : '离线',
      detail: data.storage_ok ? `${backendLabel} 连接正常` : `${backendLabel} 连接异常`,
    };
  };

  const metatubeCell = (): ConnCell => {
    if (!metatubeEnabled) {
      return {
        key: 'metatube',
        label: 'MetaTube',
        tone: 'neutral',
        statusText: '未启用',
        detail: '仅本地规则模式',
      };
    }
    if (diagBusy) {
      return {
        key: 'metatube',
        label: 'MetaTube',
        tone: 'neutral',
        statusText: '探测中',
        detail: '检测刮削服务',
      };
    }
    if (diag) {
      if (!diag.metatube_service.ok) {
        return {
          key: 'metatube',
          label: 'MetaTube',
          tone: 'danger',
          statusText: '离线',
          detail: diag.metatube_service.message || '服务不可达',
        };
      }
      if (!diag.metatube_scrape.ok) {
        return {
          key: 'metatube',
          label: 'MetaTube',
          tone: 'warn',
          statusText: '受限',
          detail: `${diag.metatube_service.providers_count} 个源`,
        };
      }
      return {
        key: 'metatube',
        label: 'MetaTube',
        tone: 'ok',
        statusText: `${diag.metatube_service.latency_ms}ms`,
        detail: `${diag.metatube_service.providers_count} 个源 · ${diag.metatube_service.latency_ms}ms`,
      };
    }
    return {
      key: 'metatube',
      label: 'MetaTube',
      tone: data.metatube_ok ? 'ok' : 'danger',
      statusText: data.metatube_ok ? '在线' : '离线',
      detail: data.metatube_ok ? '服务可达' : '服务离线',
    };
  };

  const sseCell: ConnCell = {
    key: 'sse',
    label: '实时事件流',
    tone: sseConnected ? 'ok' : 'warn',
    statusText: sseConnected ? 'SSE' : '轮询',
    detail: sseConnected ? '实时同步中' : '定时轮询中',
  };

  const diagOk = Boolean(
    diag &&
      diag.storage.ok &&
      (!metatubeEnabled || (diag.metatube_service.ok && diag.metatube_scrape.ok)) &&
      diag.ffmpeg.ok &&
      (!diag.emby?.enabled || diag.emby.ok),
  );
  const diagCell: ConnCell = diagBusy
    ? {
        key: 'diag',
        label: '链路体检',
        tone: 'neutral',
        statusText: '体检中',
        detail: '校验全链路依赖',
      }
    : diag
      ? {
          key: 'diag',
          label: diag.emby?.enabled ? 'FFmpeg / Emby' : '链路体检',
          tone: diagOk ? 'ok' : 'warn',
          statusText: diagOk ? '正常' : '异常',
          detail: `${formatShortTime(diag.checked_at)} · FFmpeg ${diag.ffmpeg.ok ? '就绪' : '缺失'}${
            diag.emby?.enabled ? ` · Emby ${diag.emby.ok ? '已连接' : '异常'}` : ''
          }`,
        }
      : diagError
        ? {
            key: 'diag',
            label: '链路体检',
            tone: 'danger',
            statusText: '失败',
            detail: diagError,
            onAction: onRunDiagnostics,
          }
        : {
            key: 'diag',
            label: '链路体检',
            tone: 'neutral',
            statusText: '待测',
            detail: '点击重测连通 →',
            onAction: onRunDiagnostics,
          };

  return [storageCell(), metatubeCell(), sseCell, diagCell];
}

function EngineControlBar({
  status,
  triggerBusy,
  onDryRun,
  onLiveConfirm,
  onCancelRun,
  onNavigate,
}: {
  status: SystemStatus | null;
  triggerBusy: 'dry' | 'live' | 'cancel' | null;
  onDryRun: () => void;
  onLiveConfirm: () => void;
  onCancelRun: () => void;
  onNavigate: (page: NavPage, subTab?: string) => void;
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

  const scheduleText =
    status?.scheduler_enabled && status?.next_run_at
      ? `下次调度 ${formatShortTime(status.next_run_at)}`
      : `上次 ${formatShortTime(status?.last_run_at)}`;

  return (
    <section
      className="stitch-card stitch-engine-bar"
      data-testid="overview-engine-bar"
      aria-label="引擎状态与控制"
    >
      <div className="stitch-engine-row">
        <div className="stitch-engine-left">
          <span
            className={`stitch-pill ${
              engineTone === 'danger' ? 'is-danger' : engineTone === 'warn' ? 'is-warn' : 'is-ok'
            }`}
          >
            <StatusDot tone={engineTone} live={isRunning} />
            {engineTitle}
          </span>
          <span className="stitch-engine-divider" aria-hidden="true" />
          <span className="stitch-engine-meta">
            {scheduleText} · 限流 {opsUsed}/{maxOps > 0 ? maxOps : '∞'}
          </span>
          {status?.dry_run ? (
            <span className="stitch-pill is-warn">默认试运行</span>
          ) : null}
        </div>

        {isRunning ? (
          <div className="stitch-engine-progress">
            <ProgressBar value={itemPct} tone="accent" minVisible ariaLabel="整理进度" />
            <span className="t-meta mono tnum">
              {processed}/{totalItems}
            </span>
          </div>
        ) : null}

        <div className="stitch-engine-actions u-wrap">
          <Button
            size="sm"
            variant="ghost"
            data-testid="overview-goto-auto-organize"
            onClick={() => onNavigate('auto-organize', 'run')}
          >
            <Zap size={13} aria-hidden="true" />
            自动整理控制台
          </Button>
          <Button
            size="sm"
            variant="ghost"
            data-testid="overview-goto-manual-inbox"
            onClick={() => onNavigate('inbox', 'browse')}
          >
            <Inbox size={13} aria-hidden="true" />
            手动选片整理
          </Button>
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
                试运行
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
        <div className="stitch-engine-err">
          <Callout tone="danger" role="alert">
            {status.last_error}
          </Callout>
        </div>
      ) : null}
    </section>
  );
}

function SmoothTrendChart({ items }: { items: DailyStat[] }) {
  const { categories, getMeta } = useCategories();
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const series = items.slice(-14);
  const padded: Array<DailyStat | null> = [
    ...Array.from({ length: Math.max(0, 14 - series.length) }, () => null),
    ...series,
  ];
  const dayMaps = padded.map(dailyCategoryCounts);

  const catIds: string[] = [];
  const seenCats = new Set<string>();
  for (const cat of categories) {
    if (cat.enabled) {
      seenCats.add(cat.id);
      catIds.push(cat.id);
    }
  }
  for (const m of dayMaps) {
    for (const key of Object.keys(m)) {
      if (!seenCats.has(key) && (m[key] ?? 0) > 0) {
        seenCats.add(key);
        catIds.push(key);
      }
    }
  }
  if (catIds.length === 0) {
    for (const cat of categories) {
      seenCats.add(cat.id);
      catIds.push(cat.id);
    }
  }

  const catSeries = catIds.map((id) => {
    const meta = getMeta(id);
    const sum = dayMaps.reduce((acc, m) => acc + Math.max(0, m[id] ?? 0), 0);
    return { id, name: meta.name, color: meta.colorMeta.dot, sum };
  });

  const totals = dayMaps.map((m) =>
    Object.values(m).reduce((s, n) => s + Math.max(0, n || 0), 0),
  );
  const scaleMax = niceScaleMax(Math.max(0, ...totals));

  const [vbW, vbH, padL, padR, padT, padB] = [600, 142, 28, 12, 12, 24];
  const plotW = vbW - padL - padR;
  const plotH = vbH - padT - padB;
  const baseY = padT + plotH;

  const coords = padded.map((d, i) => {
    const x = padL + (i / 13) * plotW;
    const catMap = dayMaps[i] ?? {};
    const val = totals[i] ?? 0;
    const y = baseY - (val / scaleMax) * plotH;
    return { x, y, val, stat: d, catMap };
  });

  const linePath = buildSmoothPath(coords);
  const areaPath =
    coords.length > 0
      ? `${linePath} L ${coords[coords.length - 1]!.x.toFixed(1)} ${baseY} L ${coords[0]!.x.toFixed(1)} ${baseY} Z`
      : '';

  const hovered = hoverIdx !== null ? coords[hoverIdx] : null;
  const total14d = totals.reduce((s, v) => s + v, 0);
  const sumRev = series.reduce((s, d) => s + Math.max(0, d.review || 0), 0);
  const slotW = plotW / 14;
  const barW = Math.min(18, slotW * 0.48);

  const formatBreakdown = (map: Record<string, number>) => {
    const parts = catSeries
      .filter((c) => c.sum > 0 || (map[c.id] ?? 0) > 0 || categories.some((cfg) => cfg.id === c.id && cfg.enabled))
      .map((c) => `${c.name} ${Math.max(0, map[c.id] ?? 0)}`);
    return parts.join(' · ');
  };

  return (
    <div className="stitch-trend-wrap">
      <div className="stitch-trend-meta" aria-live="polite">
        {hovered?.stat ? (
          <span>
            {formatShortDate(hovered.stat.date)} · 入库 {hovered.val} 部（
            {[formatBreakdown(hovered.catMap), `待确认 ${hovered.stat.review || 0}`]
              .filter(Boolean)
              .join(' · ')}
            ）
          </span>
        ) : (
          <span>
            近 14 日累计 {total14d} 部（
            {[
              catSeries.map((c) => `${c.name} ${c.sum}`).join(' · '),
              `待确认 ${sumRev}`,
            ]
              .filter(Boolean)
              .join(' · ')}
            ）
          </span>
        )}
      </div>

      <svg
        viewBox={`0 0 ${vbW} ${vbH}`}
        className="stitch-trend-svg"
        role="img"
        aria-label="最近 14 日入库趋势图"
        onMouseLeave={() => setHoverIdx(null)}
      >
        <defs>
          <linearGradient id="stitchTrendFill" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--accent)" stopOpacity="0.18" />
            <stop offset="100%" stopColor="var(--accent)" stopOpacity="0.01" />
          </linearGradient>
        </defs>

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
              <text x={padL - 6} y={y + 4} textAnchor="end" className="stitch-svg-axis">
                {Math.round(scaleMax * ratio)}
              </text>
            </g>
          );
        })}

        {areaPath ? <path d={areaPath} fill="url(#stitchTrendFill)" /> : null}

        {coords.map((pt, i) => {
          const isHover = hoverIdx === i;
          let stackY = baseY;
          return (
            <g key={pt.stat ? `bar-${pt.stat.date}` : `bar-d-${i}`}>
              {catSeries.map((c) => {
                const count = Math.max(0, pt.catMap[c.id] ?? 0);
                if (count <= 0) return null;
                const h = Math.max(2, (count / scaleMax) * plotH);
                stackY -= h;
                return (
                  <rect
                    key={c.id}
                    x={pt.x - barW / 2}
                    y={stackY}
                    width={barW}
                    height={h}
                    rx={2}
                    fill={c.color}
                    fillOpacity={isHover ? 0.92 : 0.65}
                  />
                );
              })}
            </g>
          );
        })}

        {linePath ? (
          <path
            d={linePath}
            fill="none"
            stroke="var(--accent)"
            strokeWidth={2}
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        ) : null}

        {coords.map((pt, i) => {
          const isLast = i === coords.length - 1;
          const isHover = hoverIdx === i;
          const showLabel = Boolean(pt.stat) && (i % 2 === 0 || isLast);
          return (
            <g
              key={pt.stat ? pt.stat.date : `d-${i}`}
              onMouseEnter={() => setHoverIdx(i)}
            >
              <title>
                {pt.stat
                  ? `${formatShortDate(pt.stat.date)}: ${[
                      formatBreakdown(pt.catMap),
                      `待确认 ${pt.stat.review || 0}`,
                    ]
                      .filter(Boolean)
                      .join(' · ')}`
                  : ''}
              </title>
              <rect
                x={pt.x - slotW / 2}
                y={padT}
                width={slotW}
                height={plotH}
                fill="transparent"
              />
              {isHover ? (
                <line
                  x1={pt.x}
                  y1={padT}
                  x2={pt.x}
                  y2={baseY}
                  stroke="var(--accent-line)"
                  strokeDasharray="2 2"
                  strokeWidth={1}
                />
              ) : null}
              {isHover || isLast ? (
                <circle
                  cx={pt.x}
                  cy={pt.y}
                  r={isHover ? 4.5 : 3.5}
                  fill="var(--accent)"
                  stroke="var(--surface-solid)"
                  strokeWidth={2}
                />
              ) : null}
              {showLabel && pt.stat ? (
                <text x={pt.x} y={vbH - 5} textAnchor="middle" className="stitch-svg-axis">
                  {formatShortDate(pt.stat.date)}
                </text>
              ) : null}
            </g>
          );
        })}
      </svg>
      {catSeries.length > 0 ? (
        <div
          className="u-flex u-items-center u-gap-3 u-wrap t-meta"
          data-testid="overview-trend-legend"
        >
          {catSeries.map((c) => (
            <span key={c.id} className="u-inline-flex u-items-center u-gap-1">
              <span
                style={{
                  display: 'inline-block',
                  width: 8,
                  height: 8,
                  borderRadius: '999px',
                  background: c.color,
                }}
                aria-hidden="true"
              />
              <span>{c.name}</span>
              <span className="mono tnum u-ink">{c.sum}</span>
            </span>
          ))}
        </div>
      ) : null}
    </div>
  );
}

function StorageLedgerBlock({ buckets }: { buckets: StorageBucket[] }) {
  const { categories } = useCategories();
  const bytesTotal = buckets.reduce((s, b) => s + Math.max(0, b.total_bytes || 0), 0);
  const countsTotal = buckets.reduce((s, b) => s + Math.max(0, b.count || 0), 0);
  const useBytes = bytesTotal > 0;
  const denominator = useBytes ? bytesTotal : countsTotal;

  return (
    <div className="stitch-ledger-section" data-testid="overview-storage-ledger">
      <div className="stitch-ledger-bar" role="img" aria-label="媒体库空间分布">
        {denominator > 0 ? (
          buckets.map((bucket) => {
            const weight = useBytes
              ? Math.max(0, bucket.total_bytes || 0)
              : Math.max(0, bucket.count || 0);
            if (weight <= 0) return null;
            const cls = LEDGER_CLASS_MAP[bucket.key];
            const color = ledgerBucketColor(bucket.key, categories);
            return (
              <div
                key={bucket.key}
                className={`stitch-ledger-seg ${cls ?? ''}`}
                style={color ? { flexGrow: weight, background: color } : { flexGrow: weight }}
                title={`${bucket.label}: ${bucket.count} 部 · ${formatBytes(bucket.total_bytes)}`}
              />
            );
          })
        ) : (
          <div className="ledger-bar-empty" />
        )}
      </div>

      <div className="stitch-ledger-legend">
        {buckets.map((bucket) => {
          const weight = useBytes
            ? Math.max(0, bucket.total_bytes || 0)
            : Math.max(0, bucket.count || 0);
          const share = denominator > 0 ? Math.round((weight / denominator) * 100) : 0;
          const cls = LEDGER_CLASS_MAP[bucket.key];
          const color = ledgerBucketColor(bucket.key, categories);
          return (
            <div key={bucket.key} className="stitch-ledger-item">
              <span className="stitch-ledger-left">
                <span
                  className={`stitch-ledger-dot ${cls ?? ''}`}
                  style={color ? { background: color } : undefined}
                  aria-hidden="true"
                />
                <span className="u-ink-2">{bucket.label}</span>
              </span>
              <span className="stitch-ledger-stat">
                {bucket.count} 部 · {formatBytes(bucket.total_bytes)} ({share}%)
              </span>
            </div>
          );
        })}
      </div>
    </div>
  );
}

function OfflineMonitorCard({
  offlineData,
  offlineLoaded,
  tasks,
  backendLabel,
  onNavigate,
}: {
  offlineData: OfflineListResponse | null;
  offlineLoaded: boolean;
  tasks: OfflineTask[];
  backendLabel: string;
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

  const targetLabelMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const t of offlineData?.targets ?? []) {
      if (t.ref) map.set(t.ref, t.label);
    }
    return map;
  }, [offlineData?.targets]);

  const quotaKnown =
    typeof offlineData?.quota_total === 'number' && offlineData.quota_total > 0;

  let panelBody: ReactNode = null;
  if (offlineLoaded && offlineData) {
    if (!offlineData.configured) {
      panelBody = (
        <div className="u-flex u-items-center u-justify-between u-gap-2">
          <span className="t-meta">尚未配置存储</span>
          <Button size="sm" onClick={() => onNavigate('settings', 'storage')}>
            存储设置
          </Button>
        </div>
      );
    } else if (offlineData.supported && monitorTasks.length > 0) {
      panelBody = (
        <div className="stitch-monitor-list">
          {monitorTasks.map((task) => {
            const st = normalizeOfflineStatus(task);
            const pct = taskProgressPct(task);
            const tone = st === 'done' ? 'ok' : st === 'failed' ? 'danger' : 'accent';
            const statusLabel = st === 'done' ? '已完成' : st === 'failed' ? '失败' : '进行中';
            const title = task.name || task.url || task.info_hash;
            const ref = task.save_path || task.dir_id || '';
            const dirText =
              (ref && targetLabelMap.get(ref)) || ref || '默认目录';
            const updated = formatShortTime(task.update_time || task.add_time);

            return (
              <button
                key={task.info_hash || title}
                type="button"
                className="stitch-monitor-item"
                onClick={() => onNavigate('offline')}
              >
                <div className="stitch-monitor-head">
                  <span className="stitch-monitor-name" title={title}>
                    {title}
                  </span>
                  <span className="t-meta mono tnum u-shrink-0">
                    {formatBytes(task.size)} · {updated}
                  </span>
                </div>
                <div className="stitch-monitor-bar-row">
                  <ProgressBar value={pct} tone={tone} ariaLabel={`${title} 进度 ${pct}%`} />
                  <span
                    className={`stitch-monitor-pct mono ${
                      st === 'done' ? 'u-ok' : st === 'failed' ? 'u-danger' : 'u-accent'
                    }`}
                  >
                    {pct}%
                  </span>
                </div>
                <div className="stitch-monitor-head t-meta">
                  <span className="mono trunc" title={ref || dirText}>
                    {dirText}
                  </span>
                  <span className="u-shrink-0">{statusLabel}</span>
                </div>
              </button>
            );
          })}
        </div>
      );
    } else if (
      offlineData.supported &&
      offlineData.from_cache &&
      !offlineData.synced_at &&
      monitorTasks.length === 0
    ) {
      panelBody = (
        <div className="u-flex u-items-center u-justify-between u-gap-2">
          <span className="t-meta">本地暂无任务，点「管理」同步云端</span>
        </div>
      );
    }
  }

  return (
    <section className="stitch-card stitch-card-pad" aria-label="离线监控">
      <div
        className="stitch-card-head"
        style={panelBody ? undefined : { marginBottom: 0 }}
      >
        <div className="u-flex u-items-center u-gap-2 u-min-w-0">
          <h2 className="stitch-card-title">{backendLabel} 离线监控</h2>
          {quotaKnown ? (
            <span className="stitch-pill mono tnum">
              配额 {offlineData?.quota_remain ?? 0}/{offlineData?.quota_total}
            </span>
          ) : null}
        </div>
        <button
          type="button"
          className="stitch-link-btn"
          data-testid="overview-offline-manage"
          onClick={() => onNavigate('offline')}
        >
          管理
          <ArrowRight size={13} aria-hidden="true" />
        </button>
      </div>

      <div data-testid="overview-offline-panel">{panelBody}</div>
    </section>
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
  const { categories, enabledCategories, getMeta } = useCategories();
  const {
    diagnostics: diag,
    loading: diagBusy,
    error: diagError,
    runCheck: runDiagnosticsCheck,
  } = useDiagnostics();
  const [data, setData] = useState<DashboardResponse | null>(null);
  const [summary, setSummary] = useState<LibrarySummary | null>(null);
  const [offlineData, setOfflineData] = useState<OfflineListResponse | null>(null);
  const [offlineLoaded, setOfflineLoaded] = useState(false);
  const [pendingItems, setPendingItems] = useState<ReviewItem[]>([]);
  const [loadFailed, setLoadFailed] = useState(false);

  const [triggerBusy, setTriggerBusy] = useState<'dry' | 'live' | 'cancel' | null>(null);
  const [confirmLiveOpen, setConfirmLiveOpen] = useState(false);

  const wasRunningRef = useRef(false);
  const lastObservedRunRef = useRef<string | number | null>(null);
  const onPendingCountChangeRef = useRef(onPendingCountChange);
  onPendingCountChangeRef.current = onPendingCountChange;
  const onOfflineCountChangeRef = useRef(onOfflineCountChange);
  onOfflineCountChangeRef.current = onOfflineCountChange;

  const loadOverview = useCallback(
    async (includeOffline = true) => {
      if (includeOffline) {
        void api
          .listOfflineTasks(false)
          .then((offlineRes) => {
            if (!offlineRes) return;
            setOfflineData(offlineRes);
            const tasks = Array.isArray(offlineRes.tasks) ? offlineRes.tasks : [];
            onOfflineCountChangeRef.current?.(tasks.filter(isOfflineTaskActive).length);
          })
          .catch(() => null)
          .finally(() => {
            setOfflineLoaded(true);
          });
      }
      try {
        const [dashRes, summaryRes, reviewRes] = await Promise.all([
          api.getDashboard(),
          api.getLibrarySummary().catch(() => null),
          api.listReview('pending').catch(() => null),
        ]);
        setData(dashRes);
        setLoadFailed(false);
        onPendingCountChangeRef.current?.(dashRes.totals?.pending_review ?? 0);
        if (summaryRes) setSummary(summaryRes);
        if (reviewRes) {
          setPendingItems(Array.isArray(reviewRes.items) ? reviewRes.items : []);
        }
      } catch (err) {
        setLoadFailed(true);
        toast.error('加载概览失败', err instanceof Error ? err.message : undefined);
      }
    },
    [toast],
  );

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
      void loadOverview(false);
    }
  }, [liveStatus, loadOverview]);

  const status = liveStatus ?? data?.status ?? null;
  const metatubeEnabled = status?.metatube_enabled ?? true;

  const runDiagnostics = useCallback(async () => {
    const res = await runDiagnosticsCheck(true);
    if (!res) {
      toast.error('连通测试失败');
      return;
    }
    const failed: string[] = [];
    if (!res.storage.ok) failed.push('云盘存储');
    if (metatubeEnabled) {
      if (!res.metatube_service.ok) failed.push('MetaTube');
      else if (!res.metatube_scrape.ok) failed.push('MetaTube 刮削');
    }
    if (!res.ffmpeg.ok) failed.push('FFmpeg');
    if (failed.length === 0) toast.success('全链路连通测试通过');
    else toast.warning('连通测试发现异常', failed.join('、'));
  }, [metatubeEnabled, runDiagnosticsCheck, toast]);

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
    onOpenReview ? onOpenReview(id) : onNavigate('review');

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
    if (Array.isArray(src) && src.length > 0) return src;
    return enabledCategories.flatMap((cat) => [
      { key: `${cat.id}_4k`, label: `${cat.name} 4K`, count: 0, total_bytes: 0 },
      { key: `${cat.id}_hd`, label: `${cat.name} HD`, count: 0, total_bytes: 0 },
    ]);
  }, [summary, enabledCategories]);

  const kpiCategorySummary = useMemo(() => {
    const map = totalsCategoryCounts(data?.totals);
    const parts: string[] = [];
    const seen = new Set<string>();
    for (const cat of categories) {
      const cnt = map[cat.id] ?? 0;
      if (cat.enabled || cnt > 0) {
        seen.add(cat.id);
        parts.push(`${cat.name} ${cnt}`);
      }
    }
    for (const [k, v] of Object.entries(map)) {
      if (!seen.has(k) && v > 0) {
        parts.push(`${getMeta(k).name} ${v}`);
      }
    }
    return parts.slice(0, 4).join(' · ') || '已入库';
  }, [categories, data?.totals, getMeta]);

  if (!data && !loadFailed) {
    return (
      <div className="stitch-view">
        <h1 className="sr-only">概览</h1>
        <Skeleton size="row-lg" panel />
        <Skeleton size="hero" panel />
        <Skeleton size="xl" panel />
      </div>
    );
  }

  if (!data) {
    return (
      <div className="stitch-view">
        <h1 className="sr-only">概览</h1>
        <div className="stitch-card stitch-card-pad">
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
        </div>
      </div>
    );
  }

  const backendLabel = (status?.backend || '').toUpperCase() || '云盘';
  const pendingCount = data.totals?.pending_review ?? 0;
  const totalIngested = data.totals?.total_ingested ?? 0;
  const offlineActiveCount = offlineTasks.filter(isOfflineTaskActive).length;
  const offlineDoneCount = offlineTasks.filter((t) => normalizeOfflineStatus(t) === 'done').length;
  const offlineQuotaKnown =
    typeof offlineData?.quota_total === 'number' && offlineData.quota_total > 0;
  const govTotal = dupCount + deadlinkCount + embyPendingCount;
  const daily14d = Array.isArray(data.daily_14d) ? data.daily_14d : [];
  const k4Count = summary?.quality_counts?.['4K'] ?? 0;
  const k4Share = totalIngested > 0 && k4Count > 0 ? Math.round((k4Count / totalIngested) * 100) : 0;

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
    <div className="stitch-view">
      <h1 className="sr-only">概览</h1>

      <EngineControlBar
        status={status}
        triggerBusy={triggerBusy}
        onDryRun={() => void runEngineAction('dry', () => onTriggerRun(true))}
        onLiveConfirm={() => setConfirmLiveOpen(true)}
        onCancelRun={() => void runEngineAction('cancel', onCancelRun)}
        onNavigate={onNavigate}
      />

      <section
        className="stitch-kpi-grid"
        data-testid="overview-kpi-grid"
        aria-label="核心指标"
      >
        <button
          type="button"
          className="stitch-kpi-card"
          data-testid="kpi-pending"
          onClick={() => onNavigate('review')}
        >
          <div className="stitch-kpi-top">
            <span>待确认</span>
            {pendingCount > 0 ? (
              <span className="stitch-pill is-warn">待确认</span>
            ) : (
              <span className="stitch-pill is-ok">已清空</span>
            )}
          </div>
          <div className={`stitch-kpi-val${pendingCount > 0 ? ' is-warn' : ''}`}>
            {pendingCount}
          </div>
          <div className="stitch-kpi-foot">
            <span>{pendingCount > 0 ? `${pendingCount} 项待确认` : '暂无低置信样本'}</span>
            <span>{learnCount > 0 ? `建议 ${learnCount}` : '去处理 →'}</span>
          </div>
        </button>

        <button
          type="button"
          className="stitch-kpi-card"
          data-testid="kpi-offline"
          onClick={() => onNavigate('offline')}
        >
          <div className="stitch-kpi-top">
            <span>离线队列</span>
            <span className={`stitch-pill ${offlineActiveCount > 0 ? 'is-brand' : ''}`}>
              {offlineActiveCount > 0 ? '同步中' : '空闲'}
            </span>
          </div>
          <div className="stitch-kpi-val">
            {offlineData?.configured && offlineData?.supported
              ? `${offlineActiveCount} / ${offlineDoneCount}`
              : offlineActiveCount}
          </div>
          <div className="stitch-kpi-foot">
            <span>
              {offlineActiveCount} 进行中 · {offlineDoneCount} 已完成
            </span>
            <span>
              {offlineQuotaKnown
                ? `${offlineData?.quota_remain ?? 0}/${offlineData?.quota_total}`
                : '工作台 →'}
            </span>
          </div>
        </button>

        <button
          type="button"
          className="stitch-kpi-card"
          data-testid="kpi-library"
          onClick={() => onNavigate('library')}
        >
          <div className="stitch-kpi-top">
            <span>影视总库</span>
            <span className="stitch-pill is-ok">
              {kpiCategorySummary}
            </span>
          </div>
          <div className="stitch-kpi-val">{totalIngested.toLocaleString('en-US')}</div>
          <div className="stitch-kpi-foot">
            <span>
              {summary?.total_bytes ? formatBytes(summary.total_bytes) : '已入库记录'}
              {k4Share > 0 ? ` · 4K ${k4Share}%` : ''}
            </span>
            <span>媒体库 →</span>
          </div>
        </button>

        <button
          type="button"
          className="stitch-kpi-card"
          data-testid="kpi-governance"
          onClick={() => onNavigate('governance')}
        >
          <div className="stitch-kpi-top">
            <span>待治资产</span>
            <span className={`stitch-pill ${govTotal > 0 ? 'is-warn' : 'is-ok'}`}>
              {govTotal > 0 ? '待巡检' : '健康'}
            </span>
          </div>
          <div className={`stitch-kpi-val${govTotal > 0 ? ' is-warn' : ''}`}>{govTotal}</div>
          <div className="stitch-kpi-foot">
            <span>
              重复 {dupCount} · 死链 {deadlinkCount} · Emby {embyPendingCount}
            </span>
            <span>治理 →</span>
          </div>
        </button>
      </section>

      <div className="stitch-bento-grid">
        {/* Left 60%: Recent 6 Posters + 14-Day Smooth Trend + Storage Ledger */}
        <div className="stitch-col-stack">
          <section className="stitch-card stitch-card-pad" aria-label="最近入库">
            <div className="stitch-card-head">
              <div className="u-flex u-items-center u-gap-2">
                <h2 className="stitch-card-title">最近入库</h2>
              </div>
              <button
                type="button"
                className="stitch-link-btn"
                onClick={() => openLibrary()}
              >
                全部
                <ArrowRight size={13} aria-hidden="true" />
              </button>
            </div>

            {recentPosters.length === 0 ? (
              <EmptyState compact icon={<Clapperboard size={18} />} title="暂无入库作品" />
            ) : (
              <div className="stitch-poster-strip-6" data-testid="overview-poster-wall">
                {recentPosters.map((item) => {
                  const title = item.jav_title || item.original_name;
                  const codeLine = [
                    item.jav_number || getMeta(item.media_type).name,
                    item.file_size ? formatBytes(item.file_size) : formatShortTime(item.ts),
                  ]
                    .filter(Boolean)
                    .join(' · ');

                  return (
                    <button
                      key={item.id}
                      type="button"
                      className="stitch-poster-card"
                      data-testid="overview-poster-card"
                      title={title}
                      onClick={() => openLibrary(item.id)}
                    >
                      <div className="stitch-poster-frame">
                        <MediaCover item={item} variant="poster" codeSize="sm">
                          {item.quality_tier || item.jav_suffix ? (
                            <div className="art-top">
                              <span className="chip-on-art">
                                {item.quality_tier || item.jav_suffix}
                              </span>
                            </div>
                          ) : null}
                          <span className="stitch-poster-hover">详情 ↗</span>
                        </MediaCover>
                      </div>
                      <span className="stitch-poster-title">{title}</span>
                      <span className="stitch-poster-sub">{codeLine}</span>
                    </button>
                  );
                })}
              </div>
            )}
          </section>

          <section className="stitch-card stitch-card-pad" aria-label="入库与存储">
            <div className="stitch-card-head">
              <div className="u-flex u-items-center u-gap-2">
                <h2 className="stitch-card-title">入库与存储</h2>
                {summary?.total_bytes ? (
                  <span className="stitch-pill is-brand mono tnum">
                    {formatBytes(summary.total_bytes)}
                  </span>
                ) : null}
              </div>
              <span className="t-meta">近 14 日趋势</span>
            </div>

            <div data-testid="overview-trend-chart">
              <SmoothTrendChart items={daily14d} />
            </div>

            <StorageLedgerBlock buckets={ledgerBuckets} />
          </section>
        </div>

        {/* Right 40%: Read-Only Offline Monitor + Priority Review + 2x2 Connectivity */}
        <div className="stitch-col-stack">
          <OfflineMonitorCard
            offlineData={offlineData}
            offlineLoaded={offlineLoaded}
            tasks={offlineTasks}
            backendLabel={backendLabel}
            onNavigate={onNavigate}
          />

          <section className="stitch-card stitch-card-pad" aria-label="高优待确认">
            <div className="stitch-card-head">
              <div className="u-flex u-items-center u-gap-2">
                <h2 className="stitch-card-title">待确认</h2>
                {pendingCount > 0 ? (
                  <span className="stitch-pill is-warn tnum">{pendingCount}</span>
                ) : null}
              </div>
              <button
                type="button"
                className="stitch-link-btn"
                onClick={() => onNavigate('review')}
              >
                全部
                <ArrowRight size={13} aria-hidden="true" />
              </button>
            </div>

            <div data-testid="overview-review-panel">
              {pendingItems.length === 0 ? (
                <EmptyState
                  compact
                  icon={<CheckCircle2 size={18} />}
                  title="暂无待确认项"
                  actions={
                    <Button
                      size="sm"
                      onClick={() => onNavigate('inbox', 'browse')}
                    >
                      手动选片整理
                    </Button>
                  }
                />
              ) : (
                <div className="stitch-review-quick-list">
                  {pendingItems.slice(0, 4).map((item) => {
                    const norm = normalizeReviewItem(item);
                    const sz = reviewSize(item);
                    const codeText = norm.effectiveNumber
                      ? `${norm.effectiveNumber}${item.jav_suffix || ''}`
                      : '';
                    return (
                      <div key={item.id} className="stitch-review-quick-row">
                        <div className="stitch-review-quick-main">
                          <div className="u-flex u-items-center u-gap-2 u-min-w-0">
                            <TypeBadge type={norm.effectiveType} />
                            <span className="t-item trunc" title={item.source_name}>
                              {item.source_name}
                            </span>
                          </div>
                          <div className="t-meta trunc">
                            {[codeText, item.reason, sz].filter(Boolean).join(' · ') ||
                              formatShortTime(item.updated_at || item.created_at)}
                          </div>
                        </div>
                        <Button size="sm" onClick={() => openReview(item.id)}>
                          确认
                        </Button>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          </section>

          <section className="stitch-card stitch-card-pad" aria-label="服务连通">
            <div className="stitch-card-head">
              <h2 className="stitch-card-title">服务连通</h2>
              <div className="u-flex u-items-center u-gap-2">
                <Button
                  size="sm"
                  loading={diagBusy}
                  data-testid="overview-diagnose-btn"
                  onClick={() => void runDiagnostics()}
                >
                  <RefreshCw size={13} aria-hidden="true" />
                  重测
                </Button>
                <button
                  type="button"
                  className="stitch-link-btn"
                  onClick={() => onNavigate('ops', 'health')}
                >
                  体检
                  <ArrowRight size={13} aria-hidden="true" />
                </button>
              </div>
            </div>

            <div className="stitch-svc-grid" data-testid="overview-connectivity-matrix">
              {connectivityCells.map((cell) => (
                <div className="stitch-svc-tile" key={cell.key} title={cell.detail}>
                  <span className="stitch-svc-name">
                    <StatusDot tone={cell.tone} />
                    <span className="trunc">{cell.label}</span>
                  </span>
                  {cell.onAction ? (
                    <button
                      type="button"
                      className="stitch-link-btn"
                      onClick={cell.onAction}
                    >
                      {cell.statusText}
                    </button>
                  ) : (
                    <span
                      className={`stitch-svc-val ${
                        cell.tone === 'ok'
                          ? 'u-ok'
                          : cell.tone === 'danger'
                            ? 'u-danger'
                            : cell.tone === 'warn'
                              ? 'u-warn'
                              : ''
                      }`}
                    >
                      {cell.statusText}
                    </span>
                  )}
                </div>
              ))}
            </div>
          </section>
        </div>
      </div>

      <ConfirmDialog
        open={confirmLiveOpen}
        title="确认立即整理"
        tone="warning"
        confirmLabel="立即整理"
        busyLabel="正在启动…"
        busy={triggerBusy === 'live'}
        description={`确定立即执行一次正式整理吗？引擎将扫描 ${backendLabel} 收件箱并执行刮削、重命名与入库操作。`}
        onCancel={() => {
          if (triggerBusy !== 'live') setConfirmLiveOpen(false);
        }}
        onConfirm={async () => {
          await runEngineAction('live', () => onTriggerRun(false));
          setConfirmLiveOpen(false);
        }}
      />
    </div>
  );
}
