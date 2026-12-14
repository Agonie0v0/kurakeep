import { useCallback, useEffect, useRef, useState } from 'react';
import { Check, Sparkles, X } from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Button,
  EmptyState,
  InlineRow,
  Panel,
  Segmented,
  Skeleton,
} from '../../components/ui';
import { api } from '../../lib/api';
import { formatShortTime } from '../../lib/format';
import type { LearnCandidate } from '../../types/api';

const TARGET_LIST_LABEL: Record<string, string> = {
  ad_words: '广告引流词',
  bracket_hints: '括号丢弃词',
  tech_tokens: '技术规格词',
};

const MIN_HITS_OPTIONS = [
  { value: 1, label: '全部频次' },
  { value: 2, label: '命中 ≥ 2 次' },
  { value: 3, label: '命中 ≥ 3 次' },
  { value: 5, label: '命中 ≥ 5 次' },
] as const;

type LearnStatusFilter = 'pending' | 'accepted' | 'rejected';

export interface LearnTabProps {
  onCountChange?: (count: number) => void;
}

export function LearnTab({ onCountChange }: LearnTabProps) {
  const toast = useToast();
  const onCountChangeRef = useRef(onCountChange);
  onCountChangeRef.current = onCountChange;
  const reqSeqRef = useRef(0);

  const [status, setStatus] = useState<LearnStatusFilter>('pending');
  const [minHits, setMinHits] = useState<number>(1);
  const [items, setItems] = useState<LearnCandidate[]>([]);
  const [loading, setLoading] = useState(true);
  const [busyId, setBusyId] = useState<number | null>(null);

  const loadCandidates = useCallback(
    async (st: LearnStatusFilter = status, hits: number = minHits) => {
      const seq = ++reqSeqRef.current;
      setLoading(true);
      try {
        const res = await api.listLearnCandidates(st, hits > 1 ? hits : undefined);
        if (seq !== reqSeqRef.current) return;
        const list = Array.isArray(res.items) ? res.items : [];
        setItems(list);
        if (st === 'pending') {
          if (hits <= 1) {
            onCountChangeRef.current?.(list.length);
          } else {
            void api
              .listLearnCandidates('pending')
              .then((allRes) => {
                if (seq === reqSeqRef.current && Array.isArray(allRes.items)) {
                  onCountChangeRef.current?.(allRes.items.length);
                }
              })
              .catch(() => {});
          }
        }
      } catch (err) {
        if (seq !== reqSeqRef.current) return;
        toast.error('加载学习建议失败', err instanceof Error ? err.message : undefined);
      } finally {
        if (seq === reqSeqRef.current) {
          setLoading(false);
        }
      }
    },
    [minHits, status, toast],
  );

  useEffect(() => {
    void loadCandidates(status, minHits);
  }, [loadCandidates, minHits, status]);

  const handleAction = async (item: LearnCandidate, action: 'accept' | 'reject') => {
    setBusyId(item.id);
    try {
      if (action === 'accept') {
        await api.acceptLearnCandidate(item.id);
        toast.success(
          '已采纳并写入词表',
          `${item.token} → ${TARGET_LIST_LABEL[item.target_list] ?? item.target_list}`,
        );
      } else {
        await api.rejectLearnCandidate(item.id);
        toast.info('已忽略该候选词', item.token);
      }
      await loadCandidates(status, minHits);
    } catch (err) {
      toast.error('操作失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyId(null);
    }
  };

  const filterControls = (
    <InlineRow gap="2" wrap>
      <select
        className="input is-sm u-ctl-sm"
        aria-label="最低命中次数筛选"
        value={minHits}
        onChange={(e) => setMinHits(Number(e.target.value) || 1)}
      >
        {MIN_HITS_OPTIONS.map((opt) => (
          <option key={opt.value} value={opt.value}>
            {opt.label}
          </option>
        ))}
      </select>
      <Segmented<LearnStatusFilter>
        ariaLabel="候选状态筛选"
        value={status}
        onChange={setStatus}
        options={[
          { value: 'pending', label: '待审核' },
          { value: 'accepted', label: '已采纳' },
          { value: 'rejected', label: '已忽略' },
        ]}
      />
    </InlineRow>
  );

  return (
    <div className="stack" data-testid="rules-learn-page">
      <Panel
        title="候选清洗词列表"
        badge={<span className="badge tnum">{items.length} 条</span>}
        actions={filterControls}
        flush
      >
        {loading ? (
          <div className="panel-body">
            <Skeleton size="item-lg" />
            <Skeleton size="item-lg" />
          </div>
        ) : items.length === 0 ? (
          <div className="panel-body">
            <EmptyState
              compact
              icon={<Sparkles size={20} />}
              title={status === 'pending' ? '暂无待审核的学习建议' : '暂无相关记录'}
              description="在「待确认队列」修改标题并批准入库时，被重复删减的推广片段会自动汇总到这里供您一键采纳。"
            />
          </div>
        ) : (
          <div className="list">
            {items.map((item) => {
              const isBusy = busyId === item.id;
              return (
                <div className="row" key={item.id}>
                  <div className="row-main u-gap-1">
                    <div className="row-title u-wrap">
                      <span className="badge b-accent mono">{item.token}</span>
                      <span className="badge">
                        {TARGET_LIST_LABEL[item.target_list] ?? item.target_list}
                      </span>
                      <span className="t-meta tnum">命中 {item.hits} 次</span>
                      <span className="t-meta mono">{formatShortTime(item.updated_at)}</span>
                    </div>
                    {item.sample_raw ? (
                      <div className="t-meta mono trunc" title={item.sample_raw}>
                        样本：{item.sample_raw}
                      </div>
                    ) : null}
                  </div>
                  {status === 'pending' ? (
                    <div className="row-act">
                      <Button
                        size="sm"
                        disabled={isBusy}
                        onClick={() => void handleAction(item, 'reject')}
                      >
                        <X size={13} aria-hidden="true" />
                        忽略
                      </Button>
                      <Button
                        size="sm"
                        variant="primary"
                        loading={isBusy}
                        onClick={() => void handleAction(item, 'accept')}
                      >
                        <Check size={13} aria-hidden="true" />
                        采纳写入词表
                      </Button>
                    </div>
                  ) : (
                    <span className={`badge ${status === 'accepted' ? 'b-ok' : ''}`}>
                      {status === 'accepted' ? '已采纳' : '已忽略'}
                    </span>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </Panel>
    </div>
  );
}
