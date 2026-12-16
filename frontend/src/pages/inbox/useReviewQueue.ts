import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useToast } from '../../components/Toast';
import { api } from '../../lib/api';
import { normalizeReviewItem } from '../../lib/format';
import type { ReviewItem } from '../../types/api';
import type { QueueStatusFilter, TypeFilter } from './types';

export function useReviewQueue(
  publishPendingCount: (count: number) => void,
  syncReviewsAndCount: () => Promise<void>,
  typeFilter: TypeFilter = 'all',
) {
  const toast = useToast();
  const [queueItems, setQueueItems] = useState<ReviewItem[]>([]);
  const [queueStatus, setQueueStatus] = useState<QueueStatusFilter>('pending');
  const [queueQuery, setQueueQuery] = useState('');
  const [queueLoading, setQueueLoading] = useState(false);
  const [queueScanning, setQueueScanning] = useState(false);
  const [selectedReviewIds, setSelectedReviewIds] = useState<Set<number>>(new Set());
  const [queueExpanded, setQueueExpanded] = useState<Record<number, boolean>>({});
  const [reviewBusyMap, setReviewBusyMap] = useState<Record<number, string>>({});
  const [queueBatchBusy, setQueueBatchBusy] = useState<'dry' | 'live' | null>(null);
  const queueSelectAllRef = useRef<HTMLInputElement | null>(null);
  const loadSeqRef = useRef(0);
  const scanningRef = useRef(false);

  const setReviewBusy = useCallback((id: number, action?: string) => {
    setReviewBusyMap((prev) => {
      const next = { ...prev };
      if (action) next[id] = action;
      else delete next[id];
      return next;
    });
  }, []);

  const updateQueueItem = useCallback((updated: ReviewItem) => {
    setQueueItems((prev) => prev.map((it) => (it.id === updated.id ? updated : it)));
  }, []);

  const loadQueue = useCallback(
    async (targetStatus = queueStatus) => {
      const seq = ++loadSeqRef.current;
      setQueueLoading(true);
      try {
        const res = await api.listReview(targetStatus);
        if (seq !== loadSeqRef.current) return;
        const list = Array.isArray(res.items) ? res.items : [];
        setQueueItems(list);
        setSelectedReviewIds(new Set());
        if (targetStatus === 'pending') publishPendingCount(list.length);
        else void syncReviewsAndCount();
      } catch (err) {
        if (seq !== loadSeqRef.current) return;
        toast.error('加载待确认队列失败', err instanceof Error ? err.message : undefined);
      } finally {
        if (seq === loadSeqRef.current) {
          setQueueLoading(false);
        }
      }
    },
    [queueStatus, publishPendingCount, syncReviewsAndCount, toast],
  );

  const handleScanAllReview = async () => {
    if (scanningRef.current || queueLoading) return;
    scanningRef.current = true;
    const seq = ++loadSeqRef.current;
    setQueueScanning(true);
    try {
      const res = await api.scanReview();
      if (seq !== loadSeqRef.current) return;
      setQueueStatus('pending');
      const list = Array.isArray(res.items) ? res.items : [];
      setQueueItems(list);
      publishPendingCount(list.length);
      setSelectedReviewIds(new Set());
      toast.success('扫描完成', `新增或更新 ${res.scanned ?? list.length} 项`);
    } catch (err) {
      if (seq !== loadSeqRef.current) return;
      toast.error('扫描失败', err instanceof Error ? err.message : undefined);
    } finally {
      scanningRef.current = false;
      setQueueScanning(false);
    }
  };

  const handleApproveReviewOne = async (item: ReviewItem, dryRun: boolean) => {
    setReviewBusy(item.id, dryRun ? 'dry' : 'live');
    try {
      const res = await api.approveReview(item.id, dryRun, item.plan_id);
      toast.success(
        dryRun ? '模拟整理完成' : '已确认入库',
        res.record?.target_dir || item.preview_target_dir || item.source_name,
      );
      if (!dryRun) {
        setQueueItems((prev) => prev.filter((it) => it.id !== item.id));
        setSelectedReviewIds((prev) => {
          const next = new Set(prev);
          next.delete(item.id);
          return next;
        });
        await syncReviewsAndCount();
      }
    } catch (err) {
      toast.error('入库失败', err instanceof Error ? err.message : undefined);
    } finally {
      setReviewBusy(item.id);
    }
  };

  const handleDismissReviewOne = async (item: ReviewItem) => {
    setReviewBusy(item.id, 'dismiss');
    try {
      await api.dismissReview(item.id);
      toast.info('已忽略该项目', item.source_name);
      if (queueStatus === 'pending') setQueueItems((prev) => prev.filter((it) => it.id !== item.id));
      else await loadQueue(queueStatus);
      setSelectedReviewIds((prev) => {
        const next = new Set(prev);
        next.delete(item.id);
        return next;
      });
      await syncReviewsAndCount();
    } catch (err) {
      toast.error('忽略失败', err instanceof Error ? err.message : undefined);
    } finally {
      setReviewBusy(item.id);
    }
  };

  const handleRestoreReviewOne = async (item: ReviewItem) => {
    setReviewBusy(item.id, 'restore');
    try {
      await api.restoreReview(item.id);
      toast.success('已恢复待确认状态', item.source_name);
      await loadQueue(queueStatus);
      await syncReviewsAndCount();
    } catch (err) {
      toast.error('恢复失败', err instanceof Error ? err.message : undefined);
    } finally {
      setReviewBusy(item.id);
    }
  };

  const planVersions = () => Object.fromEntries(queueItems.map((item) => [item.id, item.plan_id]));

  const handleBatchApproveReview = async (ids: number[], dryRun: boolean, versions = planVersions()) => {
    if (ids.length === 0) return;
    setQueueBatchBusy(dryRun ? 'dry' : 'live');
    try {
      const res = await api.approveReviewBatch(ids, dryRun, versions);
      if (res.failed > 0) {
        toast.warning(
          `批量处理完成：成功 ${res.approved}，失败 ${res.failed}`,
          res.errors?.slice(0, 3).join('；'),
        );
      } else {
        toast.success(dryRun ? `已完成 ${res.approved} 条模拟整理` : `已入库 ${res.approved} 条`);
      }
      await loadQueue(queueStatus);
      await syncReviewsAndCount();
    } catch (err) {
      toast.error('批量入库失败', err instanceof Error ? err.message : undefined);
    } finally {
      setQueueBatchBusy(null);
    }
  };

  const filteredQueueItems = useMemo(() => {
    const q = queueQuery.trim().toLowerCase();
    return queueItems.filter((it) => {
      const norm = normalizeReviewItem(it);
      if (typeFilter === 'unclassified') {
        if (norm.effectiveType !== '') return false;
      } else if (typeFilter !== 'all' && norm.effectiveType !== typeFilter) {
        return false;
      }
      if (!q) return true;
      return (
        it.source_name.toLowerCase().includes(q) ||
        it.source_dir.toLowerCase().includes(q) ||
        norm.effectiveNumber.toLowerCase().includes(q) ||
        (norm.movie?.title ?? '').toLowerCase().includes(q) ||
        (it.preview_target_dir ?? '').toLowerCase().includes(q)
      );
    });
  }, [queueItems, queueQuery, typeFilter]);

  const selectableQueueIds = useMemo(
    () => filteredQueueItems.filter((it) => it.status === 'pending').map((it) => it.id),
    [filteredQueueItems],
  );

  useEffect(() => {
    setSelectedReviewIds((prev) => {
      if (prev.size === 0) return prev;
      const allowed = new Set(selectableQueueIds);
      let changed = false;
      const next = new Set<number>();
      for (const id of prev) {
        if (allowed.has(id)) next.add(id);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, [selectableQueueIds]);

  const visibleSelectedReviewIds = useMemo(() => {
    const allowed = new Set(selectableQueueIds);
    return Array.from(selectedReviewIds).filter((id) => allowed.has(id));
  }, [selectableQueueIds, selectedReviewIds]);

  const allQueueSelected =
    selectableQueueIds.length > 0 && selectableQueueIds.every((id) => selectedReviewIds.has(id));
  const someQueueSelected =
    selectableQueueIds.some((id) => selectedReviewIds.has(id)) && !allQueueSelected;

  useEffect(() => {
    if (queueSelectAllRef.current) queueSelectAllRef.current.indeterminate = someQueueSelected;
  }, [someQueueSelected]);

  const toggleQueueSelectAll = () => {
    setSelectedReviewIds((prev) => {
      const next = new Set(prev);
      for (const id of selectableQueueIds) {
        if (allQueueSelected) next.delete(id);
        else next.add(id);
      }
      return next;
    });
  };

  const toggleQueueSelect = (id: number) => {
    setSelectedReviewIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const setQueueItemExpanded = (id: number, open: boolean) => {
    setQueueExpanded((prev) => ({ ...prev, [id]: open }));
  };

  return {
    queueItems, queueStatus, setQueueStatus, queueQuery, setQueueQuery,
    queueLoading, queueScanning, selectedReviewIds, setSelectedReviewIds,
    queueExpanded, reviewBusyMap, queueBatchBusy,
    queueBusyGlobal: queueBatchBusy !== null || Object.keys(reviewBusyMap).length > 0, queueSelectAllRef,
    filteredQueueItems, selectableQueueIds, visibleSelectedReviewIds, allQueueSelected,
    setReviewBusy, updateQueueItem, loadQueue, handleScanAllReview,
    handleApproveReviewOne, handleDismissReviewOne, handleRestoreReviewOne,
    handleBatchApproveReview, planVersions, toggleQueueSelectAll, toggleQueueSelect, setQueueItemExpanded,
  };
}
