import { useCallback, useEffect, useRef, useState } from 'react';
import { Copy, ScanSearch, Trash2 } from 'lucide-react';
import { OpticVeil } from '../../components/OpticVeil';
import { useToast } from '../../components/Toast';
import {
  Button,
  Cluster,
  ConfirmDialog,
  EmptyState,
  InlineRow,
  Panel,
  Segmented,
  Skeleton,
} from '../../components/ui';
import { api, buildCnCoverUrl, buildScraperImageUrl } from '../../lib/api';
import { formatBytes, formatShortTime } from '../../lib/format';
import { useCategories } from '../../lib/categories';
import type { DuplicateGroup } from '../../types/api';
import { TypeBadge } from '../inbox/shared';
import { getErrorMessage } from './shared';

type DupStatusFilter = 'pending' | 'resolved' | 'all';

export interface DuplicatesTabProps {
  onCountChange?: (count: number) => void;
}

export function DuplicatesTab({ onCountChange }: DuplicatesTabProps) {
  const toast = useToast();
  const { getMeta } = useCategories();
  const onCountChangeRef = useRef(onCountChange);
  onCountChangeRef.current = onCountChange;
  const reqSeqRef = useRef(0);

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
      const seq = ++reqSeqRef.current;
      setLoading(true);
      try {
        const res = await api.listDuplicates(st);
        if (seq !== reqSeqRef.current) return;
        const list = Array.isArray(res.items) ? res.items : [];
        setGroups(list);
        if (st === 'pending') {
          onCountChangeRef.current?.(list.length);
        } else if (st === 'all') {
          onCountChangeRef.current?.(list.filter((g) => g.status === 'pending').length);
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
        if (seq !== reqSeqRef.current) return;
        toast.error('加载重复组失败', getErrorMessage(err));
      } finally {
        if (seq === reqSeqRef.current) {
          setLoading(false);
        }
      }
    },
    [statusFilter, toast],
  );

  useEffect(() => {
    void loadGroups(statusFilter);
  }, [loadGroups, statusFilter]);

  const handleScan = async () => {
    setScanning(true);
    try {
      const res = await api.scanDuplicates();
      toast.success('本地查重完成', `发现 ${res.groups ?? 0} 组重复`);
      setStatusFilter('pending');
      await loadGroups('pending');
    } catch (err) {
      toast.error('扫描重复失败', getErrorMessage(err));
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
      toast.error('处理失败', getErrorMessage(err));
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
        toast.success('已处理重复文件', `已保留 ${keepIds.length} 份，清理 ${res.deleted} 份`);
      }
      setConfirmGroup(null);
      await loadGroups(statusFilter);
    } catch (err) {
      toast.error('删除重复文件失败', getErrorMessage(err));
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
            className="prism-seg-glass"
            value={statusFilter}
            onChange={setStatusFilter}
            options={[
              { value: 'pending', label: '待处理' },
              { value: 'resolved', label: '已处理' },
              { value: 'all', label: '全部' },
            ]}
          />
          <Button variant="primary" loading={scanning} onClick={() => void handleScan()}>
            <ScanSearch size={14} aria-hidden="true" />
            本地查重
          </Button>
        </div>
      </div>

      {loading ? (
        <Panel className="crystal-lens">
          <Skeleton size="lg" />
          <Skeleton size="lg" />
        </Panel>
      ) : groups.length === 0 ? (
        <Panel className="crystal-lens">
          <EmptyState
            icon={<Copy size={20} />}
            title={statusFilter === 'pending' ? '暂无待处理的重复文件' : '暂无重复文件'}
          />
        </Panel>
      ) : (
        groups.map((group) => {
          const isPending = group.status === 'pending';
          const keptSet = new Set(keepMap[group.id] ?? []);
          const deleteCount = group.records.filter((r) => !keptSet.has(r.id)).length;
          const isBusy = busyGroupId === group.id;
          const catMeta = getMeta(group.media_type);
          return (
            <Panel
              key={group.id}
              className="crystal-lens"
              title={
                <span className="u-inline-flex u-items-center u-gap-2 u-wrap">
                  <TypeBadge type={group.media_type} labelOverride={catMeta.name} />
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
                      删除未选文件 ({deleteCount})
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
                  const thumbUrl = rec.cover_file
                    ? buildCnCoverUrl(rec.id)
                    : rec.jav_cover_url
                      ? buildScraperImageUrl({ url: rec.jav_cover_url })
                      : null;
                  return (
                    <label
                      key={rec.id}
                      className={`kv u-gap-2${isPending ? (isKept ? ' is-picked prism-wash-new u-pointer' : ' prism-wash-old u-pointer') : ''}`}
                    >
                      <div className="u-flex u-items-start u-gap-3">
                        {thumbUrl ? (
                          <OpticVeil mini className="prism-thumb-wrap">
                            <img
                              src={thumbUrl}
                              alt={rec.jav_title || rec.original_name}
                              loading="lazy"
                              onError={(e) => {
                                const box = e.currentTarget.closest('.prism-thumb-wrap') as HTMLElement | null;
                                if (box) box.style.display = 'none';
                              }}
                            />
                          </OpticVeil>
                        ) : null}
                        <div className="u-flex-1 u-min-w-0 u-grid u-gap-2">
                          <InlineRow justify="between" gap="2">
                            <span className="u-inline-flex u-items-center u-gap-2">
                              {isPending ? (
                                <input
                                  type="checkbox"
                                  checked={isKept}
                                  disabled={isBusy}
                                  onChange={() => toggleKeepRecord(group.id, rec.id)}
                                  aria-label={`保留记录 #${rec.id}`}
                                />
                              ) : null}
                              {isPending ? (
                                isKept ? (
                                  <span className={`badge ${isRec ? 'b-ok' : 'b-accent'}`}>
                                    {isRec ? '推荐保留' : '已选保留'}
                                  </span>
                                ) : (
                                  <span className="badge b-danger">
                                    {isRec ? '待删除（原推荐）' : '待删除'}
                                  </span>
                                )
                              ) : isRec ? (
                                <span className="badge b-ok">推荐保留</span>
                              ) : (
                                <span className="badge">#{rec.id}</span>
                              )}
                            </span>
                            <span className="t-meta mono tnum">#{rec.id}</span>
                          </InlineRow>

                          <div className="t-item u-break-word">
                            {rec.jav_title || rec.original_name}
                          </div>

                          <Cluster gap="1">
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
                          </Cluster>

                          <div className="t-meta mono u-break-all">
                            {rec.target_dir || rec.source_path || '—'}
                          </div>
                        </div>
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
        title="删除未选中的文件？"
        tone="danger"
        confirmLabel="确认删除其余重复项"
        busyLabel="正在清理重复文件…"
        busy={busyGroupId !== null}
        description={
          confirmGroup
            ? `保留选中的 ${confirmGroup.keepIds.length} 份，从云盘删除其余 ${confirmGroup.deleteCount} 份。`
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
