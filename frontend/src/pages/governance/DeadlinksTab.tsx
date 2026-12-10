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
import { getErrorMessage, getMediaBadgeMeta } from './shared';

export interface DeadlinksTabProps {
  onCountChange?: (count: number) => void;
}

export function DeadlinksTab({ onCountChange }: DeadlinksTabProps) {
  const toast = useToast();
  const onCountChangeRef = useRef(onCountChange);
  onCountChangeRef.current = onCountChange;

  const [data, setData] = useState<DeadlinksListResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [batchLimit, setBatchLimit] = useState(50);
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
      toast.error('加载死链列表失败', getErrorMessage(err));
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
        toast.warning('巡检已提前安全停止', res.message || `已巡检 ${res.checked} 条`);
      } else {
        toast.success('本批死链巡检完成', `核验 ${res.checked} 条，发现死链 ${res.missing} 条`);
      }
      await loadDeadlinks();
    } catch (err) {
      toast.error('死链巡检失败', getErrorMessage(err));
    } finally {
      setScanning(false);
    }
  };

  const handleClean = async () => {
    if (!cleanTarget) return;
    setCleaning(true);
    try {
      await api.cleanDeadlink(cleanTarget.id);
      toast.success('已清理死链记录', cleanTarget.jav_title || cleanTarget.original_name);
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
        <span className="t-meta tnum">{items.length} 条死链</span>
        <div className="kk-bar-group">
          <select
            className="input"
            aria-label="单批巡检上限"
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
            手动巡检一批
          </Button>
        </div>
      </div>

      <Panel title="游标轮转巡检与失效清单">
        <div className="kv u-gap-2">
          <InlineRow justify="between" wrap gap="2">
            <span className="t-item tnum">
              游标巡检进度：{checkedCount} / {totalIngested} 条（{pct}%）
            </span>
            <span className="badge">按 last_checked_at 升序轮转 · 限速保护</span>
          </InlineRow>
          <ProgressBar value={pct} minVisible={totalIngested > 0} ariaLabel="游标巡检进度" />
        </div>

        {scanResult ? (
          <div className={`notice-bar ${scanResult.stopped_early ? '' : 'is-info'}`}>
            <span className="u-inline-flex u-items-center u-gap-1">
              {scanResult.stopped_early ? <AlertTriangle size={14} aria-hidden="true" /> : null}
              最近巡检：已核验 {scanResult.checked} 条 · 发现失效 {scanResult.missing} 条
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
            title="当前没有失效死链记录"
            description="已核验的入库记录在云端均有效。可在「系统设置 → 风控与退避」中开启每周定时游标巡检。"
          />
        ) : (
          <TableWrap>
            <table className="tbl">
              <thead>
                <tr>
                  <th>资源</th>
                  <th>类型</th>
                  <th>云端目标路径</th>
                  <th>核验时间</th>
                  <th className="u-right">操作</th>
                </tr>
              </thead>
              <tbody>
                {items.map((item) => {
                  const mediaBadge = getMediaBadgeMeta(item.media_type);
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
                        <span className={`badge ${mediaBadge.className}`}>
                          {mediaBadge.label}
                        </span>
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
        title="确认清理死链记录"
        tone="danger"
        confirmLabel="确认清理"
        busyLabel="正在清理…"
        busy={cleaning}
        description={`确定清理失效记录「${cleanTarget?.jav_title || cleanTarget?.original_name || ''}」及其关联死链状态吗？`}
        onCancel={() => {
          if (!cleaning) setCleanTarget(null);
        }}
        onConfirm={() => void handleClean()}
      />
    </div>
  );
}
