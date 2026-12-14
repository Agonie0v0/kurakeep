import { useCallback, useEffect, useRef, useState } from 'react';
import {
  AlertTriangle,
  FileText,
  History,
  RefreshCw,
  RotateCcw,
  Square,
  TestTube2,
} from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Button,
  Callout,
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
  const [selectedRun, setSelectedRun] = useState<RunRecord | null>(null);
  const [runActions, setRunActions] = useState<RunActionRecord[]>([]);
  const [actionsLoading, setActionsLoading] = useState(false);
  const [rollbackTarget, setRollbackTarget] = useState<RunRecord | null>(null);
  const [rollingBack, setRollingBack] = useState(false);
  const [runBusy, setRunBusy] = useState<'dry' | 'cancel' | null>(null);
  const initialMountRef = useRef(true);
  const actionReqSeqRef = useRef(0);

  const loadRuns = useCallback(async () => {
    setRunsLoading(true);
    try {
      const res = await api.getRuns(30);
      setRuns(Array.isArray(res.items) ? res.items : []);
    } catch (err) {
      toast.error('加载批次失败', errMsg(err));
    } finally {
      setRunsLoading(false);
    }
  }, [toast]);

  const loadActionsForRun = useCallback(
    async (run: RunRecord) => {
      const seq = ++actionReqSeqRef.current;
      setSelectedRun(run);
      setActionsLoading(true);
      try {
        const res = await api.listRunActions(run.id);
        if (seq !== actionReqSeqRef.current) return;
        setRunActions(Array.isArray(res.items) ? res.items : []);
      } catch (err) {
        if (seq !== actionReqSeqRef.current) return;
        setRunActions([]);
        toast.error('加载批次操作流水失败', errMsg(err));
      } finally {
        if (seq === actionReqSeqRef.current) {
          setActionsLoading(false);
        }
      }
    },
    [toast],
  );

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
        toast.success(`已启动试运行 #${res.run_id}`);
      }
    } catch (err) {
      toast.error('触发运行失败', errMsg(err));
    } finally {
      setRunBusy(null);
    }
  };

  const handleConfirmRollback = async () => {
    if (!rollbackTarget) return;
    setRollingBack(true);
    try {
      const res = await api.rollbackRun(rollbackTarget.id);
      if (res.failed > 0 || res.errors?.length > 0) {
        toast.warning(
          `批次 #${rollbackTarget.id} 回滚部分完成：还原 ${res.reverted}，失败 ${res.failed}`,
          res.errors?.slice(0, 2).join('；') || res.note,
        );
      } else {
        toast.success(
          `批次 #${rollbackTarget.id} 回滚完成`,
          `已逆序还原 ${res.reverted} 项保留文件${res.note ? ` · ${res.note}` : ''}`,
        );
      }
      setRollbackTarget(null);
      await Promise.all([loadRuns(), onRefreshAll?.()]);
      if (selectedRun?.id === rollbackTarget.id) {
        await loadActionsForRun(rollbackTarget);
      }
    } catch (err) {
      toast.error('回滚失败', errMsg(err));
    } finally {
      setRollingBack(false);
    }
  };

  const progressPct =
    status && status.total > 0
      ? Math.min(100, Math.round((status.processed / status.total) * 100))
      : 0;

  return (
    <div className="stack" data-testid="ops-runs-page">
      <div className="kk-bar">
        <span className="t-meta tnum">{runs.length} 个历史批次</span>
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
              中止当前任务
            </Button>
          ) : (
            <Button
              size="sm"
              variant="primary"
              loading={runBusy === 'dry'}
              disabled={runBusy !== null}
              onClick={() => void handleDryRun()}
            >
              <TestTube2 size={13} aria-hidden="true" />
              试运行
            </Button>
          )}
        </div>
      </div>

      <Callout
        tone="warn"
        icon={<AlertTriangle size={15} aria-hidden="true" />}
        title="有限可逆回滚说明"
      >
        回滚仅按流水逆序移回本轮保留的文件并恢复原名，不恢复已清理的冗余文件，也不提供全库快照。
      </Callout>

      <div className="split">
        <Panel title="执行批次列表" flush>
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
              <ProgressBar value={progressPct} ariaLabel="当前批次执行进度" />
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
                title="暂无执行批次"
                description="点击右上角「试运行」开始首轮模拟。"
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
                            <span className="badge">{isDry ? '试运行' : '正式'}</span>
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
                              <span>ops {run.ops_used}</span>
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
                                onClick={() => setRollbackTarget(run)}
                              >
                                <RotateCcw size={13} aria-hidden="true" />
                                回滚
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
          title={selectedRun ? `批次 #${selectedRun.id} 操作流水` : '批次操作流水'}
          badge={
            selectedRun ? (
              <span className="badge tnum">{runActions.length} 条动作</span>
            ) : undefined
          }
          className="sticky"
          flush
        >
          {!selectedRun ? (
            <div className="panel-body">
              <EmptyState
                compact
                icon={<History size={20} />}
                title="选择左侧运行批次查看审计动作"
                description="点击任意批次行，可查看该轮执行的云端移动与重命名流水记录。"
              />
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
                title="该批次无文件变更流水"
                description="试运行或无文件移动的批次不会产生可回滚的文件动作记录。"
              />
            </div>
          ) : (
            <div className="list">
              {runActions.map((act) => (
                <div className="row" key={act.id}>
                  <div className="row-main">
                    <div className="row-title u-wrap">
                      <span className="badge mono">#{act.seq}</span>
                      <span className="badge b-accent">{act.action_type}</span>
                      <span className="badge">{act.status}</span>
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
        title={`确认回滚批次 #${rollbackTarget?.id ?? ''} 的保留文件`}
        tone="danger"
        confirmLabel="确认执行有限回滚"
        busyLabel="正在逆序回滚…"
        busy={rollingBack}
        description={`将按审计流水逆序还原批次 #${rollbackTarget?.id ?? ''} 中所有已移动或重命名的保留文件。注意：已清理的垃圾文件不会从回收站恢复，且该操作受网盘限速保护。`}
        onCancel={() => {
          if (!rollingBack) setRollbackTarget(null);
        }}
        onConfirm={() => void handleConfirmRollback()}
      />
    </div>
  );
}
