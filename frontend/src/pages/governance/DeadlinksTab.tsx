import { useCallback, useEffect, useRef, useState } from 'react';
import { AlertTriangle, Link2Off, RefreshCw } from 'lucide-react';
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
import type {
  DeadlinksListResponse,
  DeadlinksScanResponse,
  HistoryItem,
} from '../../types/api';
import { TypeBadge } from '../inbox/shared';
import { getErrorMessage } from './shared';

export interface DeadlinksTabProps {
  onCountChange?: (count: number) => void;
}

export function DeadlinksTab({ onCountChange }: DeadlinksTabProps) {
  const toast = useToast();
  const onCountChangeRef = useRef(onCountChange);
  onCountChangeRef.current = onCountChange;

  const [data, setData] = useState<DeadlinksListResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [batchLimit, setBatchLimit] = useState(20);
  const [scanning, setScanning] = useState(false);
  const [scanResult, setScanResult] = useState<DeadlinksScanResponse | null>(null);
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

  useEffect(() => {
    void loadDeadlinks();
  }, [loadDeadlinks]);

  const handleScan = async () => {
    setScanning(true);
    try {
      const res = await api.scanDeadlinks(batchLimit);
      setScanResult(res);
      if (res.stopped_early) {
        toast.warning('已停止检查', res.message || `已检查 ${res.checked} 条`);
      } else {
        toast.success('检查完成', `检查 ${res.checked} 条，发现失效文件 ${res.missing} 条`);
      }
      await loadDeadlinks();
    } catch (err) {
      toast.error('云盘检查失败', getErrorMessage(err));
    } finally {
      setScanning(false);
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
        <span className="t-meta tnum">{items.length} 条失效记录</span>
        <div className="kk-bar-group">
          <select
            className="input"
            aria-label="单批检查上限"
            value={batchLimit}
            onChange={(e) => setBatchLimit(Number(e.target.value))}
          >
            <option value={20}>每批 20 条</option>
            <option value={50}>每批 50 条</option>
            <option value={100}>每批 100 条</option>
            <option value={200}>每批 200 条</option>
          </select>
          <Button variant="primary" loading={scanning} onClick={() => void handleScan()}>
            <RefreshCw size={14} aria-hidden="true" />
            检查云盘
          </Button>
        </div>
      </div>

      <Panel title="检查进度">
        <div className="kv u-gap-2">
          <InlineRow justify="between" wrap gap="2">
            <span className="t-item tnum">
              检查进度：{checkedCount} / {totalIngested} 条（{pct}%）
            </span>
          </InlineRow>
          <ProgressBar value={pct} minVisible={totalIngested > 0} ariaLabel="检查进度" />
        </div>

        {scanResult ? (
          <div className={`notice-bar ${scanResult.stopped_early ? '' : 'is-info'}`}>
            <span className="u-inline-flex u-items-center u-gap-1">
              {scanResult.stopped_early ? <AlertTriangle size={14} aria-hidden="true" /> : null}
              最近检查：已检查 {scanResult.checked} 条 · 发现失效 {scanResult.missing} 条
              {scanResult.message ? ` · ${scanResult.message}` : ''}
            </span>
          </div>
        ) : null}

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
