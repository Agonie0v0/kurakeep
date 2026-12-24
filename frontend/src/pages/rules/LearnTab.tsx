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
import { notifyConfigUpdated } from '../../lib/configSync';
import { formatShortTime } from '../../lib/format';
import type { LearnCandidate } from '../../types/api';

const TARGET_LIST_LABEL: Record<string, string> = {
  ad_words: '广告词',
  bracket_hints: '括号内关键词',
  tech_tokens: '画质与编码词',
};

const MIN_HITS_OPTIONS = [
  { value: 1, label: '不限次数' },
  { value: 2, label: '至少 2 次' },
  { value: 3, label: '至少 3 次' },
  { value: 5, label: '至少 5 次' },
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
  const [candidates, setCandidates] = useState<LearnCandidate[]>([]);
  const items = minHits > 1 ? candidates.filter((item) => item.hits >= minHits) : candidates;
  const [loading, setLoading] = useState(true);
  const [busyId, setBusyId] = useState<number | null>(null);

  const loadCandidates = useCallback(async () => {
    const seq = ++reqSeqRef.current;
    setLoading(true);
    try {
      const res = await api.listLearnCandidates(status);
      if (seq !== reqSeqRef.current) return;
      const list = Array.isArray(res.items) ? res.items : [];
      setCandidates(list);
      if (status === 'pending') onCountChangeRef.current?.(list.length);
    } catch (err) {
      if (seq !== reqSeqRef.current) return;
      setCandidates([]);
      toast.error('加载学习建议失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (seq === reqSeqRef.current) setLoading(false);
    }
  }, [status, toast]);

  useEffect(() => {
    void loadCandidates();
  }, [loadCandidates]);

  const handleAction = async (item: LearnCandidate, action: 'accept' | 'reject') => {
    const seq = reqSeqRef.current;
    setBusyId(item.id);
    try {
      if (action === 'accept') {
        await api.acceptLearnCandidate(item.id);
        notifyConfigUpdated('learn');
        toast.success(
          '已加入词表',
          `${item.token} → ${TARGET_LIST_LABEL[item.target_list] ?? item.target_list}`,
        );
      } else {
        await api.rejectLearnCandidate(item.id);
        toast.info('已忽略', item.token);
      }
      if (seq === reqSeqRef.current) await loadCandidates();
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
        aria-label="出现次数"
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
        ariaLabel="建议状态"
        className="prism-seg-glass"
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
        title="建议移除的词"
        className="crystal-lens"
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
              title={minHits > 1 ? '没有符合条件的建议' : status === 'pending' ? '暂无学习建议' : '暂无记录'}
              description={
                status === 'pending' && minHits === 1
                  ? '在「待确认」里修改标题后，常删的词会出现在这里。'
                  : undefined
              }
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
                      <strong className="prism-cut-tok">{item.token}</strong>
                      <span className="badge">
                        {TARGET_LIST_LABEL[item.target_list] ?? item.target_list}
                      </span>
                      <span className="t-meta tnum">出现 {item.hits} 次</span>
                      <span className="t-meta mono">{formatShortTime(item.updated_at)}</span>
                    </div>
                    {item.sample_raw ? (
                      <div className="t-meta mono trunc" title={item.sample_raw}>
                        例如 {item.sample_raw}
                      </div>
                    ) : null}
                  </div>
                  {status === 'pending' ? (
                    <div className="row-act">
                      <Button
                        size="sm"
                        disabled={busyId !== null}
                        onClick={() => void handleAction(item, 'reject')}
                      >
                        <X size={13} aria-hidden="true" />
                        忽略
                      </Button>
                      <Button
                        size="sm"
                        variant="primary"
                        loading={isBusy}
                        disabled={busyId !== null}
                        onClick={() => void handleAction(item, 'accept')}
                      >
                        <Check size={13} aria-hidden="true" />
                        加入词表
                      </Button>
                    </div>
                  ) : null}
                </div>
              );
            })}
          </div>
        )}
      </Panel>
    </div>
  );
}
