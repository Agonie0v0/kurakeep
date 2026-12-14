import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Play, Sparkles } from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Button,
  EmptyState,
  FilterBar,
  InlineRow,
  Panel,
  Segmented,
  Skeleton,
  TableWrap,
} from '../../components/ui';
import { api } from '../../lib/api';
import type { NavPage, SandboxReplayResponse, WordsConfig } from '../../types/api';

export interface ReplayTabProps {
  draftWords?: WordsConfig | null;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

export function ReplayTab({ draftWords = null, onNavigate }: ReplayTabProps) {
  const toast = useToast();
  const [limit, setLimit] = useState<100 | 500>(100);
  const [onlyChanged, setOnlyChanged] = useState(true);
  const [loading, setLoading] = useState(false);
  const [result, setResult] = useState<SandboxReplayResponse | null>(null);
  const reqSeqRef = useRef(0);

  const runReplay = useCallback(
    async (targetLimit: number = limit) => {
      const seq = ++reqSeqRef.current;
      setLoading(true);
      try {
        const res = await api.replaySandbox({
          limit: targetLimit,
          words: draftWords ?? undefined,
        });
        if (seq !== reqSeqRef.current) return;
        setResult(res);
      } catch (err) {
        if (seq !== reqSeqRef.current) return;
        toast.error('规则回放失败', err instanceof Error ? err.message : undefined);
      } finally {
        if (seq === reqSeqRef.current) {
          setLoading(false);
        }
      }
    },
    [draftWords, limit, toast],
  );

  useEffect(() => {
    void runReplay(limit);
  }, [limit, runReplay]);

  const rows = useMemo(() => {
    const items = result?.items ?? [];
    return onlyChanged ? items.filter((it) => it.changed) : items;
  }, [onlyChanged, result]);

  const replayControls = (
    <>
      <Segmented<string>
        ariaLabel="回放样本量"
        value={String(limit)}
        onChange={(v) => setLimit(v === '500' ? 500 : 100)}
        options={[
          { value: '100', label: '最近 100 条' },
          { value: '500', label: '最近 500 条' },
        ]}
      />
      <label className="kk-check-label">
        <input
          type="checkbox"
          checked={onlyChanged}
          onChange={(e) => setOnlyChanged(e.target.checked)}
        />
        仅看变化行
      </label>
      <Button variant="primary" loading={loading} onClick={() => void runReplay(limit)}>
        <Play size={14} aria-hidden="true" />
        重新回放
      </Button>
    </>
  );

  return (
    <div className="stack" data-testid="rules-replay-page">
      <Panel
        title="草稿词表回放差异表"
        badge={
          draftWords ? (
            <span className="badge b-accent">使用当前草稿词表</span>
          ) : (
            <span className="badge">使用当前已保存词表</span>
          )
        }
        actions={
          onNavigate ? (
            <Button size="sm" variant="ghost" onClick={() => onNavigate('naming', 'words')}>
              编辑命名规则
            </Button>
          ) : undefined
        }
        flush
      >
        <FilterBar border="bottom" actions={replayControls}>
          <span className="t-meta">
            {result
              ? `样本 ${result.total} 条 · 变化 ${result.changed} 条`
              : '对比词表改动对近期入库标题的影响'}
          </span>
        </FilterBar>

        {loading && !result ? (
          <div className="panel-body">
            <Skeleton size="md" />
            <Skeleton size="md" />
            <Skeleton size="md" />
          </div>
        ) : rows.length === 0 ? (
          <div className="panel-body">
            <EmptyState
              compact
              icon={<Sparkles size={20} />}
              title={
                result && result.total > 0 && onlyChanged
                  ? '没有产生标题变化的条目'
                  : '暂无可回放的历史样本'
              }
              description={
                result && result.total > 0 && onlyChanged
                  ? '关闭「仅看变化行」可查看全部样本，或在「命名规则」调整词表后重放。'
                  : '完成首次标题整理入库后即可在此离线回放验证新规则。'
              }
              actions={
                onlyChanged && result && result.total > 0 ? (
                  <Button size="sm" onClick={() => setOnlyChanged(false)}>
                    查看全部 {result.total} 条
                  </Button>
                ) : undefined
              }
            />
          </div>
        ) : (
          <TableWrap>
            <table className="tbl">
              <thead>
                <tr>
                  <th>原始文件名</th>
                  <th>原标题</th>
                  <th>回放新标题</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row) => (
                  <tr key={row.id}>
                    <td className="mono t-meta u-max-w-cell-md u-break-all">
                      {row.original_name}
                    </td>
                    <td className="t-meta u-break-word">{row.old_title || '—'}</td>
                    <td>
                      <InlineRow gap="2" wrap>
                        <span
                          className={`t-item u-break-word ${row.changed ? 'u-accent' : 'u-ink'}`}
                        >
                          {row.new_title || '—'}
                        </span>
                        {row.changed ? <span className="badge b-accent">变化</span> : null}
                      </InlineRow>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </TableWrap>
        )}
      </Panel>
    </div>
  );
}
