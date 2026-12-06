import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Activity,
  Play,
  RefreshCw,
  Search,
  Square,
  Terminal,
  TestTube2,
} from 'lucide-react';
import { useToast } from '../components/Toast';
import { Badge, Button, Card, EmptyState, Skeleton } from '../components/ui';
import { api } from '../lib/api';
import {
  formatDuration,
  formatShortTime,
  formatTimestamp,
  phaseLabel,
} from '../lib/format';
import type { LogEntry, RunRecord, SystemStatus } from '../types/api';

interface TasksPageProps {
  liveStatus: SystemStatus | null;
  liveLogs: LogEntry[];
  sseConnected: boolean;
  onTriggerRun: (dryRun: boolean) => Promise<void>;
  onCancelRun: () => Promise<void>;
}

export function TasksPage({
  liveStatus,
  liveLogs,
  sseConnected,
  onTriggerRun,
  onCancelRun,
}: TasksPageProps) {
  const toast = useToast();
  const [runs, setRuns] = useState<RunRecord[]>([]);
  const [historyLogs, setHistoryLogs] = useState<LogEntry[]>([]);
  const [runsLoading, setRunsLoading] = useState(true);
  const [logsLoading, setLogsLoading] = useState(true);
  const [levelFilter, setLevelFilter] = useState('');
  const [keyword, setKeyword] = useState('');
  const [autoScroll, setAutoScroll] = useState(true);
  const [busyAction, setBusyAction] = useState<'dry' | 'live' | 'cancel' | null>(null);
  const logEndRef = useRef<HTMLDivElement | null>(null);

  const loadRuns = useCallback(async () => {
    setRunsLoading(true);
    try {
      const res = await api.getRuns(30);
      setRuns(Array.isArray(res.items) ? res.items : []);
    } catch (err) {
      toast.error('加载运行批次失败', err instanceof Error ? err.message : undefined);
    } finally {
      setRunsLoading(false);
    }
  }, [toast]);

  const loadLogs = useCallback(async () => {
    setLogsLoading(true);
    try {
      const res = await api.getLogs({
        limit: 200,
        level: levelFilter,
        q: keyword.trim(),
      });
      setHistoryLogs(Array.isArray(res.items) ? res.items : []);
    } catch (err) {
      toast.error('加载日志失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLogsLoading(false);
    }
  }, [levelFilter, keyword, toast]);

  useEffect(() => {
    void loadRuns();
  }, [loadRuns]);

  useEffect(() => {
    void loadLogs();
  }, [loadLogs]);

  // Reload runs table when an active run ends
  useEffect(() => {
    if (liveStatus && !liveStatus.running && liveStatus.last_run_at) {
      void loadRuns();
    }
  }, [liveStatus?.running, liveStatus?.last_run_at, loadRuns]);

  const mergedLogs = useMemo(() => {
    const map = new Map<string, LogEntry>();
    for (const item of historyLogs) {
      const key = item.id > 0 ? `id:${item.id}` : `${item.ts}-${item.module}-${item.message}`;
      map.set(key, item);
    }
    for (const item of liveLogs) {
      if (levelFilter && item.level.toUpperCase() !== levelFilter) continue;
      if (
        keyword.trim() &&
        !`${item.module} ${item.message}`.toLowerCase().includes(keyword.trim().toLowerCase())
      ) {
        continue;
      }
      const key = item.id > 0 ? `id:${item.id}` : `${item.ts}-${item.module}-${item.message}`;
      map.set(key, item);
    }
    return Array.from(map.values()).slice(-300);
  }, [historyLogs, liveLogs, levelFilter, keyword]);

  useEffect(() => {
    if (autoScroll && logEndRef.current) {
      logEndRef.current.scrollIntoView({ block: 'end' });
    }
  }, [mergedLogs.length, autoScroll]);

  const progressPct =
    liveStatus && liveStatus.total > 0
      ? Math.min(100, Math.round((liveStatus.processed / liveStatus.total) * 100))
      : 0;
  const opsPct =
    liveStatus && liveStatus.max_ops > 0
      ? Math.min(100, Math.round((liveStatus.ops_used / liveStatus.max_ops) * 100))
      : 0;

  const runAction = async (kind: 'dry' | 'live' | 'cancel') => {
    setBusyAction(kind);
    try {
      if (kind === 'cancel') await onCancelRun();
      else await onTriggerRun(kind === 'dry');
    } finally {
      setBusyAction(null);
    }
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight text-[var(--text-primary)]">
            实时任务与日志流
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-secondary)]">
            通过 SSE 实时监控运行进度、风控操作配额与历史批次审计
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Badge variant={sseConnected ? 'ok' : 'warn'}>
            <span
              className={`h-1.5 w-1.5 rounded-full ${
                sseConnected ? 'bg-[var(--ok)]' : 'bg-[var(--warn)]'
              }`}
            />
            {sseConnected ? 'SSE 实时连接中' : '自动重连 / 轮询中'}
          </Badge>
          {liveStatus?.running ? (
            <Button
              size="sm"
              variant="danger"
              loading={busyAction === 'cancel'}
              onClick={() => void runAction('cancel')}
            >
              <Square className="h-3.5 w-3.5" />
              安全中止
            </Button>
          ) : (
            <>
              <Button
                size="sm"
                variant="secondary"
                loading={busyAction === 'dry'}
                disabled={busyAction !== null}
                onClick={() => void runAction('dry')}
              >
                <TestTube2 className="h-3.5 w-3.5 text-[var(--brand)]" />
                干跑一轮
              </Button>
              <Button
                size="sm"
                variant="primary"
                loading={busyAction === 'live'}
                disabled={busyAction !== null}
                onClick={() => void runAction('live')}
              >
                <Play className="h-3.5 w-3.5" />
                正式运行
              </Button>
            </>
          )}
        </div>
      </div>

      {/* Live Progress & Risk Gauge */}
      <div className="grid gap-4 md:grid-cols-2">
        <Card
          title="当前执行状态"
          actions={
            <Badge variant={liveStatus?.running ? 'brand-solid' : 'neutral'}>
              {liveStatus?.running
                ? `${phaseLabel(liveStatus.phase)} · #${liveStatus.current_run_id}`
                : '空闲等待'}
            </Badge>
          }
        >
          <div className="space-y-3">
            <div className="flex items-center justify-between text-xs">
              <span className="text-[var(--text-secondary)]">
                模式：{liveStatus?.dry_run ?? true ? '预演 Dry-Run' : '正式入库'}
              </span>
              <span className="tabular-nums font-medium text-[var(--text-primary)]">
                {liveStatus?.processed ?? 0} / {liveStatus?.total ?? 0} ({progressPct}%)
              </span>
            </div>
            <div className="h-2.5 w-full overflow-hidden rounded-full bg-[var(--bg-subtle)]">
              <div
                className="h-full rounded-full bg-[var(--brand)] transition-all"
                style={{ width: `${progressPct}%` }}
              />
            </div>
            {liveStatus?.last_error ? (
              <p className="rounded-lg border border-[var(--danger-soft-border)] bg-[var(--danger-soft)] px-3 py-2 text-xs text-[var(--danger)]">
                最近异常：{liveStatus.last_error}
              </p>
            ) : (
              <p className="tabular-nums text-xs text-[var(--text-muted)]">
                上次运行：{formatTimestamp(liveStatus?.last_run_at)}
              </p>
            )}
          </div>
        </Card>

        <Card
          title="风控写操作配额"
          actions={
            <Badge variant={opsPct >= 85 ? 'danger' : 'ok'} className="tabular-nums">
              {liveStatus?.ops_used ?? 0} / {liveStatus?.max_ops ?? 0}
            </Badge>
          }
        >
          <div className="space-y-3">
            <div className="flex items-center justify-between text-xs">
              <span className="text-[var(--text-secondary)]">
                单轮云端重命名 / 移动 / 删除上限保护
              </span>
              <span className="tabular-nums font-medium text-[var(--text-primary)]">
                已用 {opsPct}%
              </span>
            </div>
            <div className="h-2.5 w-full overflow-hidden rounded-full bg-[var(--bg-subtle)]">
              <div
                className={`h-full rounded-full transition-all ${
                  opsPct >= 85 ? 'bg-[var(--coral)]' : 'bg-[var(--ok)]'
                }`}
                style={{ width: `${opsPct}%` }}
              />
            </div>
            <p className="text-xs text-[var(--text-muted)]">
              达到上限或触发后端异常时将自动触发熔断停机，保护网盘账号安全。
            </p>
          </div>
        </Card>
      </div>

      {/* Live Log Terminal */}
      <Card
        title={
          <span className="flex items-center gap-2">
            <Terminal className="h-4 w-4 text-[var(--brand)]" />
            实时日志终端
          </span>
        }
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <select
              value={levelFilter}
              onChange={(e) => setLevelFilter(e.target.value)}
              aria-label="过滤日志级别"
              className="kk-input h-8 px-2.5 text-xs"
            >
              <option value="">全部级别</option>
              <option value="INFO">INFO</option>
              <option value="WARN">WARN</option>
              <option value="ERROR">ERROR</option>
              <option value="DEBUG">DEBUG</option>
            </select>
            <div className="relative">
              <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-muted)]" />
              <input
                type="text"
                value={keyword}
                onChange={(e) => setKeyword(e.target.value)}
                placeholder="过滤模块或关键词..."
                className="kk-input h-8 w-44 pr-2.5 pl-8 text-xs"
              />
            </div>
            <label className="flex cursor-pointer items-center gap-1.5 text-xs text-[var(--text-secondary)]">
              <input
                type="checkbox"
                checked={autoScroll}
                onChange={(e) => setAutoScroll(e.target.checked)}
                className="accent-[var(--brand-solid)]"
              />
              自动滚底
            </label>
            <Button size="xs" variant="secondary" onClick={() => void loadLogs()}>
              <RefreshCw className={`h-3.5 w-3.5 ${logsLoading ? 'animate-spin' : ''}`} />
              刷新
            </Button>
          </div>
        }
        bodyClassName="p-0"
      >
        <div className="h-80 overflow-y-auto rounded-b-xl bg-[var(--bg-terminal)] p-3.5 font-mono text-xs leading-relaxed text-[oklch(0.90_0.005_180)]">
          {logsLoading && mergedLogs.length === 0 ? (
            <p className="text-[oklch(0.65_0.01_180)]">正在加载日志流...</p>
          ) : mergedLogs.length === 0 ? (
            <p className="text-[oklch(0.65_0.01_180)]">暂无符合条件的日志记录</p>
          ) : (
            <div className="space-y-1">
              {mergedLogs.map((log, idx) => {
                const lvl = (log.level || 'INFO').toUpperCase();
                const lvlColor =
                  lvl === 'ERROR'
                    ? 'text-[oklch(0.75_0.18_22)]'
                    : lvl === 'WARN' || lvl === 'WARNING'
                      ? 'text-[oklch(0.80_0.14_75)]'
                      : lvl === 'DEBUG'
                        ? 'text-[oklch(0.68_0.01_180)]'
                        : 'text-[oklch(0.74_0.11_170)]';
                return (
                  <div
                    key={`${log.id}-${idx}`}
                    className="flex flex-wrap items-baseline gap-x-2 break-all"
                  >
                    <span className="shrink-0 tabular-nums text-[oklch(0.60_0.01_180)]">
                      {formatShortTime(log.ts)}
                    </span>
                    <span className={`w-12 shrink-0 font-semibold ${lvlColor}`}>
                      [{lvl}]
                    </span>
                    {log.module ? (
                      <span className="shrink-0 text-[oklch(0.76_0.08_230)]">
                        {log.module}
                      </span>
                    ) : null}
                    {log.run_id ? (
                      <span className="shrink-0 tabular-nums text-[oklch(0.62_0.01_180)]">
                        #{log.run_id}
                      </span>
                    ) : null}
                    <span className="min-w-0 flex-1 text-[oklch(0.92_0.004_180)]">
                      {log.message}
                    </span>
                  </div>
                );
              })}
              <div ref={logEndRef} />
            </div>
          )}
        </div>
      </Card>

      {/* Historical Run Batches */}
      <Card
        title="历史运行批次"
        subtitle="展示最近 30 次自动调度或手动触发的整理批次统计"
        actions={
          <Button size="xs" variant="secondary" onClick={() => void loadRuns()}>
            <RefreshCw className={`h-3.5 w-3.5 ${runsLoading ? 'animate-spin' : ''}`} />
            刷新批次
          </Button>
        }
        bodyClassName="p-0"
      >
        {runsLoading && runs.length === 0 ? (
          <div className="space-y-2 p-5">
            <Skeleton className="h-10 w-full" />
            <Skeleton className="h-10 w-full" />
            <Skeleton className="h-10 w-full" />
          </div>
        ) : runs.length === 0 ? (
          <div className="p-5">
            <EmptyState
              icon={<Activity className="h-5 w-5" />}
              title="暂无运行批次记录"
              description="触发「干跑一轮」或「正式运行」后，每次执行的详细计数、耗时与风控消耗都会留存于此。"
            />
          </div>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-left text-xs">
              <thead>
                <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-subtle)] text-[var(--text-secondary)]">
                  <th className="px-4 py-2.5 font-medium">批次</th>
                  <th className="px-3 py-2.5 font-medium">模式 / 触发</th>
                  <th className="px-3 py-2.5 font-medium">状态</th>
                  <th className="px-3 py-2.5 font-medium">开始时间</th>
                  <th className="px-3 py-2.5 font-medium">耗时</th>
                  <th className="px-3 py-2.5 text-right font-medium">总数</th>
                  <th className="px-3 py-2.5 text-right font-medium">日区</th>
                  <th className="px-3 py-2.5 text-right font-medium">国产</th>
                  <th className="px-3 py-2.5 text-right font-medium">待确认</th>
                  <th className="px-3 py-2.5 text-right font-medium">清垃圾</th>
                  <th className="px-3 py-2.5 text-right font-medium">操作数</th>
                  <th className="px-4 py-2.5 text-right font-medium">AI (调用/败)</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-subtle)]">
                {runs.map((run) => {
                  const isDry = run.mode === 'dry_run';
                  const st = (run.status || '').toLowerCase();
                  return (
                    <tr
                      key={run.id}
                      className="hover:bg-[var(--bg-subtle)]"
                    >
                      <td className="px-4 py-2.5 font-mono tabular-nums font-semibold text-[var(--text-primary)]">
                        #{run.id}
                      </td>
                      <td className="px-3 py-2.5">
                        <div className="flex items-center gap-1.5">
                          <Badge variant={isDry ? 'warn' : 'brand'}>
                            {isDry ? '干跑' : '正式'}
                          </Badge>
                          <span className="text-[var(--text-muted)]">
                            {run.trigger || 'manual'}
                          </span>
                        </div>
                      </td>
                      <td className="px-3 py-2.5">
                        <Badge
                          variant={
                            st === 'completed' || st === 'success'
                              ? 'ok'
                              : st === 'running'
                                ? 'brand-solid'
                                : st === 'cancelled'
                                  ? 'warn'
                                  : 'danger'
                          }
                        >
                          {run.status}
                        </Badge>
                      </td>
                      <td className="px-3 py-2.5 tabular-nums text-[var(--text-secondary)]">
                        {formatShortTime(run.started_at)}
                      </td>
                      <td className="px-3 py-2.5 tabular-nums text-[var(--text-secondary)]">
                        {formatDuration(run.started_at, run.finished_at)}
                      </td>
                      <td className="px-3 py-2.5 text-right tabular-nums">
                        {run.entries_total}
                      </td>
                      <td className="px-3 py-2.5 text-right tabular-nums font-medium text-[var(--coral)]">
                        {run.jav_count}
                      </td>
                      <td className="px-3 py-2.5 text-right tabular-nums font-medium text-[var(--brand)]">
                        {run.cn_count}
                      </td>
                      <td className="px-3 py-2.5 text-right tabular-nums text-[var(--warn)]">
                        {run.review_count}
                      </td>
                      <td className="px-3 py-2.5 text-right tabular-nums">
                        {run.deleted_count}
                      </td>
                      <td className="px-3 py-2.5 text-right tabular-nums">
                        {run.ops_used}
                      </td>
                      <td className="px-4 py-2.5 text-right tabular-nums text-[var(--text-muted)]">
                        {run.ai_calls} / {run.ai_failures}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </Card>
    </div>
  );
}
