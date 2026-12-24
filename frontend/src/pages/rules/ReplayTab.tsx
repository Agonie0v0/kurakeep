import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Play, Sparkles } from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Button,
  EmptyState,
  FilterBar,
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
        toast.error('历史对比失败', err instanceof Error ? err.message : undefined);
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
        ariaLabel="对比范围"
        className="prism-seg-glass"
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
        只看有变化的标题
      </label>
      <Button variant="primary" loading={loading} onClick={() => void runReplay(limit)}>
        <Play size={14} aria-hidden="true" />
        重新对比
      </Button>
    </>
  );

  return (
    <div className="stack" role="tabpanel" id="rules-panel-replay" aria-labelledby="rules-tab-replay" data-testid="rules-replay-page">
      <Panel
        title="标题变化"
        className="crystal-lens"
        badge={draftWords ? <span className="badge b-accent">未保存的词表</span> : undefined}
        actions={
          onNavigate ? (
            <Button size="sm" variant="ghost" onClick={() => onNavigate('rules', 'words')}>
              编辑词表
            </Button>
          ) : undefined
        }
        flush
      >
        <FilterBar border="bottom" actions={replayControls}>
          <span className="t-meta">
            {result ? `共 ${result.total} 条，变化 ${result.changed} 条` : null}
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
                  ? '标题没有变化'
                  : '暂无整理记录'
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
                  <th>新标题</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row) => (
                  <tr key={row.id}>
                    <td className="mono t-meta u-max-w-cell-md u-break-all">
                      {row.original_name}
                    </td>
                    <td className="t-meta u-break-word">
                      {row.changed && row.old_title ? (
                        <span className="prism-cut-tok">{row.old_title}</span>
                      ) : (
                        row.old_title || '—'
                      )}
                    </td>
                    <td className={`t-item u-break-word ${row.changed ? 'u-accent' : 'u-ink'}`}>
                      {row.new_title || '—'}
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
