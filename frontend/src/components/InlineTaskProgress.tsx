import { useCallback, useEffect, useRef, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Loader2,
  Square,
  X,
  XCircle,
} from 'lucide-react';
import { api } from '../lib/api';
import { formatBytes } from '../lib/format';
import type { BgTaskKind, BgTaskSnapshot } from '../types/api';
import { Button, InlineRow, ProgressBar, Stack } from './ui';

function readFiniteNumber(val: unknown): number | null {
  return typeof val === 'number' && Number.isFinite(val) ? val : null;
}

function formatTransferPhase(phase: string, directLocal: boolean): string {
  switch (phase) {
    case 'preparing':
      return '准备中';
    case 'downloading':
      return '1/3 下载中';
    case 'extracting':
      return directLocal ? '1/2 本地直读解压' : '2/3 解压中';
    case 'uploading':
      return directLocal ? '2/2 回传云盘' : '3/3 回传云盘';
    case 'cleaning':
      return '清理原包';
    default:
      return '';
  }
}

function formatTransferBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  return formatBytes(bytes);
}

function formatEta(sec: number): string {
  if (!Number.isFinite(sec) || sec <= 0) return '';
  const totalSec = Math.ceil(sec);
  if (totalSec < 60) {
    return `剩余约 ${totalSec} 秒`;
  }
  if (totalSec < 3600) {
    const m = Math.floor(totalSec / 60);
    const s = totalSec % 60;
    return s === 0 ? `剩余约 ${m} 分钟` : `剩余约 ${m} 分 ${s} 秒`;
  }
  const h = Math.floor(totalSec / 3600);
  const m = Math.floor((totalSec % 3600) / 60);
  return `剩余约 ${h} 小时 ${m} 分`;
}

export interface UseBgTaskOptions {
  /** Called once when a task transitions from running -> finished (done / cancelled / failed). */
  onFinished?: (task: BgTaskSnapshot) => void;
  /** Polling interval in ms while the task is running. Default 1200ms. */
  pollMs?: number;
  /** Disable initial fetch / polling if needed. */
  enabled?: boolean;
}

export interface UseBgTaskResult {
  task: BgTaskSnapshot | null;
  running: boolean;
  cancelling: boolean;
  /** Adopt an initial 202 snapshot returned by a start* endpoint immediately. */
  adopt: (snapshot: BgTaskSnapshot) => void;
  refresh: () => Promise<BgTaskSnapshot | null>;
  cancel: () => Promise<void>;
  dismiss: () => Promise<void>;
}

export function useBgTask(
  kind: BgTaskKind,
  options: UseBgTaskOptions = {},
): UseBgTaskResult {
  const { pollMs = 1200, enabled = true } = options;
  const [task, setTask] = useState<BgTaskSnapshot | null>(null);
  const [cancelling, setCancelling] = useState(false);

  const onFinishedRef = useRef(options.onFinished);
  onFinishedRef.current = options.onFinished;
  const wasRunningRef = useRef(false);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const applySnapshot = useCallback((next: BgTaskSnapshot) => {
    if (!mountedRef.current) return;
    const prevRunning = wasRunningRef.current;
    wasRunningRef.current = next.running;
    setTask(next.status === 'idle' ? null : next);
    if (!next.running) {
      setCancelling(false);
    }
    if (prevRunning && !next.running && next.status !== 'idle') {
      onFinishedRef.current?.(next);
    }
  }, []);

  const refresh = useCallback(async () => {
    try {
      const snap = await api.getBgTaskStatus(kind);
      applySnapshot(snap);
      return snap;
    } catch {
      return null;
    }
  }, [kind, applySnapshot]);

  // Load current status immediately on mount so navigating away and returning restores progress/results.
  useEffect(() => {
    if (!enabled) return;
    void refresh();
  }, [enabled, refresh]);

  // Poll while active.
  useEffect(() => {
    if (!enabled || !task?.running) return;
    const timer = window.setInterval(() => {
      void refresh();
    }, pollMs);
    return () => window.clearInterval(timer);
  }, [enabled, task?.running, pollMs, refresh]);

  const adopt = useCallback(
    (snapshot: BgTaskSnapshot) => {
      wasRunningRef.current = snapshot.running;
      setCancelling(false);
      setTask(snapshot.status === 'idle' ? null : snapshot);
    },
    [],
  );

  const cancel = useCallback(async () => {
    if (cancelling) return;
    setCancelling(true);
    try {
      const res = await api.cancelBgTask(kind);
      if (res.task) applySnapshot(res.task);
    } catch {
      if (mountedRef.current) setCancelling(false);
    }
  }, [kind, cancelling, applySnapshot]);

  const dismiss = useCallback(async () => {
    try {
      await api.dismissBgTask(kind);
    } catch {
      // Ignore network hiccup when clearing local banner.
    }
    if (mountedRef.current) {
      wasRunningRef.current = false;
      setTask(null);
    }
  }, [kind]);

  return {
    task,
    running: Boolean(task?.running),
    cancelling,
    adopt,
    refresh,
    cancel,
    dismiss,
  };
}

export interface InlineTaskProgressProps {
  task: BgTaskSnapshot | null;
  cancelling?: boolean;
  onCancel?: () => void;
  onDismiss?: () => void;
  /** Optional unit label for primary counter, e.g. "个文件" / "项" / "条". */
  unitLabel?: string;
  /** Optional unit label for secondary counter, e.g. "个目录". */
  subUnitLabel?: string;
  /** Optional extra action buttons rendered on the right when finished. */
  extraActions?: React.ReactNode;
}

export function InlineTaskProgress({
  task,
  cancelling = false,
  onCancel,
  onDismiss,
  unitLabel = '项',
  subUnitLabel = '个目录',
  extraActions,
}: InlineTaskProgressProps) {
  const [showErrors, setShowErrors] = useState(false);

  if (!task || task.status === 'idle') return null;

  const meta = task.meta;
  const phase =
    typeof meta?.phase === 'string' ? meta.phase.trim().toLowerCase() : '';
  const directLocal = meta?.direct_local === true;
  const phaseLabel = formatTransferPhase(phase, directLocal);
  const rawPhasePercent = readFiniteNumber(meta?.phase_percent);
  const phasePercent =
    rawPhasePercent !== null && rawPhasePercent >= 0 && rawPhasePercent <= 100
      ? rawPhasePercent
      : null;
  const bytesDone = Math.max(0, readFiniteNumber(meta?.bytes_done) ?? 0);
  const bytesTotal = Math.max(0, readFiniteNumber(meta?.bytes_total) ?? 0);
  const speedBps = Math.max(0, readFiniteNumber(meta?.speed_bps) ?? 0);
  const etaSec = Math.max(0, readFiniteNumber(meta?.eta_sec) ?? 0);
  const hasTransferMeta = Boolean(phaseLabel) || bytesTotal > 0;

  const fallbackPct =
    task.total > 0
      ? Math.min(100, Math.round((task.done / task.total) * 100))
      : task.running
        ? 0
        : 100;

  const pct = task.running
    ? phasePercent !== null
      ? Math.round(phasePercent)
      : bytesTotal > 0
        ? Math.min(100, Math.round((bytesDone / bytesTotal) * 100))
        : fallbackPct
    : fallbackPct;

  let transferMetricsText = '';
  if (hasTransferMeta) {
    if (bytesTotal > 0) {
      const parts: string[] = [
        `${formatTransferBytes(bytesDone)} / ${formatTransferBytes(bytesTotal)}（${pct}%）`,
      ];
      if (speedBps > 0) {
        parts.push(`${formatTransferBytes(speedBps)}/s`);
      }
      if (etaSec > 0) {
        const etaText = formatEta(etaSec);
        if (etaText) parts.push(etaText);
      }
      if (task.sub_total && task.sub_total > 1) {
        parts.push(`文件 ${task.sub_done ?? 0}/${task.sub_total}`);
      }
      transferMetricsText = parts.join(' · ');
    } else if (phase === 'extracting' && phasePercent !== null) {
      const parts: string[] = [`解压进度 ${pct}%`];
      if (etaSec > 0) {
        const etaText = formatEta(etaSec);
        if (etaText) parts.push(etaText);
      }
      if (task.sub_total && task.sub_total > 1) {
        const pkgIdx = Math.min(task.sub_total, (task.sub_done ?? 0) + 1);
        parts.push(`包 ${pkgIdx}/${task.sub_total}`);
      }
      transferMetricsText = parts.join(' · ');
    } else {
      transferMetricsText = task.message || '准备中…';
    }
  }

  const detailText = hasTransferMeta
    ? task.message || (task.current ? `正在处理：${task.current}` : '执行中…')
    : task.current
      ? `正在处理：${task.current}`
      : task.message || '执行中…';
  const detailTitle = hasTransferMeta
    ? task.message || task.current || ''
    : task.current || task.message || '';

  const errors = task.errors ?? [];
  const hasErrors = errors.length > 0;

  if (task.running) {
    return (
      <div
        className="notice-bar is-info"
        data-testid={`bg-task-running-${task.kind}`}
        style={{ padding: '12px 14px', display: 'block' }}
      >
        <Stack gap="2">
          <InlineRow justify="between" wrap gap="2">
            <span
              className="u-inline-flex u-items-center u-wrap u-gap-2"
              style={{ fontWeight: 600, minWidth: 0 }}
            >
              <Loader2
                size={14}
                className="spin"
                aria-hidden="true"
                style={{ flexShrink: 0 }}
              />
              <span>{task.title || '后台任务执行中'}</span>
              {hasTransferMeta ? (
                <>
                  {phaseLabel ? (
                    <span
                      className="badge b-accent"
                      data-testid={`bg-task-phase-${task.kind}`}
                      style={{ border: '1px solid var(--accent-line)' }}
                    >
                      {phaseLabel}
                    </span>
                  ) : null}
                  <span
                    className="t-meta tnum"
                    data-testid={`bg-task-metrics-${task.kind}`}
                    style={{ fontWeight: 400 }}
                  >
                    {transferMetricsText}
                  </span>
                </>
              ) : (
                <span
                  className="t-meta tnum"
                  data-testid={`bg-task-metrics-${task.kind}`}
                  style={{ fontWeight: 400 }}
                >
                  {task.sub_total && task.sub_total > 0
                    ? `${task.sub_done ?? 0} / ${task.sub_total} ${subUnitLabel} · `
                    : ''}
                  {task.total > 0
                    ? `${task.done} / ${task.total} ${unitLabel}（${pct}%）`
                    : '准备中…'}
                </span>
              )}
            </span>

            <span className="u-inline-flex u-items-center u-wrap u-gap-2">
              <span className="t-meta">后台运行中，可自由切换其他页面</span>
              {task.cancellable && onCancel ? (
                <Button
                  size="sm"
                  variant="danger"
                  loading={cancelling}
                  onClick={onCancel}
                >
                  <Square size={12} aria-hidden="true" />
                  停止
                </Button>
              ) : null}
            </span>
          </InlineRow>

          <ProgressBar
            value={pct}
            minVisible
            ariaLabel={task.title || '后台任务进度'}
          />

          <InlineRow justify="between" wrap gap="2">
            <span
              className="t-meta mono trunc"
              title={detailTitle}
              style={{ maxWidth: '100%', minWidth: 0 }}
            >
              {detailText}
            </span>
            {(task.succeeded > 0 || task.failed > 0 || task.skipped > 0) ? (
              <span className="t-meta tnum">
                成功 {task.succeeded}
                {task.skipped > 0 ? ` · 跳过 ${task.skipped}` : ''}
                {task.failed > 0 ? ` · 失败 ${task.failed}` : ''}
              </span>
            ) : null}
          </InlineRow>
        </Stack>
      </div>
    );
  }

  const isFailed = task.status === 'failed';
  const isWarn = task.status === 'cancelled' || hasErrors || task.failed > 0;
  const barClass = isFailed
    ? 'notice-bar is-danger'
    : isWarn
      ? 'notice-bar'
      : 'notice-bar is-info';

  return (
    <div
      className={barClass}
      data-testid={`bg-task-result-${task.kind}`}
      style={{ padding: '10px 14px', display: 'block' }}
    >
      <Stack gap="2">
        <InlineRow justify="between" wrap gap="2">
          <span className="u-inline-flex u-items-center u-gap-2">
            {isFailed ? (
              <XCircle size={15} className="u-danger" aria-hidden="true" />
            ) : isWarn ? (
              <AlertTriangle size={15} className="u-warn" aria-hidden="true" />
            ) : (
              <CheckCircle2 size={15} className="u-ok" aria-hidden="true" />
            )}
            <span style={{ fontWeight: 500 }}>
              {task.title ? `${task.title}：` : ''}
              {task.message ||
                (task.status === 'cancelled'
                  ? '已停止'
                  : isFailed
                    ? '执行失败'
                    : '已完成')}
            </span>
            {hasErrors ? (
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setShowErrors((v) => !v)}
              >
                {showErrors ? '收起错误' : `查看错误 (${errors.length})`}
              </button>
            ) : null}
          </span>

          <span className="u-inline-flex u-items-center u-gap-2">
            {extraActions}
            {onDismiss ? (
              <Button
                size="sm"
                variant="ghost"
                aria-label="关闭任务结果提示"
                onClick={onDismiss}
              >
                <X size={14} aria-hidden="true" />
              </Button>
            ) : null}
          </span>
        </InlineRow>

        {showErrors && hasErrors ? (
          <div
            className="mono t-meta"
            style={{
              maxHeight: 160,
              overflowY: 'auto',
              padding: '8px 10px',
              borderRadius: 'var(--r-sm)',
              background: 'var(--surface-2, rgba(0,0,0,0.04))',
            }}
          >
            {errors.map((e, i) => (
              <div key={i} className="u-break-all">
                {e}
              </div>
            ))}
          </div>
        ) : null}
      </Stack>
    </div>
  );
}
