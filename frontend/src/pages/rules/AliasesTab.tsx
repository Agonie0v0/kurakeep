import { useCallback, useEffect, useState } from 'react';
import { ArrowRight, BookMarked, Plus, Trash2 } from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Button,
  ConfirmDialog,
  EmptyState,
  InlineRow,
  Panel,
  Skeleton,
  TableWrap,
} from '../../components/ui';
import { api } from '../../lib/api';
import { formatShortTime } from '../../lib/format';
import type { TitleAlias } from '../../types/api';

export function AliasesTab() {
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
      toast.error('加载别名失败', err instanceof Error ? err.message : undefined);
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
      toast.warning('请填写原写法和新写法');
      return;
    }
    setAdding(true);
    try {
      const res = await api.createAlias(p, c);
      setItems((prev) => [res.item, ...prev.filter((it) => it.id !== res.item.id)]);
      setPattern('');
      setCanonical('');
      toast.success('已添加别名', `${p} → ${c}`);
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
      toast.success('已删除别名', `${deleteTarget.pattern} → ${deleteTarget.canonical}`);
      setDeleteTarget(null);
    } catch (err) {
      toast.error('删除失败', err instanceof Error ? err.message : undefined);
    } finally {
      setDeleting(false);
    }
  };

  return (
    <div className="stack" data-testid="rules-aliases-page">
      <Panel title="添加别名" className="crystal-lens">
        <InlineRow gap="2" wrap>
          <input
            type="text"
            className="input u-flex-wrap-item"
            value={pattern}
            disabled={adding}
            placeholder="原写法，例如 月光系列"
            aria-label="别名原写法"
            onChange={(e) => setPattern(e.target.value)}
          />
          <ArrowRight size={15} aria-hidden="true" className="u-muted u-shrink-0" />
          <input
            type="text"
            className="input u-flex-wrap-item"
            value={canonical}
            disabled={adding}
            placeholder="替换为，例如 月光"
            aria-label="替换为"
            onChange={(e) => setCanonical(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                e.preventDefault();
                void handleCreate();
              }
            }}
          />
          <Button variant="primary" loading={adding} onClick={() => void handleCreate()}>
            <Plus size={14} aria-hidden="true" />
            添加
          </Button>
        </InlineRow>
      </Panel>

      <Panel title="已添加的别名" className="crystal-lens" flush>
        {loading ? (
          <div className="panel-body">
            <Skeleton size="md" />
            <Skeleton size="md" />
          </div>
        ) : items.length === 0 ? (
          <div className="panel-body">
            <EmptyState
              compact
              icon={<BookMarked size={20} />}
              title="暂无别名"
              description="整理时，标题中的原写法会换成新写法。"
            />
          </div>
        ) : (
          <TableWrap>
            <table className="tbl">
              <thead>
                <tr>
                  <th>原写法</th>
                  <th>替换为</th>
                  <th>替换次数</th>
                  <th>创建时间</th>
                  <th className="u-right">操作</th>
                </tr>
              </thead>
              <tbody>
                {items.map((item) => (
                  <tr key={item.id}>
                    <td className="mono t-meta">
                      <span className="prism-cut-tok">{item.pattern}</span>
                    </td>
                    <td className="mono t-item u-accent">{item.canonical}</td>
                    <td className="tnum t-meta">{item.hits}</td>
                    <td className="mono t-meta tnum">{formatShortTime(item.created_at)}</td>
                    <td className="u-right">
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
          </TableWrap>
        )}
      </Panel>

      <ConfirmDialog
        open={deleteTarget !== null}
        title="确认删除别名"
        tone="danger"
        confirmLabel="确认删除"
        busyLabel="正在删除…"
        busy={deleting}
        description={
          deleteTarget
            ? `确定删除别名「${deleteTarget.pattern} → ${deleteTarget.canonical}」吗？`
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
