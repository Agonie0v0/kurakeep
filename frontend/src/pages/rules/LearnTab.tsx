import { useCallback, useEffect, useRef, useState } from 'react';
import { Check, Sparkles, X } from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Button,
  EmptyState,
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

type LearnStatusFilter = 'pending' | 'accepted' | 'rejected';

export interface LearnTabProps {
  onCountChange?: (count: number) => void;
}

export function LearnTab({ onCountChange }: LearnTabProps) {
  const toast = useToast();
  const onCountChangeRef = useRef(onCountChange);
  onCountChangeRef.current = onCountChange;

  const [status, setStatus] = useState<LearnStatusFilter>('pending');
  const [items, setItems] = useState<LearnCandidate[]>([]);
  const [loading, setLoading] = useState(true);
  const [busyId, setBusyId] = useState<number | null>(null);

  const loadCandidates = useCallback(
    async (st: LearnStatusFilter = status) => {
      setLoading(true);
      try {
        const res = await api.listLearnCandidates(st);
        const list = Array.isArray(res.items) ? res.items : [];
        setItems(list);
        if (st === 'pending') onCountChangeRef.current?.(list.length);
      } catch (err) {
        toast.error('加载学习建议失败', err instanceof Error ? err.message : undefined);
      } finally {
        setLoading(false);
      }
    },
    [status, toast],
  );

  useEffect(() => {
    void loadCandidates(status);
  }, [loadCandidates, status]);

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
      await loadCandidates(status);
    } catch (err) {
      toast.error('操作失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyId(null);
    }
  };

  const statusSeg = (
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
  );

  return (
    <div className="stack" data-testid="rules-learn-page">
      <Panel
        title="候选清洗词列表"
        badge={<span className="badge tnum">{items.length} 条</span>}
        actions={statusSeg}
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
              description="在「待确认队列」修改国产标题并批准入库时，被重复删减的推广片段会自动汇总到这里供您一键采纳。"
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
