import { useCallback, useEffect, useRef, useState } from 'react';
import {
  FileText,
  History,
  RefreshCw,
  RotateCcw,
  Square,
  TestTube2,
} from 'lucide-react';
import { InlineTaskProgress, useBgTask } from '../../components/InlineTaskProgress';
import { PreviewResults } from '../../components/PreviewResults';
import { useToast } from '../../components/Toast';
import {
  Button,
  ConfirmDialog,
  EmptyState,
  Panel,
  ProgressBar,
  Skeleton,
  Stack,
  TableWrap,
} from '../../components/ui';
import { api } from '../../lib/api';
import { useCategories } from '../../lib/categories';
import { formatDuration, formatShortTime, phaseLabel } from '../../lib/format';
import type { RunActionRecord, RunRecord, SystemStatus } from '../../types/api';

const ACTION_NAMES: Record<string, string> = {
  move: '移动',
  rename: '重命名',
  copy: '复制',
  hardlink: '硬链接',
  symlink: '软链接',
  mkdir: '新建目录',
  artifact: '生成附件',
};
const ACTION_STATES: Record<string, string> = { applied: '已完成', reverted: '已撤销' };

const RUN_STATUS_META: Record<string, [string, string]> = {
  completed: ['已完成', 'b-ok'],
  success: ['已完成', 'b-ok'],
  running: ['运行中', 'b-accent'],
  cancelled: ['已中止', 'b-warn'],
  failed: ['异常终止', 'b-danger'],
  error: ['异常终止', 'b-danger'],
};

const errMsg = (err: unknown) => (err instanceof Error ? err.message : undefined);

export interface RunsRollbackTabProps {
  status: SystemStatus | null;
  isRunning: boolean;
  onCancelRun: () => Promise<void>;
  onTriggerRun?: (dryRun: boolean) => Promise<void>;
  onOpenRunLogs: (runId: number) => void;
  onRefreshAll?: () => Promise<void>;
}

export function RunsRollbackTab({
  status,
  isRunning,
  onCancelRun,
  onTriggerRun,
  onOpenRunLogs,
  onRefreshAll,
}: RunsRollbackTabProps) {
  const toast = useToast();
  const { getMeta } = useCategories();
  const [runs, setRuns] = useState<RunRecord[]>([]);
  const [runsLoading, setRunsLoading] = useState(true);
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const selectedRun = runs.find((run) => run.id === selectedId);
  const [runActions, setRunActions] = useState<RunActionRecord[]>([]);
  const [actionsLoading, setActionsLoading] = useState(false);
  const [rollbackTarget, setRollbackTarget] = useState<RunRecord | null>(null);
  const [startingRollback, setStartingRollback] = useState(false);
  const [runBusy, setRunBusy] = useState<'dry' | 'cancel' | null>(null);
  const initialMountRef = useRef(true);
  const actionReqSeqRef = useRef(0);
  const selectedRunRef = useRef<RunRecord | undefined>(undefined);
  selectedRunRef.current = selectedRun;
  const onRefreshAllRef = useRef(onRefreshAll);
  onRefreshAllRef.current = onRefreshAll;

  const selectedIdRef = useRef<number | null>(selectedId);
  selectedIdRef.current = selectedId;

  const loadActionsForRun = useCallback(
    async (run: RunRecord) => {
      const seq = ++actionReqSeqRef.current;
      setSelectedId(run.id);
      if (run.mode === 'dry_run') {
        setRunActions([]);
        setActionsLoading(false);
        return;
      }
      setActionsLoading(true);
      try {
        const res = await api.listRunActions(run.id);
        if (seq !== actionReqSeqRef.current) return;
        setRunActions(Array.isArray(res.items) ? res.items : []);
      } catch (err) {
        if (seq !== actionReqSeqRef.current) return;
        setRunActions([]);
        toast.error('读取文件变更失败', errMsg(err));
      } finally {
        if (seq === actionReqSeqRef.current) {
          setActionsLoading(false);
        }
      }
    },
    [toast],
  );

  const loadRuns = useCallback(async () => {
    setRunsLoading(true);
    try {
      const res = await api.getRuns(30);
      const list = Array.isArray(res.items) ? res.items : [];
      setRuns(list);
      if (list.length > 0) {
        const curId = selectedIdRef.current;
        const stillExists = curId !== null && list.some((r) => r.id === curId);
        if (!stillExists && list[0]) {
          void loadActionsForRun(list[0]);
        }
      }
    } catch (err) {
      toast.error('加载批次失败', errMsg(err));
    } finally {
      setRunsLoading(false);
    }
  }, [toast, loadActionsForRun]);

  const rollbackTask = useBgTask('rollback', {
    onFinished: (snap) => {
      if (snap.status === 'failed') {
        toast.error('撤销失败', snap.message || snap.errors?.[0]);
      } else if (snap.status === 'cancelled') {
        toast.warning('撤销已停止', snap.message || `已还原 ${snap.succeeded} 个动作`);
      } else if (snap.failed > 0 || (snap.errors?.length ?? 0) > 0) {
        toast.warning(
          '撤销部分完成',
          snap.message || snap.errors?.slice(0, 2).join('；'),
        );
      } else {
        toast.success(
          '撤销完成',
          snap.message || `已逆序还原 ${snap.succeeded} 个动作`,
        );
      }
      void Promise.all([loadRuns(), onRefreshAllRef.current?.()]);
      const currentSelected = selectedRunRef.current;
      if (currentSelected) {
        void loadActionsForRun(currentSelected);
      }
    },
  });

  useEffect(() => {
    void loadRuns();
  }, [loadRuns]);

  useEffect(() => {
    if (initialMountRef.current) {
      initialMountRef.current = false;
      return;
    }
    if (status && !status.running && status.last_run_at) {
      void loadRuns();
    }
  }, [status?.running, status?.last_run_at, loadRuns]);

  const handleDryRun = async () => {
    setRunBusy('dry');
    try {
      if (onTriggerRun) await onTriggerRun(true);
      else {
        const res = await api.triggerRun(true);
        toast.success(`已开始预览 #${res.run_id}`);
      }
    } catch (err) {
      toast.error('启动失败', errMsg(err));
    } finally {
      setRunBusy(null);
    }
  };

  const handleConfirmRollback = async () => {
    if (!rollbackTarget || startingRollback || rollbackTask.running) return;
    const target = rollbackTarget;
    setStartingRollback(true);
    try {
      const snap = await api.startRollbackRun(target.id);
      setRollbackTarget(null);
      rollbackTask.adopt(snap);
      toast.info(
        `已启动批次 #${target.id} 后台撤销`,
        '可在当前页面查看进度，或自由切换其他页面',
      );
    } catch (err) {
      toast.error('启动撤销失败', errMsg(err));
    } finally {
      setStartingRollback(false);
    }
  };

  const progressPct =
    status && status.total > 0
      ? Math.min(100, Math.round((status.processed / status.total) * 100))
      : 0;

  return (
    <div className="stack" data-testid="ops-runs-page">
      <div className="kk-bar">
        <span className="t-meta tnum">{runs.length} 条记录</span>
        <div className="kk-bar-group">
          <Button size="sm" loading={runsLoading} onClick={() => void loadRuns()}>
            <RefreshCw size={13} aria-hidden="true" />
            刷新
          </Button>
          {isRunning ? (
            <Button
              size="sm"
              variant="danger"
              disabled={runBusy !== null}
              onClick={() => {
                setRunBusy('cancel');
                void onCancelRun().finally(() => setRunBusy(null));
              }}
            >
              <Square size={12} aria-hidden="true" />
              停止整理
            </Button>
          ) : (
            <Button
              size="sm"
              variant="primary"
              loading={runBusy === 'dry'}
              disabled={runBusy !== null || !status?.configured}
              onClick={() => void handleDryRun()}
            >
              <TestTube2 size={13} aria-hidden="true" />
              预览整理
            </Button>
          )}
        </div>
      </div>

      <InlineTaskProgress
        task={rollbackTask.task}
        cancelling={rollbackTask.cancelling}
        onCancel={() => void rollbackTask.cancel()}
        onDismiss={() => void rollbackTask.dismiss()}
        unitLabel="个动作"
      />

      <div className="split">
        <Panel title="整理记录" className="crystal-lens" flush>
          {isRunning && status ? (
            <Stack gap="2" className="u-p-4 u-px-5 u-border-b">
              <div className="opt-row">
                <span className="t-item">
                  运行中 #{status.current_run_id} · {phaseLabel(status.phase)}
                </span>
                <span className="t-meta mono tnum">
                  {status.processed}/{status.total} ({progressPct}%)
                </span>
              </div>
              <div className="prism-progress">
                <ProgressBar value={progressPct} ariaLabel="当前批次执行进度" />
              </div>
            </Stack>
          ) : null}

          {runsLoading && runs.length === 0 ? (
            <div className="panel-body">
              <Skeleton size="item" />
              <Skeleton size="item" />
              <Skeleton size="item" />
            </div>
          ) : runs.length === 0 ? (
            <div className="panel-body">
              <EmptyState
                compact
                icon={<History size={20} />}
                title="暂无整理记录"
              />
            </div>
          ) : (
            <TableWrap>
              <table className="runs-table" data-testid="runs-list">
                <thead>
                  <tr>
                    <th>批次</th>
                    <th>模式与状态</th>
                    <th>处理统计</th>
                    <th className="u-right">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {runs.map((run) => {
                    const [stText, stTone] =
                      RUN_STATUS_META[(run.status || '').toLowerCase()] ?? [
                        run.status || '未知',
                        'b-warn',
                      ];
                    const isDry = run.mode === 'dry_run';
                    const isSel = selectedRun?.id === run.id;
                    const extraCategories = Object.entries(run.category_counts ?? {}).filter(
                      ([catId, cnt]) =>
                        catId !== 'jav' &&
                        catId !== 'cn' &&
                        typeof cnt === 'number' &&
                        cnt > 0,
                    );
                    const canRollback =
                      !isDry &&
                      run.status !== 'running' &&
                      ((run.ingested_count ?? 0) > 0 ||
                        extraCategories.length > 0 ||
                        run.jav_count > 0 ||
                        run.cn_count > 0 ||
                        run.ops_used > 0);
                    return (
                      <tr
                        key={run.id}
                        tabIndex={0}
                        aria-selected={isSel}
                        className={isSel ? 'is-selected' : undefined}
                        onClick={() => void loadActionsForRun(run)}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter' || e.key === ' ') {
                            e.preventDefault();
                            void loadActionsForRun(run);
                          }
                        }}
                      >
                        <td>
                          <div className="u-grid u-gap-1">
                            <span className="badge mono u-self-start">#{run.id}</span>
                            <span className="t-meta mono tnum">
                              {formatShortTime(run.started_at)}
                            </span>
                          </div>
                        </td>
                        <td>
                          <div className="u-flex u-wrap u-items-center u-gap-1">
                            <span className="badge">{isDry ? '预览' : '整理'}</span>
                            <span className={`badge ${stTone}`}>{stText}</span>
                          </div>
                        </td>
                        <td>
                          <div className="u-grid u-gap-1">
                            <div className="runs-stats-meta mono tnum">
                              <span>{getMeta('jav').name} {run.jav_count}</span>
                              <span>{getMeta('cn').name} {run.cn_count}</span>
                              {extraCategories.map(([catId, cnt]) => (
                                <span key={catId}>
                                  {getMeta(catId).name} {cnt}
                                </span>
                              ))}
                              <span>跳过 {run.skipped_count}</span>
                              <span>清理 {run.deleted_count}</span>
                              <span>操作 {run.ops_used}</span>
                              <span>{formatDuration(run.started_at, run.finished_at)}</span>
                            </div>
                            {run.error_msg ? (
                              <div className="t-meta u-danger u-break-word">
                                {run.error_msg}
                              </div>
                            ) : null}
                          </div>
                        </td>
                        <td className="u-right" onClick={(e) => e.stopPropagation()}>
                          <div className="runs-actions-cell">
                            <Button
                              size="sm"
                              variant="ghost"
                              onClick={() => onOpenRunLogs(run.id)}
                            >
                              <FileText size={13} aria-hidden="true" />
                              日志
                            </Button>
                            {canRollback ? (
                              <Button
                                size="sm"
                                className="btn-danger"
                                disabled={rollbackTask.running || startingRollback}
                                onClick={() => setRollbackTarget(run)}
                              >
                                <RotateCcw size={13} aria-hidden="true" />
                                撤销
                              </Button>
                            ) : null}
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </TableWrap>
          )}
        </Panel>

        <Panel
          title={selectedRun?.mode === 'dry_run' ? '整理预览' : '文件变更'}
          badge={
            selectedRun && selectedRun.mode !== 'dry_run' && !actionsLoading ? (
              <span className="badge tnum">{runActions.length} 条</span>
            ) : undefined
          }
          className={`crystal-lens sticky runs-detail-panel${selectedRun ? ' has-selection' : ''}`}
          flush
        >
          {selectedRun ? (
            <div className="runs-detail-summary">
              <div className="u-flex u-wrap u-items-center u-gap-2">
                <span className="badge mono">#{selectedRun.id}</span>
                <span className="t-meta mono tnum">
                  {formatShortTime(selectedRun.started_at)}
                </span>
                <span className="t-meta mono tnum">
                  耗时 {formatDuration(selectedRun.started_at, selectedRun.finished_at)}
                </span>
              </div>
              <Button
                size="sm"
                variant="ghost"
                onClick={() => onOpenRunLogs(selectedRun.id)}
              >
                <FileText size={13} aria-hidden="true" />
                查看本批日志
              </Button>
            </div>
          ) : null}
          {!selectedRun ? (
            <div className="panel-body">
              <EmptyState
                compact
                icon={<History size={20} />}
                title="选择一条整理记录"
              />
            </div>
          ) : selectedRun.mode === 'dry_run' ? (
            <div className="panel-body">
              {selectedRun.status === 'running' ? '正在预览…' : <PreviewResults key={selectedRun.id} runId={selectedRun.id} />}
            </div>
          ) : actionsLoading ? (
            <div className="panel-body">
              <Skeleton size="md" />
              <Skeleton size="md" />
            </div>
          ) : runActions.length === 0 ? (
            <div className="panel-body">
              <EmptyState
                compact
                icon={<History size={20} />}
                title="本次整理没有文件变更"
                description={`跳过 ${selectedRun.skipped_count} · 清理 ${selectedRun.deleted_count} · 操作 ${selectedRun.ops_used}`}
              />
            </div>
          ) : (
            <div className="list">
              {runActions.map((act) => (
                <div className="row" key={act.id}>
                  <div className="row-main">
                    <div className="row-title u-wrap">
                      <span className="badge mono">#{act.seq}</span>
                      <span className="badge b-accent">{ACTION_NAMES[act.action_type] || act.action_type}</span>
                      <span className="badge">{ACTION_STATES[act.status] || act.status}</span>
                    </div>
                    <div className="t-meta mono u-break-all">
                      {act.old_name} → {act.new_name}
                    </div>
                  </div>
                </div>
              ))}
            </div>
          )}
        </Panel>
      </div>

      <ConfirmDialog
        open={rollbackTarget !== null}
        title={`撤销整理 #${rollbackTarget?.id ?? ''}？`}
        tone="danger"
        confirmLabel="确认撤销"
        busyLabel="正在启动…"
        busy={startingRollback}
        description="将在后台按记录逆序撤销文件变更：移动或重命名的文件将移回原目录并恢复原名；复制、硬链接与软链接仅在原文件仍存在且校验一致时删除目标副本（原文件缺失或已变化时保留最后一份文件）。洗版回收的文件仍保留在回收站中，非空目录内的个人文件会保留。"
        onCancel={() => {
          if (!startingRollback) setRollbackTarget(null);
        }}
        onConfirm={() => void handleConfirmRollback()}
      />
    </div>
  );
}
