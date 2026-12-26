import { useCallback, useEffect, useRef, useState } from 'react';
import { Link2Off, RefreshCw } from 'lucide-react';
import { InlineTaskProgress, useBgTask } from '../../components/InlineTaskProgress';
import { useToast } from '../../components/Toast';
import {
  Button,
  Cluster,
  ConfirmDialog,
  EmptyState,
  InlineRow,
  Panel,
  ProgressBar,
  Skeleton,
  TableWrap,
} from '../../components/ui';
import { api } from '../../lib/api';
import { formatTimestamp } from '../../lib/format';
import type { DeadlinkScanScope, DeadlinksListResponse, HistoryItem } from '../../types/api';
import { TypeBadge } from '../inbox/shared';
import { getErrorMessage } from './shared';

type DeadlinkBatchChoice = 'unchecked' | 'all' | '20' | '50' | '100' | '200';

export interface DeadlinksTabProps {
  onCountChange?: (count: number) => void;
}

export function DeadlinksTab({ onCountChange }: DeadlinksTabProps) {
  const toast = useToast();
  const onCountChangeRef = useRef(onCountChange);
  onCountChangeRef.current = onCountChange;

  const [data, setData] = useState<DeadlinksListResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [scanChoice, setScanChoice] = useState<DeadlinkBatchChoice>('unchecked');
  const [starting, setStarting] = useState(false);
  const [cleanTarget, setCleanTarget] = useState<HistoryItem | null>(null);
  const [cleaning, setCleaning] = useState(false);

  const loadDeadlinks = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.listDeadlinks();
      const items = Array.isArray(res.items) ? res.items : [];
      setData({ ...res, items });
      onCountChangeRef.current?.(items.length);
    } catch (err) {
      toast.error('读取失效记录失败', getErrorMessage(err));
    } finally {
      setLoading(false);
    }
  }, [toast]);

  const deadlinksTask = useBgTask('deadlinks', {
    onFinished: (snap) => {
      if (snap.status === 'failed') {
        toast.error('云盘检查失败', snap.message || snap.errors?.[0]);
      } else if (snap.status === 'cancelled') {
        toast.warning('已停止检查', snap.message || `已检查 ${snap.done} 条`);
      } else if (snap.failed > 0 || (snap.errors?.length ?? 0) > 0) {
        toast.warning('云盘检查完成（存在异常）', snap.message || `已检查 ${snap.done} 条`);
      } else {
        toast.success('检查完成', snap.message || `已检查 ${snap.done} 条`);
      }
      void loadDeadlinks();
    },
  });

  useEffect(() => {
    void loadDeadlinks();
  }, [loadDeadlinks]);

  const handleScan = async () => {
    if (starting || deadlinksTask.running) return;
    setStarting(true);
    try {
      const scope: DeadlinkScanScope =
        scanChoice === 'unchecked' || scanChoice === 'all' ? scanChoice : 'batch';
      const limit = scope === 'batch' ? Number(scanChoice) : 0;
      const snap = await api.startDeadlinksScan(limit, scope);
      deadlinksTask.adopt(snap);
      toast.info('已启动后台云盘检查', '可在当前页面查看进度，或自由切换其他页面');
    } catch (err) {
      toast.error('云盘检查启动失败', getErrorMessage(err));
    } finally {
      setStarting(false);
    }
  };

  const handleClean = async () => {
    if (!cleanTarget) return;
    setCleaning(true);
    try {
      await api.cleanDeadlink(cleanTarget.id);
      toast.success('已清理失效记录', cleanTarget.jav_title || cleanTarget.original_name);
      setCleanTarget(null);
      await loadDeadlinks();
    } catch (err) {
      toast.error('清理失败', getErrorMessage(err));
    } finally {
      setCleaning(false);
    }
  };

  const checkedCount = data?.checked_count ?? 0;
  const totalIngested = data?.total_ingested ?? 0;
  const pct =
    totalIngested > 0
      ? Math.min(100, Math.round((checkedCount / totalIngested) * 100))
      : 0;
  const items = data?.items ?? [];

  return (
    <div className="stack" data-testid="gov-deadlinks-page">
      <div className="kk-bar">
        <div className="u-grid u-gap-1">
          <span className="t-meta tnum">{items.length} 条失效记录</span>
          <span className="t-meta">
            核对已入库记录在云盘中是否仍然存在；点击「清理记录」仅移除数据库失效残留，不会删除云盘文件。
          </span>
        </div>
        <div className="kk-bar-group">
          <select
            className="input"
            aria-label="云盘巡检范围"
            data-testid="deadlinks-scan-scope"
            value={scanChoice}
            disabled={deadlinksTask.running}
            onChange={(e) => setScanChoice(e.target.value as DeadlinkBatchChoice)}
          >
            <option value="unchecked">全部未检查（推荐）</option>
            <option value="all">全部记录</option>
            <option value="20">每批 20 条（防风控）</option>
            <option value="50">每批 50 条</option>
            <option value="100">每批 100 条</option>
            <option value="200">每批 200 条</option>
          </select>
          <Button
            variant="primary"
            loading={starting}
            disabled={deadlinksTask.running}
            onClick={() => void handleScan()}
          >
            <RefreshCw size={14} aria-hidden="true" />
            {deadlinksTask.running ? '检查中…' : '检查云盘'}
          </Button>
        </div>
      </div>

      <InlineTaskProgress
        task={deadlinksTask.task}
        cancelling={deadlinksTask.cancelling}
        onCancel={() => void deadlinksTask.cancel()}
        onDismiss={() => void deadlinksTask.dismiss()}
        unitLabel="条"
      />

      <Panel title="检查进度" className="crystal-lens">
        <div className="kv u-gap-2">
          <InlineRow justify="between" wrap gap="2">
            <span className="t-item tnum">
              检查进度：{checkedCount} / {totalIngested} 条（{pct}%）
            </span>
          </InlineRow>
          <div className="prism-progress">
            <ProgressBar value={pct} minVisible={totalIngested > 0} ariaLabel="检查进度" />
          </div>
        </div>

        {loading ? (
          <Skeleton size="lg" />
        ) : items.length === 0 ? (
          <EmptyState
            compact
            icon={<Link2Off size={20} />}
            title="暂无失效记录"
          />
        ) : (
          <TableWrap>
            <table className="tbl">
              <thead>
                <tr>
                  <th>资源</th>
                  <th>类型</th>
                  <th>云端目标路径</th>
                  <th>检查时间</th>
                  <th className="u-right">操作</th>
                </tr>
              </thead>
              <tbody>
                {items.map((item) => {
                  return (
                    <tr key={item.id}>
                      <td>
                        <Cluster gap="1">
                          {item.jav_number ? (
                            <span className="badge mono">{item.jav_number}</span>
                          ) : null}
                          <span className="t-item">{item.jav_title || item.original_name}</span>
                        </Cluster>
                      </td>
                      <td>
                        <TypeBadge type={item.media_type} />
                      </td>
                      <td className="mono t-meta u-break-all">
                        {item.target_dir || '—'}
                      </td>
                      <td className="mono t-meta tnum u-nowrap">
                        {formatTimestamp(item.last_checked_at)}
                      </td>
                      <td className="u-right">
                        <Button
                          size="sm"
                          className="btn-danger"
                          onClick={() => setCleanTarget(item)}
                        >
                          清理记录
                        </Button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </TableWrap>
        )}
      </Panel>

      <ConfirmDialog
        open={cleanTarget !== null}
        title="确认清理失效记录"
        tone="danger"
        confirmLabel="确认清理"
        busyLabel="正在清理…"
        busy={cleaning}
        description={`确定清理失效记录「${cleanTarget?.jav_title || cleanTarget?.original_name || ''}」吗？`}
        onCancel={() => {
          if (!cleaning) setCleanTarget(null);
        }}
        onConfirm={() => void handleClean()}
      />
    </div>
  );
}
