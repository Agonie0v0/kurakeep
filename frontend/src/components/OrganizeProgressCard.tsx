import { useEffect, useMemo, useRef, useState } from 'react';
import { ArrowDown, Square, Terminal } from 'lucide-react';
import { Badge, Button, StatusDot } from './ui';
import { formatShortTime, formatTimestamp, phaseLabel } from '../lib/format';
import {
  logLevelBadgeVariant,
  logTimestampMs,
  normalizeLogLevel,
} from '../lib/logs';
import '../styles/organize-progress.css';
import type { LogEntry, SystemStatus } from '../types/api';

export interface OrganizeProgressCardProps {
  status?: SystemStatus | null;
  liveLogs?: LogEntry[];
  /** 本地手动整理/批准请求已发出但首个 SSE status 可能尚未到达 */
  inFlight?: boolean;
  /** 本地请求阶段的副标题文案 */
  actionLabel?: string;
  /** 本地操作开始时间戳（毫秒），用于在 run_id 尚未分配时过滤日志 */
  startedAtMs?: number | null;
  sseConnected?: boolean;
  onCancelRun?: () => Promise<void> | void;
  className?: string;
}

interface LogWatermark {
  maxId: number;
  anchorEntry: LogEntry | null;
  mountedActive: boolean;
}

function getMaxLogId(entries: readonly LogEntry[]): number {
  let maxId = 0;
  for (const item of entries) {
    if (item.id > maxId) maxId = item.id;
  }
  return maxId;
}

export function OrganizeProgressCard({
  status,
  liveLogs = [],
  inFlight = false,
  actionLabel,
  startedAtMs = null,
  sseConnected,
  onCancelRun,
  className,
}: OrganizeProgressCardProps) {
  const isRunning = Boolean(status?.running);
  const isActive = isRunning || inFlight;
  const isCancelling =
    isRunning && (status?.phase || '').trim().toLowerCase() === 'cancelling';

  const [cancelling, setCancelling] = useState(false);
  const [autoFollow, setAutoFollow] = useState(true);
  const logListRef = useRef<HTMLOListElement>(null);

  const hasMountedRef = useRef(false);
  const prevActiveRef = useRef(false);
  const lastIdleWatermarkRef = useRef<{ maxId: number; anchorEntry: LogEntry | null }>({
    maxId: 0,
    anchorEntry: null,
  });
  const sessionWatermarkRef = useRef<LogWatermark>({
    maxId: 0,
    anchorEntry: null,
    mountedActive: false,
  });

  if (!prevActiveRef.current && isActive) {
    if (!hasMountedRef.current) {
      sessionWatermarkRef.current = {
        maxId: getMaxLogId(liveLogs),
        anchorEntry: liveLogs.at(-1) ?? null,
        mountedActive: true,
      };
    } else {
      sessionWatermarkRef.current = {
        ...lastIdleWatermarkRef.current,
        mountedActive: false,
      };
    }
  }
  prevActiveRef.current = isActive;
  hasMountedRef.current = true;

  useEffect(() => {
    if (!isActive) {
      lastIdleWatermarkRef.current = {
        maxId: getMaxLogId(liveLogs),
        anchorEntry: liveLogs.at(-1) ?? null,
      };
      setCancelling(false);
      setAutoFollow(true);
    }
  }, [isActive, liveLogs]);

  const activeRunId = status?.current_run_id ?? 0;

  const sessionLogs = useMemo(() => {
    if (!isActive) return [];
    const wm = sessionWatermarkRef.current;
    const anchorIdx = wm.anchorEntry ? liveLogs.lastIndexOf(wm.anchorEntry) : -1;
    const matched: LogEntry[] = [];

    for (let idx = 0; idx < liveLogs.length; idx += 1) {
      const entry = liveLogs[idx]!;
      if (activeRunId > 0 && entry.run_id === activeRunId) {
        matched.push(entry);
        continue;
      }
      if (entry.run_id === 0 || activeRunId === 0) {
        if (entry.id > 0 && wm.maxId > 0) {
          if (entry.id > wm.maxId) matched.push(entry);
        } else if (anchorIdx >= 0) {
          if (idx > anchorIdx) matched.push(entry);
        } else if (wm.anchorEntry === null && !wm.mountedActive) {
          matched.push(entry);
        } else if (startedAtMs && logTimestampMs(entry.ts) >= startedAtMs - 2000) {
          matched.push(entry);
        }
      }
    }

    if (matched.length === 0 && wm.mountedActive && activeRunId === 0 && liveLogs.length > 0) {
      const cutoff = Date.now() - 120_000;
      const recent = liveLogs.filter((entry) => {
        const tsMs = logTimestampMs(entry.ts);
        return tsMs === 0 || tsMs >= cutoff;
      });
      return recent.slice(-20);
    }

    return matched.slice(-120);
  }, [isActive, liveLogs, activeRunId, startedAtMs]);

  const lastLogKey = sessionLogs.length > 0
    ? `${sessionLogs.at(-1)!.id}-${sessionLogs.at(-1)!.ts}-${sessionLogs.length}`
    : '0';

  useEffect(() => {
    if (isActive && autoFollow && logListRef.current) {
      logListRef.current.scrollTop = logListRef.current.scrollHeight;
    }
  }, [isActive, autoFollow, lastLogKey]);

  if (!isActive) return null;

  const stepTotal = status?.step_total ?? 0;
  const stepCurrent = status?.step_current ?? 0;
  const itemTotal = status?.total ?? 0;
  const itemProcessed = status?.processed ?? 0;

  const hasStepProgress = stepTotal > 0;
  const hasItemProgress = itemTotal > 0;
  const isDeterminate = hasStepProgress || hasItemProgress;
  const progressCurrent = hasStepProgress ? stepCurrent : itemProcessed;
  const progressTotal = hasStepProgress ? stepTotal : itemTotal;
  const progressPct =
    isDeterminate && progressTotal > 0
      ? Math.max(0, Math.min(100, Math.round((progressCurrent / progressTotal) * 100)))
      : 0;

  const showSecondaryItems =
    hasStepProgress &&
    hasItemProgress &&
    (itemTotal !== stepTotal || itemProcessed !== stepCurrent);

  const opsUsed = status?.ops_used ?? 0;
  const maxOps = status?.max_ops ?? 0;
  const opsPct = maxOps > 0 ? Math.round((opsUsed / maxOps) * 100) : 0;
  const opsPillTone =
    opsPct >= 90 ? 'is-danger' : opsPct >= 70 ? 'is-warn' : '';

  const canCancel = Boolean(onCancelRun) && status?.cancellable !== false;
  const cancelLabel =
    activeRunId === 0 && status?.active_task
      ? `停止${status.active_task}`
      : '停止整理';
  const phaseText =
    isRunning && status?.phase
      ? status.phase === 'cancelling'
        ? phaseLabel(status.phase)
        : activeRunId === 0 && status.active_task
          ? `正在执行 ${status.active_task}`
          : phaseLabel(status.phase)
      : actionLabel || '正在整理';
  const detailText =
    status?.detail?.trim() ||
    (inFlight && !isRunning
      ? actionLabel || '正在执行整理任务，等待云盘响应…'
      : isRunning
        ? '正在处理当前任务…'
        : '');

  const handleCancel = async () => {
    if (!canCancel || !onCancelRun || cancelling || isCancelling) return;
    setCancelling(true);
    try {
      await onCancelRun();
    } finally {
      setCancelling(false);
    }
  };

  return (
    <section
      className={['opc-card', isCancelling ? 'is-cancelling' : '', className]
        .filter(Boolean)
        .join(' ')}
      role="status"
      aria-live="polite"
      aria-label="实时整理进度"
      data-testid="organize-progress-card"
    >
      <div className="opc-head">
        <div className="opc-stage-wrap">
          <div className="opc-stage-row">
            <StatusDot tone={isCancelling ? 'warn' : 'ok'} live />
            <strong className="opc-phase">{phaseText}</strong>
            {activeRunId > 0 ? (
              <span className="stitch-pill mono tnum">#{activeRunId}</span>
            ) : null}
            {status?.dry_run ? <Badge variant="warn">试运行</Badge> : null}
            {sseConnected === false ? (
              <Badge variant="warn">重连中</Badge>
            ) : null}
          </div>
          {detailText ? (
            <div className="opc-detail" title={detailText}>
              {detailText}
            </div>
          ) : null}
        </div>

        <div className="opc-controls">
          {showSecondaryItems ? (
            <span className="stitch-pill mono tnum">
              条目 {itemProcessed} / {itemTotal}
            </span>
          ) : null}
          {status ? (
            <span
              className={['stitch-pill', opsPillTone, 'mono', 'tnum']
                .filter(Boolean)
                .join(' ')}
              title="本次云盘操作配额使用情况"
            >
              操作 {opsUsed} / {maxOps > 0 ? maxOps : '∞'}
            </span>
          ) : null}
          <span className="opc-count mono">
            {isDeterminate
              ? `${progressCurrent} / ${progressTotal} (${progressPct}%)`
              : '进行中…'}
          </span>
          {canCancel ? (
            <Button
              size="sm"
              variant="danger"
              loading={cancelling}
              disabled={cancelling || isCancelling}
              data-testid="organize-progress-cancel"
              onClick={() => void handleCancel()}
            >
              <Square size={12} aria-hidden="true" />
              {isCancelling ? '正在停止…' : cancelLabel}
            </Button>
          ) : null}
        </div>
      </div>

      <div className="opc-progress-wrap">
        {isDeterminate ? (
          <div
            className="prism-prog-track"
            role="progressbar"
            aria-label="整理进度"
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={progressPct}
          >
            <i
              className={['prism-prog-fill', isCancelling ? 'is-warn' : '']
                .filter(Boolean)
                .join(' ')}
              style={{ width: `${Math.max(4, progressPct)}%` }}
            />
          </div>
        ) : (
          <div
            className="kk-progress opc-progress-indeterminate"
            role="progressbar"
            aria-label="整理进度"
          >
            <div className="opc-progress-indeterminate-bar" />
          </div>
        )}
      </div>

      <div className="opc-log-bar">
        <span className="opc-log-bar-title">
          <Terminal size={13} aria-hidden="true" />
          实时日志
          <span className="badge tnum">{sessionLogs.length}</span>
        </span>
        {!autoFollow && sessionLogs.length > 0 ? (
          <Button
            size="xs"
            variant="ghost"
            onClick={() => setAutoFollow(true)}
          >
            <ArrowDown size={12} aria-hidden="true" />
            跳到最新
          </Button>
        ) : null}
      </div>

      <ol
        ref={logListRef}
        className="opc-log-list"
        role="log"
        aria-label="当前整理实时日志"
        aria-live="off"
        data-testid="organize-progress-logs"
        onScroll={() => {
          const el = logListRef.current;
          if (!el) return;
          const distFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight;
          if (autoFollow && distFromBottom > 28) {
            setAutoFollow(false);
          } else if (!autoFollow && distFromBottom <= 12) {
            setAutoFollow(true);
          }
        }}
      >
        {sessionLogs.length === 0 ? (
          <li className="opc-log-empty">等待实时日志输出…</li>
        ) : (
          sessionLogs.map((entry, idx) => {
            const lvl = normalizeLogLevel(entry.level);
            const mod = (entry.module || 'core').trim();
            return (
              <li
                key={`${entry.id}-${idx}`}
                className="opc-log-row"
                data-level={lvl.toLowerCase()}
              >
                <time
                  className="mono t-meta tnum"
                  dateTime={String(entry.ts)}
                  title={formatTimestamp(entry.ts)}
                >
                  {formatShortTime(entry.ts)}
                </time>
                <span>
                  <Badge variant={logLevelBadgeVariant(lvl)}>{lvl}</Badge>
                </span>
                <span className="mono t-meta trunc" title={mod}>
                  {mod}
                </span>
                <span className="opc-log-msg">{entry.message}</span>
              </li>
            );
          })
        )}
      </ol>
    </section>
  );
}
