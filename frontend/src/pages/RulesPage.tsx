import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  ArrowRight,
  BookMarked,
  Check,
  Play,
  Plus,
  Sparkles,
  Trash2,
  X,
} from 'lucide-react';
import { useToast } from '../components/Toast';
import {
  Button,
  ConfirmDialog,
  EmptyState,
  PageHeader,
  Panel,
  Segmented,
  Skeleton,
} from '../components/ui';
import { api } from '../lib/api';
import { formatShortTime } from '../lib/format';
import type {
  LearnCandidate,
  NavPage,
  SandboxReplayResponse,
  TitleAlias,
  WordsConfig,
} from '../types/api';
import { NamingRulesTab } from './sandbox/NamingRulesTab';

export type RulesSubRoute = 'words' | 'replay' | 'learn' | 'aliases';

export interface RulesPageProps {
  subRoute: RulesSubRoute;
  embedded?: boolean;
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onLearnCountChange?: (count: number) => void;
}

const TARGET_LIST_LABEL: Record<string, string> = {
  ad_words: '广告引流词',
  bracket_hints: '括号丢弃词',
  tech_tokens: '技术规格词',
};

/* ==================== 1. 规则回放验证 ==================== */

function ReplayView({
  draftWords,
  embedded = false,
  onNavigate,
}: {
  draftWords: WordsConfig | null;
  embedded?: boolean;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}) {
  const toast = useToast();
  const [limit, setLimit] = useState<100 | 500>(100);
  const [onlyChanged, setOnlyChanged] = useState(true);
  const [loading, setLoading] = useState(false);
  const [result, setResult] = useState<SandboxReplayResponse | null>(null);

  const runReplay = useCallback(
    async (targetLimit: number = limit) => {
      setLoading(true);
      try {
        const res = await api.replaySandbox({
          limit: targetLimit,
          words: draftWords ?? undefined,
        });
        setResult(res);
      } catch (err) {
        toast.error('规则回放失败', err instanceof Error ? err.message : undefined);
      } finally {
        setLoading(false);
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
      {!embedded ? (
        <PageHeader
          title="规则回放验证"
          meta={
            result
              ? `样本 ${result.total} 条 · 变化 ${result.changed} 条`
              : '离线模拟词表改动对近期入库标题的影响'
          }
          actions={replayControls}
        />
      ) : null}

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
            <Button size="sm" variant="ghost" onClick={() => onNavigate('lab', 'words')}>
              返回编辑三词表
            </Button>
          ) : undefined
        }
        flush
      >
        {embedded ? (
          <div className="toolbar" style={{ borderBottom: '1px solid var(--line-soft)' }}>
            <span className="t-meta">
              {result
                ? `样本 ${result.total} 条 · 变化 ${result.changed} 条`
                : '离线模拟词表改动对近期入库标题的影响'}
            </span>
            <div className="filters">{replayControls}</div>
          </div>
        ) : null}
        {loading && !result ? (
          <div className="panel-body">
            <Skeleton style={{ height: '2.5rem' }} />
            <Skeleton style={{ height: '2.5rem' }} />
            <Skeleton style={{ height: '2.5rem' }} />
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
                  ? '关闭「仅看变化行」可查看全部回放样本，或在「模板与三词表」调整词表后再回放。'
                  : '完成首次国产整理入库后即可在此离线回放验证新规则。'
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
          <div style={{ overflowX: 'auto' }}>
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
                    <td className="mono t-meta" style={{ maxWidth: '24rem', wordBreak: 'break-all' }}>
                      {row.original_name}
                    </td>
                    <td className="t-meta" style={{ wordBreak: 'break-word' }}>
                      {row.old_title || '—'}
                    </td>
                    <td>
                      <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem', flexWrap: 'wrap' }}>
                        <span
                          className="t-item"
                          style={{
                            color: row.changed ? 'var(--accent)' : 'var(--ink)',
                            wordBreak: 'break-word',
                          }}
                        >
                          {row.new_title || '—'}
                        </span>
                        {row.changed ? <span className="badge b-accent">变化</span> : null}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Panel>
    </div>
  );
}

/* ==================== 2. 修正学习建议 ==================== */

type LearnStatusFilter = 'pending' | 'accepted' | 'rejected';

function LearnView({
  embedded = false,
  onLearnCountChange,
}: {
  embedded?: boolean;
  onLearnCountChange?: (count: number) => void;
}) {
  const toast = useToast();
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
        if (st === 'pending') onLearnCountChange?.(list.length);
      } catch (err) {
        toast.error('加载学习建议失败', err instanceof Error ? err.message : undefined);
      } finally {
        setLoading(false);
      }
    },
    [onLearnCountChange, status, toast],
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
      {!embedded ? (
        <PageHeader
          title="修正学习建议"
          meta="由国产手动改名自动沉淀 · 仅建议不自动生效"
          actions={statusSeg}
        />
      ) : null}

      <Panel
        title="候选清洗词列表"
        badge={<span className="badge tnum">{items.length} 条</span>}
        actions={embedded ? statusSeg : undefined}
        flush
      >
        {loading ? (
          <div className="panel-body">
            <Skeleton style={{ height: '3.5rem' }} />
            <Skeleton style={{ height: '3.5rem' }} />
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
                  <div className="row-main" style={{ gap: '0.25rem' }}>
                    <div className="row-title" style={{ flexWrap: 'wrap' }}>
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

/* ==================== 3. 别名映射库 ==================== */

function AliasesView({ embedded = false }: { embedded?: boolean }) {
  const toast = useToast();
  const [items, setItems] = useState<TitleAlias[]>([]);
  const [loading, setLoading] = useState(true);
  const [pattern, setPattern] = useState('');
  const [canonical, setCanonical] = useState('');
  const [adding, setAdding] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<TitleAlias | null>(null);
  const [deleting, setDeleting] = useState(false);

  const loadAliases = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.listAliases();
      setItems(Array.isArray(res.items) ? res.items : []);
    } catch (err) {
      toast.error('加载别名映射失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void loadAliases();
  }, [loadAliases]);

  const handleCreate = async () => {
    const p = pattern.trim();
    const c = canonical.trim();
    if (!p || !c) {
      toast.warning('请填写原写法与规范名');
      return;
    }
    setAdding(true);
    try {
      const res = await api.createAlias(p, c);
      setItems((prev) => [res.item, ...prev.filter((it) => it.id !== res.item.id)]);
      setPattern('');
      setCanonical('');
      toast.success('已添加别名映射', `${p} → ${c}`);
    } catch (err) {
      toast.error('添加别名失败', err instanceof Error ? err.message : undefined);
    } finally {
      setAdding(false);
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await api.deleteAlias(deleteTarget.id);
      setItems((prev) => prev.filter((it) => it.id !== deleteTarget.id));
      toast.success('已删除别名映射', `${deleteTarget.pattern} → ${deleteTarget.canonical}`);
      setDeleteTarget(null);
    } catch (err) {
      toast.error('删除失败', err instanceof Error ? err.message : undefined);
    } finally {
      setDeleting(false);
    }
  };

  return (
    <div className="stack" data-testid="rules-aliases-page">
      {!embedded ? (
        <PageHeader
          title="别名映射库"
          meta={`${items.length} 条映射 · 在清洗末段统一同物异名`}
        />
      ) : null}

      <Panel title="新增映射规则">
        <div style={{ display: 'flex', gap: '0.5rem', flexWrap: 'wrap', alignItems: 'center' }}>
          <input
            type="text"
            className="input"
            style={{ flex: 1, minWidth: '12rem' }}
            value={pattern}
            disabled={adding}
            placeholder="原写法，例如 糖心Vlog"
            aria-label="别名原写法"
            onChange={(e) => setPattern(e.target.value)}
          />
          <ArrowRight size={15} aria-hidden="true" style={{ color: 'var(--muted)', flexShrink: 0 }} />
          <input
            type="text"
            className="input"
            style={{ flex: 1, minWidth: '12rem' }}
            value={canonical}
            disabled={adding}
            placeholder="规范名，例如 糖心"
            aria-label="规范名称"
            onChange={(e) => setCanonical(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                void handleCreate();
              }
            }}
          />
          <Button variant="primary" loading={adding} onClick={() => void handleCreate()}>
            <Plus size={14} aria-hidden="true" />
            添加映射
          </Button>
        </div>
      </Panel>

      <Panel title="已生效映射" badge={<span className="badge tnum">{items.length}</span>} flush>
        {loading ? (
          <div className="panel-body">
            <Skeleton style={{ height: '2.5rem' }} />
            <Skeleton style={{ height: '2.5rem' }} />
          </div>
        ) : items.length === 0 ? (
          <div className="panel-body">
            <EmptyState
              compact
              icon={<BookMarked size={20} />}
              title="暂无别名映射规则"
              description="添加常见厂牌、系列或片名的不同写法到规范名，清洗与回洗阶段会自动归一化。"
            />
          </div>
        ) : (
          <div style={{ overflowX: 'auto' }}>
            <table className="tbl">
              <thead>
                <tr>
                  <th>原写法</th>
                  <th>规范名</th>
                  <th>命中次数</th>
                  <th>创建时间</th>
                  <th style={{ textAlign: 'right' }}>操作</th>
                </tr>
              </thead>
              <tbody>
                {items.map((item) => (
                  <tr key={item.id}>
                    <td className="mono t-meta">{item.pattern}</td>
                    <td className="mono t-item">{item.canonical}</td>
                    <td className="tnum t-meta">{item.hits}</td>
                    <td className="mono t-meta tnum">{formatShortTime(item.created_at)}</td>
                    <td style={{ textAlign: 'right' }}>
                      <Button
                        size="sm"
                        className="btn-danger"
                        onClick={() => setDeleteTarget(item)}
                      >
                        <Trash2 size={13} aria-hidden="true" />
                        删除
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
        open={deleteTarget !== null}
        title="确认删除别名映射"
        tone="danger"
        confirmLabel="确认删除"
        busyLabel="正在删除…"
        busy={deleting}
        description={
          deleteTarget
            ? `确定删除映射「${deleteTarget.pattern} → ${deleteTarget.canonical}」吗？`
            : ''
        }
        onCancel={() => {
          if (!deleting) setDeleteTarget(null);
        }}
        onConfirm={() => void handleDelete()}
      />
    </div>
  );
}

export function RulesPage({
  subRoute,
  embedded = false,
  onNavigate,
  onLearnCountChange,
}: RulesPageProps) {
  const [draftWords, setDraftWords] = useState<WordsConfig | null>(null);

  if (subRoute === 'words') {
    return (
      <div className="stack" data-testid="rules-words-page">
        {!embedded ? (
          <PageHeader
            title="模板与三词表"
            meta="日区目录命名模板、繁简前置规范化与国产去广告词库"
          />
        ) : null}
        <NamingRulesTab
          onWordsDraftChange={setDraftWords}
          onNavigate={onNavigate}
        />
      </div>
    );
  }
  if (subRoute === 'replay') {
    return (
      <ReplayView
        draftWords={draftWords}
        embedded={embedded}
        onNavigate={onNavigate}
      />
    );
  }
  if (subRoute === 'learn') {
    return (
      <LearnView
        embedded={embedded}
        onLearnCountChange={onLearnCountChange}
      />
    );
  }
  return <AliasesView embedded={embedded} />;
}

export default RulesPage;
