import { useCallback, useEffect, useState } from 'react';
import {
  Activity,
  ArrowRight,
  Clock,
  Film,
  FolderCheck,
  HardDrive,
  Inbox,
  Play,
  RefreshCw,
  Server,
  TestTube2,
  Trash2,
} from 'lucide-react';
import { CoverThumb } from '../components/CoverThumb';
import { HistoryDetailDrawer } from '../components/HistoryDetailDrawer';
import { Badge, Button, Card, EmptyState, Skeleton } from '../components/ui';
import { useToast } from '../components/Toast';
import { api, buildCnCoverUrl } from '../lib/api';
import {
  actionLabel,
  formatShortTime,
  formatTimestamp,
  isTruthyFlag,
  phaseLabel,
} from '../lib/format';
import type {
  DailyStat,
  DashboardResponse,
  HistoryItem,
  NavPage,
  SystemStatus,
} from '../types/api';

interface OverviewPageProps {
  liveStatus: SystemStatus | null;
  onNavigate: (page: NavPage) => void;
  onTriggerRun: (dryRun: boolean) => Promise<void>;
}

export function OverviewPage({
  liveStatus,
  onNavigate,
  onTriggerRun,
}: OverviewPageProps) {
  const toast = useToast();
  const [data, setData] = useState<DashboardResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [selectedHistory, setSelectedHistory] = useState<HistoryItem | null>(null);
  const [triggerBusy, setTriggerBusy] = useState<'dry' | 'live' | null>(null);

  const loadDashboard = useCallback(async () => {
    try {
      const res = await api.getDashboard();
      setData(res);
    } catch (err) {
      toast.error('获取仪表盘数据失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void loadDashboard();
  }, [loadDashboard]);

  // Refresh dashboard automatically when a run finishes
  useEffect(() => {
    if (liveStatus && !liveStatus.running && liveStatus.last_run_at) {
      void loadDashboard();
    }
  }, [liveStatus?.running, liveStatus?.last_run_at, loadDashboard]);

  const status = liveStatus ?? data?.status ?? null;
  const totals = data?.totals ?? {
    total_ingested: 0,
    jav_ingested: 0,
    cn_ingested: 0,
    pending_review: 0,
    deleted_junk: 0,
  };

  const handleQuickRun = async (dryRun: boolean) => {
    setTriggerBusy(dryRun ? 'dry' : 'live');
    try {
      await onTriggerRun(dryRun);
    } finally {
      setTriggerBusy(null);
    }
  };

  if (loading && !data) {
    return (
      <div className="space-y-6">
        <div className="grid gap-4 md:grid-cols-3">
          <Skeleton className="h-24 w-full" />
          <Skeleton className="h-24 w-full" />
          <Skeleton className="h-24 w-full" />
        </div>
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-5">
          <Skeleton className="h-24 w-full" />
          <Skeleton className="h-24 w-full" />
          <Skeleton className="h-24 w-full" />
          <Skeleton className="h-24 w-full" />
          <Skeleton className="h-24 w-full" />
        </div>
        <Skeleton className="h-72 w-full" />
      </div>
    );
  }

  return (
    <div className="space-y-6">
      {/* Header & Quick Actions */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight text-[var(--text-primary)]">
            总览仪表盘
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-secondary)]">
            服务健康状态、14 天入库走势与最近媒体整理动态
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            variant="secondary"
            onClick={() => void loadDashboard()}
          >
            <RefreshCw className="h-3.5 w-3.5" />
            刷新数据
          </Button>
          <Button
            size="sm"
            variant="secondary"
            loading={triggerBusy === 'dry'}
            disabled={Boolean(status?.running)}
            onClick={() => void handleQuickRun(true)}
          >
            <TestTube2 className="h-3.5 w-3.5 text-[var(--brand)]" />
            干跑一轮
          </Button>
          <Button
            size="sm"
            variant="primary"
            loading={triggerBusy === 'live'}
            disabled={Boolean(status?.running)}
            onClick={() => void handleQuickRun(false)}
          >
            <Play className="h-3.5 w-3.5" />
            正式整理
          </Button>
        </div>
      </div>

      {/* Health Lights */}
      <div className="grid gap-4 md:grid-cols-3">
        <div className="kk-card flex items-center justify-between gap-3 px-4 py-3.5">
          <div className="flex items-center gap-3">
            <div className="flex h-9 w-9 items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-subtle)] text-[var(--brand)]">
              <HardDrive className="h-4 w-4" />
            </div>
            <div>
              <p className="text-xs font-medium text-[var(--text-muted)]">存储后端</p>
              <p className="text-sm font-semibold text-[var(--text-primary)]">
                {status?.backend ? status.backend.toUpperCase() : '未选择'}
              </p>
            </div>
          </div>
          <Badge variant={data?.storage_ok ? 'ok' : status?.configured ? 'warn' : 'neutral'}>
            <span
              className={`h-1.5 w-1.5 rounded-full ${
                data?.storage_ok
                  ? 'bg-[var(--ok)]'
                  : status?.configured
                    ? 'bg-[var(--warn)]'
                    : 'bg-[var(--text-muted)]'
              }`}
            />
            {data?.storage_ok
              ? '连通正常'
              : status?.configured
                ? '连接异常'
                : '未配置'}
          </Badge>
        </div>

        <div className="kk-card flex items-center justify-between gap-3 px-4 py-3.5">
          <div className="flex items-center gap-3">
            <div className="flex h-9 w-9 items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-subtle)] text-[var(--coral)]">
              <Server className="h-4 w-4" />
            </div>
            <div>
              <p className="text-xs font-medium text-[var(--text-muted)]">MetaTube 刮削</p>
              <p className="text-sm font-semibold text-[var(--text-primary)]">
                {status?.metatube_enabled ? '已启用' : '已关闭'}
              </p>
            </div>
          </div>
          <Badge
            variant={
              !status?.metatube_enabled
                ? 'neutral'
                : data?.metatube_ok
                  ? 'ok'
                  : 'danger'
            }
          >
            <span
              className={`h-1.5 w-1.5 rounded-full ${
                !status?.metatube_enabled
                  ? 'bg-[var(--text-muted)]'
                  : data?.metatube_ok
                    ? 'bg-[var(--ok)]'
                    : 'bg-[var(--danger)]'
              }`}
            />
            {!status?.metatube_enabled
              ? '已停用'
              : data?.metatube_ok
                ? '服务在线'
                : '不可达'}
          </Badge>
        </div>

        <div className="kk-card flex items-center justify-between gap-3 px-4 py-3.5">
          <div className="flex items-center gap-3">
            <div className="flex h-9 w-9 items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-subtle)] text-[var(--info)]">
              <Clock className="h-4 w-4" />
            </div>
            <div className="min-w-0">
              <p className="text-xs font-medium text-[var(--text-muted)]">定时调度器</p>
              <p className="truncate tabular-nums text-xs font-medium text-[var(--text-primary)]">
                {status?.scheduler_enabled
                  ? `下次：${formatShortTime(status.next_run_at)}`
                  : `上次：${formatShortTime(status?.last_run_at)}`}
              </p>
            </div>
          </div>
          <Badge variant={status?.running ? 'brand-solid' : status?.scheduler_enabled ? 'ok' : 'neutral'}>
            {status?.running
              ? phaseLabel(status.phase)
              : status?.scheduler_enabled
                ? '自动巡检'
                : '手动触发'}
          </Badge>
        </div>
      </div>

      {/* KPI Metrics */}
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-5">
        <KpiCard
          label="总入库影片"
          value={totals.total_ingested}
          icon={<FolderCheck className="h-4 w-4 text-[var(--ok)]" />}
          hint="正式入库累计"
        />
        <KpiCard
          label="日区番号入库"
          value={totals.jav_ingested}
          icon={<Film className="h-4 w-4 text-[var(--coral)]" />}
          hint="刮削命名归档"
          accent="coral"
        />
        <KpiCard
          label="国产洗名入库"
          value={totals.cn_ingested}
          icon={<Activity className="h-4 w-4 text-[var(--brand)]" />}
          hint="去广告标准化"
          accent="brand"
        />
        <button
          type="button"
          onClick={() => onNavigate('workbench')}
          className="kk-card flex flex-col justify-between p-4 text-left transition-colors hover:bg-[var(--bg-hover)]"
        >
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs font-medium text-[var(--text-secondary)]">
              待确认队列
            </span>
            <Inbox className="h-4 w-4 text-[var(--warn)]" />
          </div>
          <div className="mt-2 flex items-baseline justify-between">
            <span className="tabular-nums text-2xl font-semibold text-[var(--text-primary)]">
              {totals.pending_review}
            </span>
            <span className="inline-flex items-center gap-1 text-xs font-medium text-[var(--brand)]">
              处理
              <ArrowRight className="h-3 w-3" />
            </span>
          </div>
        </button>
        <KpiCard
          label="已清理垃圾"
          value={totals.deleted_junk}
          icon={<Trash2 className="h-4 w-4 text-[var(--danger)]" />}
          hint="推广图 / 文本 / 小视频"
        />
      </div>

      {/* 14-day Stacked Bar Chart */}
      <Card
        title="近 14 天入库走势"
        subtitle="日区番号入库（锈珊瑚）与国产洗名入库（矿物青）每日对比"
        actions={
          <div className="flex items-center gap-4 text-xs text-[var(--text-secondary)]">
            <span className="flex items-center gap-1.5">
              <span className="h-2.5 w-2.5 rounded-sm bg-[var(--brand)]" />
              国产洗名
            </span>
            <span className="flex items-center gap-1.5">
              <span className="h-2.5 w-2.5 rounded-sm bg-[var(--coral)]" />
              日区番号
            </span>
          </div>
        }
      >
        <StackedChart14d items={data?.daily_14d ?? []} />
      </Card>

      {/* Recent Ingested Activity */}
      <Card
        title="最近入库动态"
        subtitle="点击任意记录可展开保留文件、清理垃圾清单与刮削详情"
        actions={
          <Button size="xs" variant="ghost" onClick={() => onNavigate('history')}>
            查看全部历史
            <ArrowRight className="h-3.5 w-3.5" />
          </Button>
        }
      >
        {!data?.recent || data.recent.length === 0 ? (
          <EmptyState
            icon={<Film className="h-5 w-5" />}
            title="暂无近期入库动态"
            description="完成存储后端与路径配置后，可以先运行一次「干跑一轮」或在工作台扫描下载目录查看整理效果。"
            actions={
              <>
                <Button size="sm" variant="primary" onClick={() => onNavigate('workbench')}>
                  前往预演工作台
                </Button>
                <Button size="sm" variant="secondary" onClick={() => onNavigate('settings')}>
                  检查系统设置
                </Button>
              </>
            }
          />
        ) : (
          <div className="divide-y divide-[var(--border-subtle)]">
            {data.recent.map((item) => {
              const isJav = item.media_type === 'jav';
              const isDry = isTruthyFlag(item.dry_run);
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => setSelectedHistory(item)}
                  className="flex w-full items-center gap-3.5 py-3 text-left transition-colors hover:bg-[var(--bg-subtle)] sm:px-2"
                >
                  {isJav ? (
                    <CoverThumb
                      provider={item.jav_provider}
                      movieId={item.jav_id}
                      kind="thumb"
                      className="h-14 w-20"
                    />
                  ) : item.cover_file ? (
                    <CoverThumb
                      src={buildCnCoverUrl(item.id, item.cover_file)}
                      alt={item.jav_title || item.original_name}
                      className="h-14 w-20"
                    />
                  ) : (
                    <div className="flex h-14 w-20 shrink-0 items-center justify-center rounded-lg border border-[var(--brand-soft-border)] bg-[var(--brand-soft)] text-xs font-semibold text-[var(--brand)]">
                      国产
                    </div>
                  )}

                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <Badge variant={isJav ? 'coral-solid' : 'brand-solid'}>
                        {isJav ? item.jav_number || '日区' : '国产'}
                      </Badge>
                      {item.jav_suffix ? (
                        <Badge variant="neutral">{item.jav_suffix}</Badge>
                      ) : null}
                      <Badge variant={isDry ? 'warn' : 'ok'}>
                        {isDry ? '干跑' : actionLabel(item.action)}
                      </Badge>
                      <span className="truncate text-sm font-medium text-[var(--text-primary)]">
                        {item.jav_title || item.original_name}
                      </span>
                    </div>

                    <div className="flex flex-wrap items-center gap-1.5 font-mono text-xs text-[var(--text-secondary)]">
                      <span className="max-w-[260px] truncate text-[var(--text-muted)]">
                        {item.original_name}
                      </span>
                      <ArrowRight className="h-3 w-3 shrink-0 text-[var(--text-muted)]" />
                      <span className="truncate text-[var(--brand)]">
                        {item.target_dir || item.message || '—'}
                      </span>
                    </div>
                  </div>

                  <div className="hidden shrink-0 text-right tabular-nums text-xs text-[var(--text-muted)] md:block">
                    {formatTimestamp(item.ts)}
                  </div>
                </button>
              );
            })}
          </div>
        )}
      </Card>

      <HistoryDetailDrawer
        item={selectedHistory}
        onClose={() => setSelectedHistory(null)}
        onItemUpdated={(updated) => {
          setSelectedHistory(updated);
          setData((prev) =>
            prev
              ? {
                  ...prev,
                  recent: prev.recent.map((r) => (r.id === updated.id ? updated : r)),
                }
              : prev,
          );
        }}
      />
    </div>
  );
}

function KpiCard({
  label,
  value,
  icon,
  hint,
  accent,
}: {
  label: string;
  value: number;
  icon: React.ReactNode;
  hint: string;
  accent?: 'brand' | 'coral';
}) {
  return (
    <div className="kk-card flex flex-col justify-between p-4">
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs font-medium text-[var(--text-secondary)]">{label}</span>
        {icon}
      </div>
      <div className="mt-2 flex items-baseline justify-between gap-2">
        <span
          className={`tabular-nums text-2xl font-semibold ${
            accent === 'coral'
              ? 'text-[var(--coral)]'
              : accent === 'brand'
                ? 'text-[var(--brand)]'
                : 'text-[var(--text-primary)]'
          }`}
        >
          {value}
        </span>
        <span className="text-[11px] text-[var(--text-muted)]">{hint}</span>
      </div>
    </div>
  );
}

function StackedChart14d({ items }: { items: DailyStat[] }) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  if (!items || items.length === 0) {
    return (
      <div className="flex h-48 items-center justify-center text-xs text-[var(--text-muted)]">
        暂无 14 天入库统计数据
      </div>
    );
  }

  const width = 760;
  const height = 220;
  const padLeft = 36;
  const padRight = 14;
  const padTop = 16;
  const padBottom = 28;
  const innerW = width - padLeft - padRight;
  const innerH = height - padTop - padBottom;

  const maxTotal = Math.max(
    4,
    ...items.map((d) => (d.jav || 0) + (d.cn || 0)),
  );
  const yStep = Math.ceil(maxTotal / 4);
  const yMax = yStep * 4;
  const colW = innerW / items.length;
  const barW = Math.min(28, Math.max(10, colW * 0.56));

  const hovered = hoverIdx !== null ? items[hoverIdx] : null;

  return (
    <div className="relative w-full">
      <svg
        viewBox={`0 0 ${width} ${height}`}
        className="h-56 w-full select-none overflow-visible"
        role="img"
        aria-label="近14天日区与国产入库堆叠柱状图"
      >
        {[0, 1, 2, 3, 4].map((step) => {
          const val = step * yStep;
          const y = padTop + innerH - (val / yMax) * innerH;
          return (
            <g key={step}>
              <line
                x1={padLeft}
                x2={width - padRight}
                y1={y}
                y2={y}
                stroke="var(--border-subtle)"
                strokeDasharray={step === 0 ? undefined : '3 3'}
                strokeWidth="1"
              />
              <text
                x={padLeft - 8}
                y={y + 4}
                textAnchor="end"
                className="tabular-nums fill-[var(--text-muted)] text-[10px]"
              >
                {val}
              </text>
            </g>
          );
        })}

        {items.map((day, idx) => {
          const javVal = Math.max(0, day.jav || 0);
          const cnVal = Math.max(0, day.cn || 0);
          const cnH = (cnVal / yMax) * innerH;
          const javH = (javVal / yMax) * innerH;
          const x = padLeft + idx * colW + (colW - barW) / 2;
          const cnY = padTop + innerH - cnH;
          const javY = cnY - javH;
          const label = day.date.length >= 10 ? day.date.slice(5) : day.date;
          const isActive = hoverIdx === idx;

          return (
            <g
              key={day.date}
              onMouseEnter={() => setHoverIdx(idx)}
              onMouseLeave={() => setHoverIdx(null)}
              onFocus={() => setHoverIdx(idx)}
              onBlur={() => setHoverIdx(null)}
              tabIndex={0}
              className="cursor-pointer outline-none"
            >
              <rect
                x={padLeft + idx * colW}
                y={padTop}
                width={colW}
                height={innerH}
                fill={isActive ? 'var(--bg-subtle)' : 'transparent'}
                rx="4"
              />
              {cnH > 0 ? (
                <rect
                  x={x}
                  y={cnY}
                  width={barW}
                  height={cnH}
                  fill="var(--brand)"
                  rx={javH > 0 ? 0 : 3}
                />
              ) : null}
              {javH > 0 ? (
                <rect
                  x={x}
                  y={javY}
                  width={barW}
                  height={javH}
                  fill="var(--coral)"
                  rx="3"
                />
              ) : null}
              <text
                x={padLeft + idx * colW + colW / 2}
                y={height - 8}
                textAnchor="middle"
                className="tabular-nums fill-[var(--text-muted)] text-[10px]"
              >
                {idx % 2 === 0 || items.length <= 7 ? label : ''}
              </text>
            </g>
          );
        })}
      </svg>

      {hovered && hoverIdx !== null ? (
        <div
          className="kk-popover pointer-events-none absolute top-2 right-2 z-10 px-3 py-2 text-xs"
        >
          <p className="font-semibold tabular-nums text-[var(--text-primary)]">
            {hovered.date}
          </p>
          <div className="mt-1 space-y-0.5 tabular-nums text-[var(--text-secondary)]">
            <p className="flex items-center justify-between gap-4">
              <span className="flex items-center gap-1.5">
                <span className="h-2 w-2 rounded-full bg-[var(--coral)]" />
                日区入库
              </span>
              <span className="font-semibold text-[var(--text-primary)]">{hovered.jav}</span>
            </p>
            <p className="flex items-center justify-between gap-4">
              <span className="flex items-center gap-1.5">
                <span className="h-2 w-2 rounded-full bg-[var(--brand)]" />
                国产入库
              </span>
              <span className="font-semibold text-[var(--text-primary)]">{hovered.cn}</span>
            </p>
            <p className="flex items-center justify-between gap-4">
              <span className="flex items-center gap-1.5">
                <span className="h-2 w-2 rounded-full bg-[var(--warn)]" />
                待确认
              </span>
              <span className="font-semibold text-[var(--text-primary)]">{hovered.review}</span>
            </p>
          </div>
        </div>
      ) : null}
    </div>
  );
}
