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
      <Panel title="新增映射规则">
        <InlineRow gap="2" wrap>
          <input
            type="text"
            className="input u-flex-wrap-item"
            value={pattern}
            disabled={adding}
            placeholder="原写法，例如 糖心Vlog"
            aria-label="别名原写法"
            onChange={(e) => setPattern(e.target.value)}
          />
          <ArrowRight size={15} aria-hidden="true" className="u-muted u-shrink-0" />
          <input
            type="text"
            className="input u-flex-wrap-item"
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
        </InlineRow>
      </Panel>

      <Panel title="已生效映射" badge={<span className="badge tnum">{items.length}</span>} flush>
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
              title="暂无别名映射规则"
              description="添加常见厂牌、系列或片名的不同写法到规范名，整理与批量重命名时会自动归一化。"
            />
          </div>
        ) : (
          <TableWrap>
            <table className="tbl">
              <thead>
                <tr>
                  <th>原写法</th>
                  <th>规范名</th>
                  <th>命中次数</th>
                  <th>创建时间</th>
                  <th className="u-right">操作</th>
                </tr>
              </thead>
              <tbody>
                {items.map((item) => (
                  <tr key={item.id}>
                    <td className="mono t-meta">{item.pattern}</td>
                    <td className="mono t-item">{item.canonical}</td>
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
