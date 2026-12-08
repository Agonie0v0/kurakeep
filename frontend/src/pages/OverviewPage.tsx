import { useCallback, useEffect, useState } from 'react';
import {
  Activity,
  AlertTriangle,
  ArrowRight,
  Clock,
  Film,
  FolderCheck,
  HardDrive,
  Inbox,
  Play,
  RefreshCw,
  Server,
  Square,
  TestTube2,
  Trash2,
} from 'lucide-react';
import { CoverThumb } from '../components/CoverThumb';
import { useToast } from '../components/Toast';
import { Badge, Button, EmptyState, SectionCard, Skeleton } from '../components/ui';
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
  NavPage,
  SystemStatus,
} from '../types/api';

export interface OverviewPageProps {
  status: SystemStatus | null;
  onNavigate: (page: NavPage, subTab?: string) => void;
  onTriggerRun: (dryRun: boolean) => Promise<void>;
  onCancelRun: () => Promise<void>;
}

export function OverviewPage({
  status: liveStatus,
  onNavigate,
  onTriggerRun,
  onCancelRun,
}: OverviewPageProps) {
  const toast = useToast();
  const [data, setData] = useState<DashboardResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [triggerBusy, setTriggerBusy] = useState<'dry' | 'live' | 'cancel' | null>(null);

  const loadDashboard = useCallback(
    async (manual = false) => {
      if (manual) setRefreshing(true);
      try {
        const res = await api.getDashboard();
        setData(res);
      } catch (err) {
        toast.error('获取状态总览失败', err instanceof Error ? err.message : undefined);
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
    if (liveStatus && !liveStatus.running && liveStatus.last_run_at) {
      void loadDashboard(false);
    }
  }, [liveStatus?.running, liveStatus?.last_run_at, loadDashboard]);

  const effectiveStatus = liveStatus ?? data?.status ?? null;
  const isRunning = Boolean(effectiveStatus?.running);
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

  const handleCancel = async () => {
    setTriggerBusy('cancel');
    try {
      await onCancelRun();
    } finally {
      setTriggerBusy(null);
    }
  };

  const recentItems = (data?.recent ?? []).slice(0, 8);

  if (loading && !data) {
    return (
      <div className="view overview-stack">
        <Skeleton style={{ height: 112 }} />
        <div className="overview-health-grid">
          <Skeleton style={{ height: 78 }} />
          <Skeleton style={{ height: 78 }} />
          <Skeleton style={{ height: 78 }} />
        </div>
        <div className="overview-stats-grid">
          <Skeleton style={{ height: 92 }} />
          <Skeleton style={{ height: 92 }} />
          <Skeleton style={{ height: 92 }} />
          <Skeleton style={{ height: 92 }} />
          <Skeleton style={{ height: 92 }} />
        </div>
        <Skeleton style={{ height: 240 }} />
      </div>
    );
  }

  const engineDotClass = isRunning
    ? 'is-running'
    : effectiveStatus?.last_error
      ? 'is-error'
      : effectiveStatus?.configured
        ? 'is-ready'
        : 'is-warn';

  const engineStatusText = isRunning
    ? `运行中 · ${phaseLabel(effectiveStatus?.phase ?? '')}`
    : effectiveStatus?.last_error
      ? '最近执行存在异常'
      : effectiveStatus?.configured
        ? '引擎待命中'
        : '尚未完成配置';

  const opsUsed = effectiveStatus?.ops_used ?? 0;
  const maxOps = effectiveStatus?.max_ops ?? 0;

  return (
    <div className="view overview-stack">
      <header className="kk-page-head" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="kk-page-title">状态总览</h1>
          <p className="kk-page-sub">
            整理引擎运行控制、连接健康状态、14 天入库走势与最近整理动态
          </p>
        </div>
        <div className="kk-page-actions">
          <Button
            size="sm"
            variant="secondary"
            loading={refreshing}
            onClick={() => void loadDashboard(true)}
          >
            <RefreshCw
              size={14}
              className={refreshing ? 'kk-spin' : undefined}
              aria-hidden="true"
            />
            刷新数据
          </Button>
          <Button
            size="sm"
            variant="primary"
            onClick={() => onNavigate('inbox')}
          >
            <Inbox size={14} aria-hidden="true" />
            前往待整理
          </Button>
        </div>
      </header>

      {/* 整理引擎控制卡片 */}
      <SectionCard
        title="整理引擎控制台"
        subtitle={
          effectiveStatus?.scheduler_enabled
            ? `定时自动巡检已开启 · 下次巡检 ${formatShortTime(effectiveStatus.next_run_at)}`
            : `手动按需触发 · 上次运行 ${formatShortTime(effectiveStatus?.last_run_at)}`
        }
        actions={
          <div className="kk-toolbar-group">
            <Button
              size="sm"
              variant="secondary"
              loading={triggerBusy === 'dry'}
              disabled={isRunning || triggerBusy !== null}
              onClick={() => void handleQuickRun(true)}
            >
              <TestTube2 size={14} style={{ color: 'var(--accent)' }} aria-hidden="true" />
              安全干跑一轮
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={triggerBusy === 'live'}
              disabled={isRunning || triggerBusy !== null}
              onClick={() => void handleQuickRun(false)}
            >
              <Play size={14} aria-hidden="true" />
              正式整理一轮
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
                中止任务
              </Button>
            ) : null}
          </div>
        }
      >
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 12,
          }}
        >
          <div className="kk-toolbar-group" style={{ gap: 14 }}>
            <span className={`status-dot-label ${engineDotClass}`}>
              <span className="status-dot" aria-hidden="true" />
              {engineStatusText}
            </span>

            {effectiveStatus?.dry_run && isRunning ? (
              <Badge variant="warn">干跑预演模式</Badge>
            ) : null}

            {isRunning && effectiveStatus && effectiveStatus.total > 0 ? (
              <span className="tabular-nums muted" style={{ fontSize: 12 }}>
                条目进度：{effectiveStatus.processed} / {effectiveStatus.total}
              </span>
            ) : null}

            <span className="tabular-nums muted" style={{ fontSize: 12 }}>
              风控操作配额：{opsUsed} / {maxOps > 0 ? maxOps : '∞'}
            </span>
          </div>

          <div className="kk-toolbar-group" style={{ gap: 8 }}>
            <Button
              size="xs"
              variant="ghost"
              onClick={() => onNavigate('logs')}
            >
              查看运行日志
              <ArrowRight size={13} aria-hidden="true" />
            </Button>
            <Button
              size="xs"
              variant="ghost"
              onClick={() => onNavigate('inbox')}
            >
              前往待整理
              <ArrowRight size={13} aria-hidden="true" />
            </Button>
          </div>
        </div>

        {effectiveStatus?.last_error ? (
          <div className="update-alert" style={{ marginTop: 12 }}>
            <span
              style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: 6,
                fontWeight: 600,
              }}
            >
              <AlertTriangle size={14} aria-hidden="true" />
              最近异常：{effectiveStatus.last_error}
            </span>
          </div>
        ) : null}
      </SectionCard>

      {/* 健康连接状态三栏 */}
      <div className="overview-health-grid">
        <button
          type="button"
          onClick={() => onNavigate('settings', 'storage')}
          className="kk-stat-tile"
          style={{ textAlign: 'left' }}
        >
          <div className="kk-stat-label">
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
              <HardDrive size={14} style={{ color: 'var(--accent)' }} aria-hidden="true" />
              存储后端
            </span>
            <span
              className={`status-dot-label ${
                data?.storage_ok
                  ? 'is-ok'
                  : effectiveStatus?.configured
                    ? 'is-warn'
                    : 'is-idle'
              }`}
            >
              <span className="status-dot" aria-hidden="true" />
              {data?.storage_ok
                ? '连通正常'
                : effectiveStatus?.configured
                  ? '连接异常'
                  : '未配置'}
            </span>
          </div>
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 8,
            }}
          >
            <span style={{ fontSize: 16, fontWeight: 700, color: 'var(--ink)' }}>
              {effectiveStatus?.backend
                ? effectiveStatus.backend.toUpperCase()
                : '未选择'}
            </span>
            <span
              style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: 4,
                fontSize: 11.5,
                color: 'var(--accent)',
                fontWeight: 600,
              }}
            >
              存储设置
              <ArrowRight size={12} aria-hidden="true" />
            </span>
          </div>
        </button>

        <button
          type="button"
          onClick={() => onNavigate('settings', 'metatube')}
          className="kk-stat-tile"
          style={{ textAlign: 'left' }}
        >
          <div className="kk-stat-label">
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
              <Server size={14} style={{ color: 'var(--coral)' }} aria-hidden="true" />
              MetaTube 刮削
            </span>
            <span
              className={`status-dot-label ${
                !effectiveStatus?.metatube_enabled
                  ? 'is-idle'
                  : data?.metatube_ok
                    ? 'is-ok'
                    : 'is-error'
              }`}
            >
              <span className="status-dot" aria-hidden="true" />
              {!effectiveStatus?.metatube_enabled
                ? '已停用'
                : data?.metatube_ok
                  ? '服务在线'
                  : '不可达'}
            </span>
          </div>
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 8,
            }}
          >
            <span style={{ fontSize: 16, fontWeight: 700, color: 'var(--ink)' }}>
              {effectiveStatus?.metatube_enabled ? '已启用' : '已关闭'}
            </span>
            <span
              style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: 4,
                fontSize: 11.5,
                color: 'var(--accent)',
                fontWeight: 600,
              }}
            >
              刮削设置
              <ArrowRight size={12} aria-hidden="true" />
            </span>
          </div>
        </button>

        <button
          type="button"
          onClick={() => onNavigate('settings', 'engine')}
          className="kk-stat-tile"
          style={{ textAlign: 'left' }}
        >
          <div className="kk-stat-label">
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
              <Clock size={14} style={{ color: 'var(--accent)' }} aria-hidden="true" />
              调度策略
            </span>
            <Badge
              variant={
                isRunning
                  ? 'brand-solid'
                  : effectiveStatus?.scheduler_enabled
                    ? 'ok'
                    : 'neutral'
              }
            >
              {isRunning
                ? phaseLabel(effectiveStatus?.phase ?? '')
                : effectiveStatus?.scheduler_enabled
                  ? '自动巡检'
                  : '手动触发'}
            </Badge>
          </div>
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 8,
            }}
          >
            <span
              className="tabular-nums kk-truncate"
              style={{ fontSize: 13, fontWeight: 600, color: 'var(--ink)' }}
            >
              {effectiveStatus?.scheduler_enabled
                ? `下次：${formatShortTime(effectiveStatus.next_run_at)}`
                : `上次：${formatShortTime(effectiveStatus?.last_run_at)}`}
            </span>
            <span
              style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: 4,
                fontSize: 11.5,
                color: 'var(--accent)',
                fontWeight: 600,
                flexShrink: 0,
              }}
            >
              引擎配置
              <ArrowRight size={12} aria-hidden="true" />
            </span>
          </div>
        </button>
      </div>

      {/* 5 项核心统计指标 */}
      <div className="overview-stats-grid">
        <div className="kk-stat-tile">
          <div className="kk-stat-label">
            <span>总入库</span>
            <FolderCheck size={14} style={{ color: 'var(--emerald)' }} aria-hidden="true" />
          </div>
          <div className="kk-stat-value">{totals.total_ingested}</div>
          <div className="kk-stat-meta">正式入库累计</div>
        </div>

        <div className="kk-stat-tile">
          <div className="kk-stat-label">
            <span>日区</span>
            <Film size={14} style={{ color: 'var(--coral)' }} aria-hidden="true" />
          </div>
          <div className="kk-stat-value" style={{ color: 'var(--coral)' }}>
            {totals.jav_ingested}
          </div>
          <div className="kk-stat-meta">刮削命名归档</div>
        </div>

        <div className="kk-stat-tile">
          <div className="kk-stat-label">
            <span>国产</span>
            <Activity size={14} style={{ color: 'var(--accent)' }} aria-hidden="true" />
          </div>
          <div className="kk-stat-value" style={{ color: 'var(--accent)' }}>
            {totals.cn_ingested}
          </div>
          <div className="kk-stat-meta">去广告标准化</div>
        </div>

        <button
          type="button"
          onClick={() => onNavigate('inbox')}
          className="kk-stat-tile"
          style={{ textAlign: 'left' }}
        >
          <div className="kk-stat-label">
            <span>待确认</span>
            <Inbox size={14} style={{ color: 'var(--amber)' }} aria-hidden="true" />
          </div>
          <div className="kk-stat-value">{totals.pending_review}</div>
          <div
            className="kk-stat-meta"
            style={{
              display: 'inline-flex',
              alignItems: 'center',
              gap: 4,
              color: 'var(--accent)',
              fontWeight: 600,
            }}
          >
            前往处理
            <ArrowRight size={12} aria-hidden="true" />
          </div>
        </button>

        <div className="kk-stat-tile">
          <div className="kk-stat-label">
            <span>清理垃圾文件</span>
            <Trash2 size={14} style={{ color: 'var(--danger)' }} aria-hidden="true" />
          </div>
          <div className="kk-stat-value">{totals.deleted_junk}</div>
          <div className="kk-stat-meta">推广图 / 文本 / 样本视频</div>
        </div>
      </div>

      {/* 14 天入库活动柱状图 */}
      <SectionCard
        title="近 14 天入库走势"
        subtitle="日区番号入库与国产洗名入库每日分布"
        actions={
          <div className="kk-toolbar-group" style={{ gap: 14, fontSize: 12 }}>
            <span className="status-dot-label">
              <span
                className="status-dot"
                style={{ background: 'var(--accent)', borderRadius: 2 }}
                aria-hidden="true"
              />
              国产洗名
            </span>
            <span className="status-dot-label">
              <span
                className="status-dot"
                style={{ background: 'var(--coral)', borderRadius: 2 }}
                aria-hidden="true"
              />
              日区番号
            </span>
          </div>
        }
      >
        <ActivityBars14d items={data?.daily_14d ?? []} />
      </SectionCard>

      {/* 最近 8 条入库动态 */}
      <SectionCard
        title="最近入库动态"
        subtitle="展示最近 8 条整理记录，点击任意行进入全量入库历史审计"
        actions={
          <Button size="xs" variant="ghost" onClick={() => onNavigate('history')}>
            查看全部历史
            <ArrowRight size={13} aria-hidden="true" />
          </Button>
        }
        bodyClassName=""
      >
        {recentItems.length === 0 ? (
          <div style={{ padding: 20 }}>
            <EmptyState
              compact
              icon={<Film size={20} />}
              title="暂无近期入库动态"
              description="完成存储后端配置后，可前往「待整理工作台」按需预览整理，或运行一次安全干跑。"
              actions={
                <>
                  <Button
                    size="sm"
                    variant="primary"
                    onClick={() => onNavigate('inbox')}
                  >
                    前往待整理
                  </Button>
                  <Button
                    size="sm"
                    variant="secondary"
                    onClick={() => onNavigate('settings', 'storage')}
                  >
                    检查存储设置
                  </Button>
                </>
              }
            />
          </div>
        ) : (
          <div className="history-list" style={{ border: 0, borderRadius: 0 }}>
            {recentItems.map((item) => {
              const isJav = item.media_type === 'jav';
              const isDry = isTruthyFlag(item.dry_run);
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => onNavigate('history')}
                  className="history-row"
                  style={{ width: '100%', textAlign: 'left' }}
                >
                  {isJav ? (
                    <CoverThumb
                      provider={item.jav_provider}
                      movieId={item.jav_id}
                      kind="thumb"
                    />
                  ) : item.cover_file ? (
                    <CoverThumb
                      src={buildCnCoverUrl(item.id, item.cover_file)}
                      alt={item.jav_title || item.original_name}
                    />
                  ) : (
                    <CoverThumb alt={item.jav_title || item.original_name} />
                  )}

                  <div className="history-row-main">
                    <div className="kk-toolbar-group" style={{ gap: 6 }}>
                      <Badge variant={isJav ? 'coral-solid' : 'brand-solid'}>
                        {isJav ? item.jav_number || '日区' : '国产'}
                      </Badge>
                      {item.jav_suffix ? (
                        <Badge variant="neutral">{item.jav_suffix}</Badge>
                      ) : null}
                      <Badge variant={isDry ? 'warn' : 'ok'}>
                        {isDry ? '干跑' : actionLabel(item.action)}
                      </Badge>
                      <span
                        className="kk-truncate"
                        style={{
                          fontSize: 13.5,
                          fontWeight: 600,
                          color: 'var(--ink)',
                          maxWidth: 420,
                        }}
                      >
                        {item.jav_title || item.original_name}
                      </span>
                    </div>

                    <div className="history-row-meta kk-mono">
                      <span className="kk-truncate" style={{ maxWidth: 260 }}>
                        {item.original_name}
                      </span>
                      <ArrowRight size={12} aria-hidden="true" />
                      <span
                        className="kk-truncate"
                        style={{ color: 'var(--accent)', maxWidth: 360 }}
                      >
                        {item.target_dir || item.message || '—'}
                      </span>
                    </div>
                  </div>

                  <div className="history-row-actions">
                    <span className="tabular-nums muted" style={{ fontSize: 12 }}>
                      {formatTimestamp(item.ts)}
                    </span>
                    <ArrowRight size={14} className="muted" aria-hidden="true" />
                  </div>
                </button>
              );
            })}
          </div>
        )}
      </SectionCard>
    </div>
  );
}

function ActivityBars14d({ items }: { items: DailyStat[] }) {
  const [hoveredIdx, setHoveredIdx] = useState<number | null>(null);

  if (!items || items.length === 0) {
    return (
      <EmptyState
        compact
        icon={<Activity size={18} />}
        title="暂无 14 天入库统计"
        description="执行整理或干跑后，每日日区与国产入库数量将展示在此趋势图中。"
      />
    );
  }

  const series = items.slice(-14);
  const maxVal = Math.max(
    1,
    ...series.map((d) => Math.max(0, d.jav || 0) + Math.max(0, d.cn || 0)),
  );
  const activeDay = hoveredIdx !== null ? series[hoveredIdx] : null;

  return (
    <div>
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          minHeight: 22,
          marginBottom: 4,
          fontSize: 12,
        }}
      >
        {activeDay ? (
          <div className="kk-toolbar-group tabular-nums" style={{ gap: 12 }}>
            <strong style={{ color: 'var(--ink)' }}>{activeDay.date}</strong>
            <span style={{ color: 'var(--coral)' }}>日区：{activeDay.jav}</span>
            <span style={{ color: 'var(--accent)' }}>国产：{activeDay.cn}</span>
            <span style={{ color: 'var(--amber)' }}>待确认：{activeDay.review}</span>
          </div>
        ) : (
          <span className="muted">悬停或聚焦柱状条查看每日明细</span>
        )}
        <span className="tabular-nums muted">峰值 {maxVal} 部/日</span>
      </div>

      <div
        className="overview-chart-bars"
        style={{
          gridTemplateColumns: `repeat(${series.length}, minmax(0, 1fr))`,
        }}
        role="img"
        aria-label="近 14 天日区与国产入库柱状图"
      >
        {series.map((day, idx) => {
          const jav = Math.max(0, day.jav || 0);
          const cn = Math.max(0, day.cn || 0);
          const total = jav + cn;
          const heightPct = total > 0 ? Math.max(6, Math.round((total / maxVal) * 100)) : 4;
          const javPct = total > 0 ? Math.round((jav / total) * 100) : 0;
          const label = day.date.length >= 10 ? day.date.slice(5) : day.date;

          return (
            <div
              key={day.date}
              className="overview-chart-col"
              tabIndex={0}
              title={`${day.date} · 日区 ${jav} · 国产 ${cn} · 待确认 ${day.review}`}
              onMouseEnter={() => setHoveredIdx(idx)}
              onMouseLeave={() => setHoveredIdx(null)}
              onFocus={() => setHoveredIdx(idx)}
              onBlur={() => setHoveredIdx(null)}
              style={{ outline: 'none', cursor: 'pointer' }}
            >
              <div
                style={{
                  flex: 1,
                  width: '100%',
                  display: 'flex',
                  alignItems: 'flex-end',
                  justifyContent: 'center',
                }}
              >
                <div
                  className="overview-chart-bar"
                  style={{
                    height: `${heightPct}%`,
                    background:
                      total === 0
                        ? 'var(--subtle)'
                        : javPct === 0
                          ? 'var(--accent)'
                          : javPct === 100
                            ? 'var(--coral)'
                            : `linear-gradient(to bottom, var(--coral) ${javPct}%, var(--accent) ${javPct}%)`,
                    opacity: hoveredIdx !== null && hoveredIdx !== idx ? 0.58 : 1,
                  }}
                />
              </div>
              <span
                className="tabular-nums muted"
                style={{
                  fontSize: 10.5,
                  whiteSpace: 'nowrap',
                  opacity:
                    series.length <= 7 || idx % 2 === 0 || hoveredIdx === idx ? 1 : 0.45,
                }}
              >
                {label}
              </span>
            </div>
          );
        })}
      </div>
    </div>
  );
}
