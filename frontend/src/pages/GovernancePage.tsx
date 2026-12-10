import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Copy,
  FolderOpen,
  Link2Off,
  Play,
  RefreshCw,
  ScanSearch,
  Settings as SettingsIcon,
  Sparkles,
  Trash2,
  Tv,
} from 'lucide-react';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { useToast } from '../components/Toast';
import {
  Badge,
  Button,
  ConfirmDialog,
  EmptyState,
  KpiStrip,
  PageHeader,
  Panel,
  SectionTabs,
  Segmented,
  Skeleton,
} from '../components/ui';
import { api } from '../lib/api';
import { formatBytes, formatShortTime, formatTimestamp } from '../lib/format';
import type {
  DeadlinksListResponse,
  DeadlinksScanResponse,
  DuplicateGroup,
  EmbyStatusResponse,
  GovernanceTabId,
  HistoryItem,
  NavPage,
  PublicAppConfig,
  RewashExecuteResponse,
  RewashPreviewItem,
  RewashPreviewResponse,
} from '../types/api';

export type GovernanceSubRoute = GovernanceTabId;

export interface GovernancePageProps {
  activeTab?: GovernanceTabId;
  subRoute?: GovernanceSubRoute;
  onTabChange?: (tab: GovernanceTabId) => void;
  counts?: {
    dupCount?: number;
    deadlinkCount?: number;
    embyPendingCount?: number;
  };
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onCountsChange?: (counts: {
    dupCount?: number;
    deadlinkCount?: number;
    embyPendingCount?: number;
  }) => void;
}

/* ==================== 1. 重复检测 ==================== */

type DupStatusFilter = 'pending' | 'resolved' | 'all';

function DuplicatesView({
  onCountChange,
}: {
  onCountChange?: (count: number) => void;
}) {
  const toast = useToast();
  const [statusFilter, setStatusFilter] = useState<DupStatusFilter>('pending');
  const [groups, setGroups] = useState<DuplicateGroup[]>([]);
  const [loading, setLoading] = useState(true);
  const [scanning, setScanning] = useState(false);
  const [keepMap, setKeepMap] = useState<Record<number, number[]>>({});
  const [busyGroupId, setBusyGroupId] = useState<number | null>(null);
  const [confirmGroup, setConfirmGroup] = useState<{
    group: DuplicateGroup;
    keepIds: number[];
    deleteCount: number;
  } | null>(null);

  const loadGroups = useCallback(
    async (st: DupStatusFilter = statusFilter) => {
      setLoading(true);
      try {
        const res = await api.listDuplicates(st);
        const list = Array.isArray(res.items) ? res.items : [];
        setGroups(list);
        if (st === 'pending') {
          onCountChange?.(list.length);
        }
        setKeepMap((prev) => {
          const next = { ...prev };
          for (const g of list) {
            if (!next[g.id] || next[g.id]!.length === 0) {
              const recId =
                g.recommended_id && g.records.some((r) => r.id === g.recommended_id)
                  ? g.recommended_id
                  : g.records[0]?.id;
              next[g.id] = recId ? [recId] : [];
            }
          }
          return next;
        });
      } catch (err) {
        toast.error('加载重复组失败', err instanceof Error ? err.message : undefined);
      } finally {
        setLoading(false);
      }
    },
    [onCountChange, statusFilter, toast],
  );

  useEffect(() => {
    void loadGroups(statusFilter);
  }, [loadGroups, statusFilter]);

  const handleScan = async () => {
    setScanning(true);
    try {
      const res = await api.scanDuplicates();
      toast.success('本地指纹扫描完成', `发现 ${res.groups ?? 0} 组重复`);
      setStatusFilter('pending');
      await loadGroups('pending');
    } catch (err) {
      toast.error('扫描重复失败', err instanceof Error ? err.message : undefined);
    } finally {
      setScanning(false);
    }
  };

  const toggleKeepRecord = (groupId: number, recordId: number) => {
    setKeepMap((prev) => {
      const cur = new Set(prev[groupId] ?? []);
      if (cur.has(recordId)) cur.delete(recordId);
      else cur.add(recordId);
      return { ...prev, [groupId]: Array.from(cur) };
    });
  };

  const handleKeepAll = async (group: DuplicateGroup) => {
    setBusyGroupId(group.id);
    try {
      await api.resolveDuplicate(group.id, { action: 'keep_all' });
      toast.success('已标记为全部保留', group.fingerprint);
      await loadGroups(statusFilter);
    } catch (err) {
      toast.error('处置失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyGroupId(null);
    }
  };

  const handleConfirmKeepSelected = async () => {
    if (!confirmGroup) return;
    const { group, keepIds } = confirmGroup;
    setBusyGroupId(group.id);
    try {
      const res = await api.resolveDuplicate(group.id, {
        action: 'keep_selected',
        keep_ids: keepIds,
      });
      if (res.errors && res.errors.length > 0) {
        toast.warning(
          `部分清理完成：删除 ${res.deleted} 份`,
          res.errors.slice(0, 2).join('；'),
        );
      } else {
        toast.success('重复处置完成', `已保留 ${keepIds.length} 份，清理 ${res.deleted} 份`);
      }
      setConfirmGroup(null);
      await loadGroups(statusFilter);
    } catch (err) {
      toast.error('删除重复文件失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyGroupId(null);
    }
  };

  return (
    <div className="stack" data-testid="gov-duplicates-page">
      <div className="kk-bar">
        <span className="t-meta tnum">{groups.length} 组</span>
        <div className="kk-bar-group">
          <Segmented<DupStatusFilter>
            ariaLabel="重复组状态筛选"
            value={statusFilter}
            onChange={setStatusFilter}
            options={[
              { value: 'pending', label: '待处置' },
              { value: 'resolved', label: '已处理' },
              { value: 'all', label: '全部' },
            ]}
          />
          <Button variant="primary" loading={scanning} onClick={() => void handleScan()}>
            <ScanSearch size={14} aria-hidden="true" />
            重新扫描（零云端请求）
          </Button>
        </div>
      </div>

      {loading ? (
        <Panel>
          <Skeleton style={{ height: '8rem' }} />
          <Skeleton style={{ height: '8rem' }} />
        </Panel>
      ) : groups.length === 0 ? (
        <Panel>
          <EmptyState
            icon={<Copy size={20} />}
            title={statusFilter === 'pending' ? '当前没有待处置的重复资源' : '暂无重复组记录'}
            description="点击右上角「重新扫描」，系统将基于本地历史入库指纹（零云端请求）快速比对同番号或同片名重复文件。"
            actions={
              <Button size="sm" variant="primary" loading={scanning} onClick={() => void handleScan()}>
                立即扫描
              </Button>
            }
          />
        </Panel>
      ) : (
        groups.map((group) => {
          const isPending = group.status === 'pending';
          const keptSet = new Set(keepMap[group.id] ?? []);
          const deleteCount = group.records.filter((r) => !keptSet.has(r.id)).length;
          const isBusy = busyGroupId === group.id;
          return (
            <Panel
              key={group.id}
              title={
                <span style={{ display: 'inline-flex', alignItems: 'center', gap: '0.5rem', flexWrap: 'wrap' }}>
                  <span className={`badge ${group.media_type === 'jav' ? 'b-jav' : 'b-cn'}`}>
                    {group.media_type === 'jav' ? '日区指纹' : '国产指纹'}
                  </span>
                  <span className="mono">{group.fingerprint}</span>
                  {!isPending ? <span className="badge b-ok">已处理</span> : null}
                </span>
              }
              actions={
                isPending ? (
                  <>
                    <Button
                      size="sm"
                      disabled={isBusy}
                      onClick={() => void handleKeepAll(group)}
                    >
                      全部保留
                    </Button>
                    <Button
                      size="sm"
                      variant="primary"
                      loading={isBusy}
                      disabled={keptSet.size === 0 || deleteCount === 0}
                      onClick={() =>
                        setConfirmGroup({
                          group,
                          keepIds: Array.from(keptSet),
                          deleteCount,
                        })
                      }
                    >
                      <Trash2 size={13} aria-hidden="true" />
                      保留所选 ({keptSet.size}) 并删其余 ({deleteCount})
                    </Button>
                  </>
                ) : (
                  <span className="t-meta">{formatShortTime(group.updated_at)}</span>
                )
              }
            >
              <div className="gov-compare-grid">
                {group.records.map((rec) => {
                  const isKept = keptSet.has(rec.id);
                  const isRec = rec.id === group.recommended_id;
                  return (
                    <label
                      key={rec.id}
                      className={`kv${isPending && isKept ? ' is-picked' : ''}`}
                      style={{ cursor: isPending ? 'pointer' : 'default', gap: '0.375rem' }}
                    >
                      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '0.5rem' }}>
                        <span style={{ display: 'inline-flex', alignItems: 'center', gap: '0.5rem' }}>
                          {isPending ? (
                            <input
                              type="checkbox"
                              checked={isKept}
                              disabled={isBusy}
                              onChange={() => toggleKeepRecord(group.id, rec.id)}
                              aria-label={`保留记录 #${rec.id}`}
                            />
                          ) : null}
                          {isRec ? (
                            <span className="badge b-ok">系统推荐保留</span>
                          ) : isPending ? (
                            <span className={`badge ${isKept ? 'b-accent' : 'b-danger'}`}>
                              {isKept ? '已选保留' : '待移入回收站'}
                            </span>
                          ) : (
                            <span className="badge">#{rec.id}</span>
                          )}
                        </span>
                        <span className="t-meta mono tnum">#{rec.id}</span>
                      </div>

                      <div className="t-item" style={{ wordBreak: 'break-word' }}>
                        {rec.jav_title || rec.original_name}
                      </div>

                      <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.375rem' }}>
                        {rec.jav_number ? (
                          <span className="badge mono">
                            {rec.jav_number}{rec.jav_suffix}
                          </span>
                        ) : null}
                        {rec.quality_tier ? (
                          <span className="badge b-accent">{rec.quality_tier}</span>
                        ) : null}
                        {rec.file_size ? (
                          <span className="badge mono tnum">{formatBytes(rec.file_size)}</span>
                        ) : null}
                        <span className="badge mono">{formatShortTime(rec.ts)}</span>
                      </div>

                      <div className="t-meta mono" style={{ wordBreak: 'break-all' }}>
                        {rec.target_dir || rec.source_path || '—'}
                      </div>
                    </label>
                  );
                })}
              </div>
            </Panel>
          );
        })
      )}

      <ConfirmDialog
        open={confirmGroup !== null}
        title="确认保留所选并删除其余重复文件"
        tone="danger"
        confirmLabel="确认删除其余重复项"
        busyLabel="正在清理重复文件…"
        busy={busyGroupId !== null}
        description={
          confirmGroup
            ? `指纹「${confirmGroup.group.fingerprint}」将保留 ${confirmGroup.keepIds.length} 份，并把其余 ${confirmGroup.deleteCount} 份经限速器移出云盘（记入审计日志）。`
            : ''
        }
        onCancel={() => {
          if (busyGroupId === null) setConfirmGroup(null);
        }}
        onConfirm={() => void handleConfirmKeepSelected()}
      />
    </div>
  );
}

/* ==================== 2. 存量库回洗 ==================== */

function RewashView() {
  const toast = useToast();
  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [dirRef, setDirRef] = useState('');
  const [pickerOpen, setPickerOpen] = useState(false);
  const [previewing, setPreviewing] = useState(false);
  const [preview, setPreview] = useState<RewashPreviewResponse | null>(null);
  const [selectedIds, setSelectedIds] = useState<Set<number>>(new Set());
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [executing, setExecuting] = useState(false);
  const [execResult, setExecResult] = useState<RewashExecuteResponse | null>(null);

  useEffect(() => {
    void api
      .getConfig()
      .then((cfg) => {
        setConfig(cfg);
        setDirRef((prev) => prev || cfg.cn_library || cfg.jav_library || '');
      })
      .catch(() => {});
  }, []);

  const actionableItems = useMemo<RewashPreviewItem[]>(
    () =>
      (preview?.items ?? []).filter(
        (it) => !it.conflict && it.old_dir !== it.new_dir,
      ),
    [preview],
  );

  const selectedItems = useMemo(
    () => actionableItems.filter((it) => selectedIds.has(it.history_id)),
    [actionableItems, selectedIds],
  );

  const handlePreview = async () => {
    setPreviewing(true);
    setExecResult(null);
    try {
      const res = await api.previewRewash(dirRef.trim() || undefined);
      setPreview(res);
      const defaultIds = (res.items ?? [])
        .filter((it) => !it.conflict && it.old_dir !== it.new_dir)
        .map((it) => it.history_id);
      setSelectedIds(new Set(defaultIds));
      toast.success(
        '干跑预览完成',
        `扫描 ${res.total} 项，将重命名 ${res.will_rename} 项，冲突跳过 ${res.conflicts} 项`,
      );
    } catch (err) {
      toast.error('存量回洗预览失败', err instanceof Error ? err.message : undefined);
    } finally {
      setPreviewing(false);
    }
  };

  const handleExecute = async () => {
    if (selectedItems.length === 0) return;
    setExecuting(true);
    try {
      const res = await api.executeRewash({
        dir_ref: preview?.dir_ref || dirRef.trim() || undefined,
        items: selectedItems.map((it) => ({
          history_id: it.history_id,
          dir_id: it.dir_id,
          old_dir: it.old_dir,
          new_dir: it.new_dir,
        })),
      });
      setExecResult(res);
      setConfirmOpen(false);
      if (res.errors?.length > 0) {
        toast.warning(
          `回洗部分完成：重命名 ${res.renamed}，跳过 ${res.skipped}`,
          res.errors.slice(0, 2).join('；'),
        );
      } else {
        toast.success('存量库回洗完成', `成功重命名 ${res.renamed} 项`);
      }
      await handlePreview();
    } catch (err) {
      toast.error('执行存量回洗失败', err instanceof Error ? err.message : undefined);
    } finally {
      setExecuting(false);
    }
  };

  const toggleItem = (id: number) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const allSelected =
    actionableItems.length > 0 &&
    actionableItems.every((it) => selectedIds.has(it.history_id));

  return (
    <div className="stack" data-testid="gov-rewash-page">
      <div className="kk-bar">
        <span className="t-meta">按当前最新词表与别名映射重新清洗已入库目录</span>
        <Button
          variant="primary"
          disabled={selectedItems.length === 0 || executing}
          onClick={() => setConfirmOpen(true)}
        >
          <Play size={14} aria-hidden="true" />
          执行已确认项 ({selectedItems.length})
        </Button>
      </div>

      <Panel title="目标媒体库与干跑预览">
        <div style={{ display: 'flex', gap: '0.5rem', flexWrap: 'wrap', alignItems: 'center' }}>
          <input
            type="text"
            className="input mono"
            style={{ flex: 1, minWidth: '16rem' }}
            value={dirRef}
            onChange={(e) => setDirRef(e.target.value)}
            placeholder="留空默认扫描国产媒体库，或填写目录路径 / ID"
            aria-label="回洗目标目录"
          />
          {config?.cn_library ? (
            <Button size="sm" onClick={() => setDirRef(config.cn_library)}>
              国产库
            </Button>
          ) : null}
          {config?.jav_library ? (
            <Button size="sm" onClick={() => setDirRef(config.jav_library)}>
              日区库
            </Button>
          ) : null}
          {config ? (
            <Button size="sm" onClick={() => setPickerOpen(true)}>
              <FolderOpen size={14} aria-hidden="true" />
              选择目录
            </Button>
          ) : null}
          <Button
            variant="primary"
            loading={previewing}
            onClick={() => void handlePreview()}
          >
            <Sparkles size={14} aria-hidden="true" />
            生成干跑预览
          </Button>
        </div>

        {execResult ? (
          <div className={`notice-bar ${execResult.errors?.length ? '' : 'is-ok'}`}>
            <span>
              上次执行结果：成功重命名 {execResult.renamed} 项 · 跳过 {execResult.skipped} 项
              {execResult.errors?.length ? ` · 失败 ${execResult.errors.length} 项` : ''}
            </span>
          </div>
        ) : null}

        {preview ? (
          <>
            <div style={{ display: 'flex', gap: '0.5rem', flexWrap: 'wrap', alignItems: 'center' }}>
              <span className="badge mono">{preview.dir_ref || '默认库'}</span>
              <span className="badge">扫描 {preview.total} 项</span>
              <span className="badge b-accent">将重命名 {preview.will_rename} 项</span>
              {preview.conflicts > 0 ? (
                <span className="badge b-warn">冲突跳过 {preview.conflicts} 项</span>
              ) : null}
            </div>

            {preview.items.length === 0 ? (
              <EmptyState
                compact
                icon={<CheckCircle2 size={20} />}
                title="目录命名均已符合最新规则"
                description="没有需要回洗重命名的存量目录。"
              />
            ) : (
              <div style={{ overflowX: 'auto' }}>
                <table className="tbl">
                  <thead>
                    <tr>
                      <th style={{ width: '2.5rem' }}>
                        <input
                          type="checkbox"
                          checked={allSelected}
                          disabled={actionableItems.length === 0}
                          onChange={() =>
                            setSelectedIds(
                              allSelected
                                ? new Set()
                                : new Set(actionableItems.map((it) => it.history_id)),
                            )
                          }
                          aria-label="全选可重命名项"
                        />
                      </th>
                      <th>原目录 / 主视频</th>
                      <th>新清洗目录 / 主视频</th>
                      <th>状态与说明</th>
                    </tr>
                  </thead>
                  <tbody>
                    {preview.items.map((item) => {
                      const actionable = !item.conflict && item.old_dir !== item.new_dir;
                      return (
                        <tr key={`${item.history_id}-${item.dir_id}`}>
                          <td>
                            <input
                              type="checkbox"
                              checked={selectedIds.has(item.history_id)}
                              disabled={!actionable}
                              onChange={() => toggleItem(item.history_id)}
                              aria-label={`选择 ${item.old_dir}`}
                            />
                          </td>
                          <td>
                            <div className="mono t-meta" style={{ wordBreak: 'break-all' }}>
                              {item.old_dir}
                            </div>
                            {item.old_video ? (
                              <div className="t-meta mono">{item.old_video}</div>
                            ) : null}
                          </td>
                          <td>
                            <div
                              className="mono t-item"
                              style={{
                                wordBreak: 'break-all',
                                color: item.conflict
                                  ? 'var(--warn)'
                                  : actionable
                                    ? 'var(--accent)'
                                    : 'var(--ink)',
                              }}
                            >
                              {item.new_dir}
                            </div>
                            {item.new_video ? (
                              <div className="t-meta mono">{item.new_video}</div>
                            ) : null}
                          </td>
                          <td>
                            {item.conflict ? (
                              <div style={{ display: 'flex', flexDirection: 'column', gap: '0.25rem' }}>
                                <span className="badge b-warn">冲突跳过</span>
                                {item.reason ? <span className="t-meta">{item.reason}</span> : null}
                              </div>
                            ) : actionable ? (
                              <span className="badge b-accent">将重命名</span>
                            ) : (
                              <span className="badge">无变化</span>
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </>
        ) : (
          <EmptyState
            compact
            icon={<Sparkles size={20} />}
            title="点击「生成干跑预览」开始对比"
            description="仅做只读模拟计算，自动高亮目标重名冲突并跳过，确认无误后再真正执行云端重命名与 STRM 同步。"
          />
        )}
      </Panel>

      {config ? (
        <DirPickerDialog
          open={pickerOpen}
          title="选择回洗目录"
          initialRef={dirRef}
          backend={config.backend}
          onClose={() => setPickerOpen(false)}
          onSelect={(ref) => setDirRef(ref)}
        />
      ) : null}

      <ConfirmDialog
        open={confirmOpen}
        title="确认执行存量库回洗"
        tone="warning"
        confirmLabel={`确认重命名 (${selectedItems.length})`}
        busyLabel="正在执行回洗…"
        busy={executing}
        description={`将对选中的 ${selectedItems.length} 个存量目录执行云端重命名（走限速器），并同步更新历史记录与本地 STRM 目录。冲突条目已自动排除。`}
        onCancel={() => {
          if (!executing) setConfirmOpen(false);
        }}
        onConfirm={() => void handleExecute()}
      />
    </div>
  );
}

/* ==================== 3. 死链巡检 ==================== */

function DeadlinksView({
  onCountChange,
}: {
  onCountChange?: (count: number) => void;
}) {
  const toast = useToast();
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
      onCountChange?.(items.length);
    } catch (err) {
      toast.error('加载死链列表失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [onCountChange, toast]);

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
      toast.error('死链巡检失败', err instanceof Error ? err.message : undefined);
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
      toast.error('清理失败', err instanceof Error ? err.message : undefined);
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
        <div className="kv" style={{ gap: '0.5rem' }}>
          <div style={{ display: 'flex', justifyContent: 'space-between', flexWrap: 'wrap', gap: '0.5rem' }}>
            <span className="t-item tnum">
              游标巡检进度：{checkedCount} / {totalIngested} 条（{pct}%）
            </span>
            <span className="badge">按 last_checked_at 升序轮转 · 限速保护</span>
          </div>
          <div className="progress" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100}>
            <i style={{ width: `${Math.max(pct, totalIngested > 0 ? 2 : 0)}%` }} />
          </div>
        </div>

        {scanResult ? (
          <div className={`notice-bar ${scanResult.stopped_early ? '' : 'is-info'}`}>
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: '0.375rem' }}>
              {scanResult.stopped_early ? <AlertTriangle size={14} aria-hidden="true" /> : null}
              最近巡检：已核验 {scanResult.checked} 条 · 发现失效 {scanResult.missing} 条
              {scanResult.message ? ` · ${scanResult.message}` : ''}
            </span>
          </div>
        ) : null}

        {loading ? (
          <Skeleton style={{ height: '8rem' }} />
        ) : items.length === 0 ? (
          <EmptyState
            compact
            icon={<Link2Off size={20} />}
            title="当前没有失效死链记录"
            description="已核验的入库记录在云端均有效。可在「系统设置 → 风控与退避」中开启每周定时游标巡检。"
          />
        ) : (
          <div style={{ overflowX: 'auto' }}>
            <table className="tbl">
              <thead>
                <tr>
                  <th>资源</th>
                  <th>类型</th>
                  <th>云端目标路径</th>
                  <th>核验时间</th>
                  <th style={{ textAlign: 'right' }}>操作</th>
                </tr>
              </thead>
              <tbody>
                {items.map((item) => (
                  <tr key={item.id}>
                    <td>
                      <div style={{ display: 'flex', gap: '0.375rem', alignItems: 'center', flexWrap: 'wrap' }}>
                        {item.jav_number ? <span className="badge mono">{item.jav_number}</span> : null}
                        <span className="t-item">{item.jav_title || item.original_name}</span>
                      </div>
                    </td>
                    <td>
                      <span className={`badge ${item.media_type === 'jav' ? 'b-jav' : 'b-cn'}`}>
                        {item.media_type === 'jav' ? '日区' : '国产'}
                      </span>
                    </td>
                    <td className="mono t-meta" style={{ wordBreak: 'break-all' }}>
                      {item.target_dir || '—'}
                    </td>
                    <td className="mono t-meta tnum" style={{ whiteSpace: 'nowrap' }}>
                      {formatTimestamp(item.last_checked_at)}
                    </td>
                    <td style={{ textAlign: 'right' }}>
                      <Button
                        size="sm"
                        className="btn-danger"
                        onClick={() => setCleanTarget(item)}
                      >
                        清理记录
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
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

/* ==================== 4. Emby 入库验收 ==================== */

function EmbyVerifyView({
  onNavigate,
  onCountChange,
}: {
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onCountChange?: (count: number) => void;
}) {
  const toast = useToast();
  const [statusData, setStatusData] = useState<EmbyStatusResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [verifying, setVerifying] = useState<'verify' | 'refresh' | number | null>(null);

  const loadStatus = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.getEmbyStatus();
      const items = Array.isArray(res.items) ? res.items : [];
      setStatusData({ ...res, items });
      onCountChange?.((res.pending ?? 0) + (res.missing ?? 0));
    } catch (err) {
      toast.error('获取 Emby 验收状态失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [onCountChange, toast]);

  useEffect(() => {
    void loadStatus();
  }, [loadStatus]);

  const handleVerify = async (opts: { historyIds?: number[]; refresh: boolean }) => {
    const key = opts.historyIds?.[0] ?? (opts.refresh ? 'refresh' : 'verify');
    setVerifying(key);
    try {
      const res = await api.verifyEmby({
        history_ids: opts.historyIds,
        refresh: opts.refresh,
      });
      toast.success(
        opts.refresh ? '已触发定点刷新并复核' : 'Emby 可见性复核完成',
        `核验 ${res.checked} 条：已同步 ${res.synced} · 未匹配 ${res.missing}`,
      );
      await loadStatus();
    } catch (err) {
      toast.error('Emby 验收失败', err instanceof Error ? err.message : undefined);
    } finally {
      setVerifying(null);
    }
  };

  if (loading) {
    return (
      <div className="stack">
        <Skeleton style={{ height: '6.5rem', borderRadius: 'var(--r-panel)' }} />
        <Skeleton style={{ height: '14rem', borderRadius: 'var(--r-panel)' }} />
      </div>
    );
  }

  if (!statusData || !statusData.configured) {
    return (
      <div className="stack" data-testid="gov-emby-page">
        <Panel>
          <EmptyState
            icon={<Tv size={20} />}
            title="尚未配置 Emby 联动"
            description="在「设置 → Emby 联动」填写 Emby 服务地址、API Key 与路径前缀映射后，即可在此定点刷新并验收影片可见性。"
            actions={
              onNavigate ? (
                <Button size="sm" variant="primary" onClick={() => onNavigate('settings', 'emby')}>
                  <SettingsIcon size={14} aria-hidden="true" />
                  前往配置 Emby 联动
                </Button>
              ) : undefined
            }
          />
        </Panel>
      </div>
    );
  }

  return (
    <div className="stack" data-testid="gov-emby-page">
      <div className="kk-bar">
        <span className="t-meta tnum">{statusData.items.length} 条记录</span>
        <div className="kk-bar-group">
          <Button
            loading={verifying === 'verify'}
            disabled={verifying !== null}
            onClick={() => void handleVerify({ refresh: false })}
          >
            <RefreshCw size={14} aria-hidden="true" />
            立即复核可见性
          </Button>
          <Button
            variant="primary"
            loading={verifying === 'refresh'}
            disabled={verifying !== null}
            onClick={() => void handleVerify({ refresh: true })}
          >
            <Tv size={14} aria-hidden="true" />
            复核并定点刷新
          </Button>
        </div>
      </div>

      <Panel flush>
        <KpiStrip
          items={[
            {
              key: 'synced',
              label: 'Emby 已同步',
              value: <span style={{ color: 'var(--ok)' }}>{statusData.synced}</span>,
              foot: <span className="t-meta">已在媒体库检索可见</span>,
            },
            {
              key: 'pending',
              label: '等待同步',
              value: <span style={{ color: 'var(--warn)' }}>{statusData.pending}</span>,
              foot: <span className="t-meta">等待 STRM 生成或延迟验收</span>,
            },
            {
              key: 'missing',
              label: '尚未匹配',
              value: <span style={{ color: 'var(--danger)' }}>{statusData.missing}</span>,
              foot: <span className="t-meta">可尝试定点刷新目录</span>,
            },
          ]}
        />
      </Panel>

      <Panel title="待验收与异常条目" flush>
        {statusData.items.length === 0 ? (
          <div className="panel-body">
            <EmptyState
              compact
              icon={<CheckCircle2 size={20} />}
              title="所有近期入库资源均已在 Emby 可见"
              description="暂无未匹配或待同步条目。"
            />
          </div>
        ) : (
          <div style={{ overflowX: 'auto' }}>
            <table className="tbl">
              <thead>
                <tr>
                  <th>入库条目</th>
                  <th>云端目标路径</th>
                  <th>同步状态</th>
                  <th>最近核验</th>
                  <th style={{ textAlign: 'right' }}>操作</th>
                </tr>
              </thead>
              <tbody>
                {statusData.items.map((item) => {
                  const st = item.emby_status || 'pending';
                  return (
                    <tr key={item.id}>
                      <td>
                        <div style={{ display: 'flex', gap: '0.375rem', alignItems: 'center', flexWrap: 'wrap' }}>
                          {item.jav_number ? <span className="badge mono">{item.jav_number}</span> : null}
                          <span className="t-item">{item.jav_title || item.original_name}</span>
                        </div>
                      </td>
                      <td className="mono t-meta" style={{ wordBreak: 'break-all' }}>
                        {item.target_dir || '—'}
                      </td>
                      <td>
                        {st === 'synced' ? (
                          <Badge variant="ok">已同步</Badge>
                        ) : st === 'missing' ? (
                          <Badge variant="danger">未匹配</Badge>
                        ) : (
                          <Badge variant="warn">待同步</Badge>
                        )}
                      </td>
                      <td className="mono t-meta tnum" style={{ whiteSpace: 'nowrap' }}>
                        {formatShortTime(item.last_checked_at || item.ts)}
                      </td>
                      <td style={{ textAlign: 'right' }}>
                        <Button
                          size="sm"
                          loading={verifying === item.id}
                          disabled={verifying !== null}
                          onClick={() =>
                            void handleVerify({ historyIds: [item.id], refresh: true })
                          }
                        >
                          定点刷新
                        </Button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </Panel>
    </div>
  );
}

export function GovernancePage({
  activeTab,
  subRoute,
  onTabChange,
  counts,
  onNavigate,
  onCountsChange,
}: GovernancePageProps) {
  const [localTab, setLocalTab] = useState<GovernanceTabId>(
    activeTab ?? subRoute ?? 'duplicates',
  );
  const currentTab: GovernanceTabId = activeTab ?? subRoute ?? localTab;

  useEffect(() => {
    if (activeTab) setLocalTab(activeTab);
    else if (subRoute) setLocalTab(subRoute);
  }, [activeTab, subRoute]);

  const handleTabChange = (next: GovernanceTabId) => {
    setLocalTab(next);
    if (onTabChange) onTabChange(next);
    else onNavigate?.('governance', next);
  };

  return (
    <div className="stack" data-testid="governance-page">
      <PageHeader
        title="治理"
        meta="指纹查重、存量回洗、死链巡检与 Emby 入库验收"
      />
      <SectionTabs<GovernanceTabId>
        id="governance"
        label="媒体库治理标签"
        active={currentTab}
        onChange={handleTabChange}
        tabs={[
          { id: 'duplicates', label: '重复检测', badge: counts?.dupCount },
          { id: 'rewash', label: '存量库回洗' },
          { id: 'deadlinks', label: '死链巡检', badge: counts?.deadlinkCount },
          { id: 'emby', label: 'Emby 入库验收', badge: counts?.embyPendingCount },
        ]}
      />
      {currentTab === 'duplicates' ? (
        <DuplicatesView
          onCountChange={(dupCount) => onCountsChange?.({ dupCount })}
        />
      ) : null}
      {currentTab === 'rewash' ? <RewashView /> : null}
      {currentTab === 'deadlinks' ? (
        <DeadlinksView
          onCountChange={(deadlinkCount) => onCountsChange?.({ deadlinkCount })}
        />
      ) : null}
      {currentTab === 'emby' ? (
        <EmbyVerifyView
          onNavigate={onNavigate}
          onCountChange={(embyPendingCount) =>
            onCountsChange?.({ embyPendingCount })
          }
        />
      ) : null}
    </div>
  );
}

export default GovernancePage;
