import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  CheckCircle2,
  Clock,
  Download,
  FolderInput,
  Play,
  RefreshCw,
  Trash2,
  XCircle,
} from 'lucide-react';
import {
  OfflineComposer,
  isOfflineTaskActive,
  normalizeOfflineStatus,
  taskProgressPct,
  type OfflineTaskStatus,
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
  type BadgeVariant,
} from '../components/ui';
import { api } from '../lib/api';
import { formatBytes, formatShortTime } from '../lib/format';
import type { NavPage, OfflineListResponse, OfflineTask } from '../types/api';

export interface OfflinePageProps {
  onNavigate: (page: NavPage, subTab?: string) => void;
  onTriggerRun: (dryRun: boolean) => Promise<void>;
  onOfflineCountChange?: (count: number) => void;
  refreshNonce?: number;
}

type StatusFilter = 'all' | OfflineTaskStatus;

const STATUS_META: Record<
  OfflineTaskStatus,
  { label: string; variant: BadgeVariant; tone: 'accent' | 'ok' | 'danger' }
> = {
  running: { label: '进行中', variant: 'brand', tone: 'accent' },
  done: { label: '已完成', variant: 'ok', tone: 'ok' },
  failed: { label: '失败', variant: 'danger', tone: 'danger' },
};

export function OfflinePage({
  onNavigate,
  onTriggerRun,
  onOfflineCountChange,
  refreshNonce = 0,
}: OfflinePageProps) {
  const toast = useToast();
  const [data, setData] = useState<OfflineListResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [filter, setFilter] = useState<StatusFilter>('all');

  const [deleteTarget, setDeleteTarget] = useState<OfflineTask | null>(null);
  const [deleteFilesChecked, setDeleteFilesChecked] = useState(false);
  const [deleteBusy, setDeleteBusy] = useState(false);

  const [clearScope, setClearScope] = useState<'done' | 'failed' | null>(null);
  const [clearBusy, setClearBusy] = useState(false);

  const [organizeConfirmOpen, setOrganizeConfirmOpen] = useState(false);
  const [organizeBusy, setOrganizeBusy] = useState(false);

  const onCountRef = useRef(onOfflineCountChange);
  onCountRef.current = onOfflineCountChange;

  const loadTasks = useCallback(
    async (silent = false) => {
      if (silent) setRefreshing(true);
      else setLoading(true);
      setLoadError('');
      try {
        const res = await api.listOfflineTasks();
        setData(res);
        const tasks = Array.isArray(res.tasks) ? res.tasks : [];
        onCountRef.current?.(tasks.filter(isOfflineTaskActive).length);
      } catch (err) {
        const msg = err instanceof Error ? err.message : '读取离线任务失败';
        setLoadError(msg);
        if (silent) toast.error('刷新离线任务失败', msg);
      } finally {
        setLoading(false);
        setRefreshing(false);
      }
    },
    [toast],
  );

  useEffect(() => {
    void loadTasks(data !== null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refreshNonce]);

  const tasks = useMemo(
    () => (Array.isArray(data?.tasks) ? data.tasks : []),
    [data],
  );
  const targets = useMemo(
    () => (Array.isArray(data?.targets) ? data.targets : []),
    [data],
  );

  const hasActiveTasks = useMemo(
    () => tasks.some(isOfflineTaskActive),
    [tasks],
  );

  useEffect(() => {
    if (!hasActiveTasks) return;
    const timer = window.setInterval(() => {
      void loadTasks(true);
    }, 10_000);
    return () => window.clearInterval(timer);
  }, [hasActiveTasks, loadTasks]);

  const targetLabelMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const t of targets) {
      if (t.ref) map.set(t.ref, t.label);
    }
    return map;
  }, [targets]);

  const counts = useMemo(() => {
    let running = 0;
    let done = 0;
    let failed = 0;
    for (const t of tasks) {
      const st = normalizeOfflineStatus(t);
      if (st === 'done') done += 1;
      else if (st === 'failed') failed += 1;
      else running += 1;
    }
    return { all: tasks.length, running, done, failed };
  }, [tasks]);

  const filteredTasks = useMemo(() => {
    if (filter === 'all') return tasks;
    return tasks.filter((t) => normalizeOfflineStatus(t) === filter);
  }, [filter, tasks]);

  const handleDeleteConfirm = async () => {
    if (!deleteTarget?.info_hash) return;
    setDeleteBusy(true);
    try {
      await api.deleteOfflineTasks({
        hashes: [deleteTarget.info_hash],
        delete_files: deleteFilesChecked,
      });
      toast.success('已删除离线任务');
      setDeleteTarget(null);
      await loadTasks(true);
    } catch (err) {
      toast.error('删除任务失败', err instanceof Error ? err.message : undefined);
    } finally {
      setDeleteBusy(false);
    }
  };

  const handleClearScopeConfirm = async () => {
    if (!clearScope) return;
    setClearBusy(true);
    try {
      await api.deleteOfflineTasks({ scope: clearScope });
      toast.success(clearScope === 'done' ? '已清理已完成任务' : '已清理异常任务');
      setClearScope(null);
      await loadTasks(true);
    } catch (err) {
      toast.error('清理失败', err instanceof Error ? err.message : undefined);
    } finally {
      setClearBusy(false);
    }
  };

  const handleOrganizeConfirm = async () => {
    setOrganizeBusy(true);
    try {
      await onTriggerRun(false);
      setOrganizeConfirmOpen(false);
    } finally {
      setOrganizeBusy(false);
    }
  };

  const quotaKnown =
    typeof data?.quota_total === 'number' && data.quota_total > 0;

  return (
    <>
      <PageHeader
        title="离线下载"
        actions={
          <Button
            size="sm"
            loading={refreshing}
            disabled={loading}
            data-testid="offline-refresh"
            onClick={() => void loadTasks(true)}
          >
            <RefreshCw size={14} aria-hidden="true" />
            刷新
          </Button>
        }
      />

      <Panel title="提交离线任务">
        <OfflineComposer
          targets={targets}
          configured={data?.configured ?? true}
          supported={data?.supported ?? true}
          loadingTargets={loading && !data}
          onNavigate={onNavigate}
          onSubmitted={() => loadTasks(true)}
        />
      </Panel>

      <Panel
        title="任务队列"
        badge={
          <span className="badge mono tnum" aria-live="polite">
            {tasks.length}
          </span>
        }
        actions={
          <InlineRow gap="2" wrap>
            {quotaKnown ? (
              <span
                className="badge b-accent mono tnum"
                data-testid="offline-quota"
              >
                月配额 {data?.quota_remain ?? 0} / {data?.quota_total}
              </span>
            ) : null}
            <Button
              size="sm"
              disabled={counts.done === 0 || clearBusy || loading}
              data-testid="offline-clear-done"
              onClick={() => setClearScope('done')}
            >
              清理已完成
            </Button>
            <Button
              size="sm"
              disabled={counts.failed === 0 || clearBusy || loading}
              data-testid="offline-clear-failed"
              onClick={() => setClearScope('failed')}
            >
              清理异常
            </Button>
          </InlineRow>
        }
        flush
      >
        <div
          className="toolbar is-bordered-bottom"
          data-testid="offline-queue-toolbar"
        >
          <div className="seg" role="group" aria-label="任务状态筛选">
            {(
              [
                ['all', '全部', counts.all],
                ['running', '进行中', counts.running],
                ['done', '已完成', counts.done],
                ['failed', '失败', counts.failed],
              ] as const
            ).map(([key, label, cnt]) => {
              const active = filter === key;
              return (
                <button
                  key={key}
                  type="button"
                  className={active ? 'on' : undefined}
                  aria-pressed={active}
                  data-testid={`offline-filter-${key}`}
                  onClick={() => setFilter(key)}
                >
                  {label} <span className="tnum">{cnt}</span>
                </button>
              );
            })}
          </div>
          {data?.backend ? (
            <span className="t-meta mono">{data.backend.toUpperCase()}</span>
          ) : null}
        </div>

        <div data-testid="offline-queue-panel" aria-live="polite">
          {loadError ? (
            <div className="u-p-4">
              <Callout
                tone="danger"
                role="alert"
                actions={
                  <Button size="sm" onClick={() => void loadTasks(false)}>
                    重试
                  </Button>
                }
              >
                {loadError}
              </Callout>
            </div>
          ) : loading && !data ? (
            <div className="panel-body">
              <Skeleton size="row-lg" width="full" />
              <Skeleton size="row-lg" width="full" />
              <Skeleton size="row-lg" width="full" />
            </div>
          ) : filteredTasks.length === 0 ? (
            <div className="u-p-4">
              <EmptyState
                compact
                icon={<Download size={20} />}
                title={tasks.length === 0 ? '暂无离线任务' : '当前筛选下无任务'}
              />
            </div>
          ) : (
            <div className="list">
              {filteredTasks.map((task) => {
                const st = normalizeOfflineStatus(task);
                const meta = STATUS_META[st];
                const pct = taskProgressPct(task);
                const displayName = task.name || task.url || task.info_hash;
                const dirLabel =
                  (task.dir_id && targetLabelMap.get(task.dir_id)) ||
                  task.dir_id ||
                  '默认目录';
                const updated = formatShortTime(task.update_time || task.add_time);

                return (
                  <div
                    key={task.info_hash || `${displayName}-${task.add_time}`}
                    className="offline-task-row"
                    data-testid="offline-task-row"
                  >
                    <div className="offline-task-main">
                      <div className="offline-task-head">
                        <Badge variant={meta.variant}>
                          {st === 'done' ? (
                            <CheckCircle2 size={12} aria-hidden="true" />
                          ) : st === 'failed' ? (
                            <XCircle size={12} aria-hidden="true" />
                          ) : (
                            <Clock size={12} aria-hidden="true" />
                          )}
                          {meta.label}
                        </Badge>
                        <span
                          className="t-item trunc"
                          title={displayName}
                        >
                          {displayName}
                        </span>
                      </div>

                      <div className="offline-task-progress">
                        <ProgressBar
                          value={pct}
                          tone={meta.tone}
                          ariaLabel={`${displayName} 进度 ${pct}%`}
                        />
                        <span className="t-meta mono tnum offline-task-pct">
                          {pct}%
                        </span>
                      </div>

                      <div className="offline-task-meta t-meta tnum">
                        <span>{formatBytes(task.size)}</span>
                        <span className="mono trunc" title={task.dir_id || dirLabel}>
                          {dirLabel}
                        </span>
                        <span className="mono">{updated}</span>
                      </div>
                    </div>

                    <div className="offline-task-actions">
                      {st === 'done' ? (
                        <>
                          <Button
                            size="sm"
                            variant="primary"
                            data-testid="offline-organize-btn"
                            onClick={() => setOrganizeConfirmOpen(true)}
                          >
                            <Play size={13} aria-hidden="true" />
                            立即整理
                          </Button>
                          <Button
                            size="sm"
                            variant="ghost"
                            data-testid="offline-inbox-btn"
                            onClick={() => onNavigate('inbox', 'browse')}
                          >
                            <FolderInput size={13} aria-hidden="true" />
                            收件箱
                          </Button>
                        </>
                      ) : null}
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={!task.info_hash}
                        aria-label={`删除任务 ${displayName}`}
                        data-testid="offline-delete-btn"
                        onClick={() => {
                          setDeleteFilesChecked(false);
                          setDeleteTarget(task);
                        }}
                      >
                        <Trash2 size={14} aria-hidden="true" />
                      </Button>
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </Panel>

      <ConfirmDialog
        open={deleteTarget !== null}
        title="删除离线任务"
        tone="danger"
        confirmLabel="删除"
        busyLabel="删除中…"
        busy={deleteBusy}
        description={`确定移除离线任务「${deleteTarget?.name || deleteTarget?.info_hash || ''}」吗？`}
        detail={
          <label className="kk-check-label u-mt-2">
            <input
              type="checkbox"
              checked={deleteFilesChecked}
              onChange={(e) => setDeleteFilesChecked(e.target.checked)}
            />
            同时删除云盘中已下载的文件
          </label>
        }
        onCancel={() => {
          if (!deleteBusy) setDeleteTarget(null);
        }}
        onConfirm={() => void handleDeleteConfirm()}
      />

      <ConfirmDialog
        open={clearScope !== null}
        title={clearScope === 'done' ? '清理已完成任务' : '清理异常任务'}
        tone={clearScope === 'failed' ? 'danger' : 'warning'}
        confirmLabel="确认清理"
        busyLabel="清理中…"
        busy={clearBusy}
        description={
          clearScope === 'done'
            ? `确定从离线列表中移除全部 ${counts.done} 条已完成记录吗？（不会删除已落盘的云盘文件）`
            : `确定从离线列表中移除全部 ${counts.failed} 条失败记录吗？`
        }
        onCancel={() => {
          if (!clearBusy) setClearScope(null);
        }}
        onConfirm={() => void handleClearScopeConfirm()}
      />

      <ConfirmDialog
        open={organizeConfirmOpen}
        title="确认立即整理"
        tone="warning"
        confirmLabel="立即整理"
        busyLabel="启动中…"
        busy={organizeBusy}
        description="确定立即执行一次正式整理吗？引擎将扫描收件箱并归档已完成的离线资源。"
        onCancel={() => {
          if (!organizeBusy) setOrganizeConfirmOpen(false);
        }}
        onConfirm={() => void handleOrganizeConfirm()}
      />
    </>
  );
}
