import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AlertCircle, ArrowUp, CloudOff, Folder, FolderOpen, FolderPlus, RefreshCw, Settings as SettingsIcon,
} from 'lucide-react';
import { useToast } from '../components/Toast';
import {
  Button, ConfirmDialog, EmptyState, Modal, PageHeader, Skeleton,
} from '../components/ui';
import { ApiError, api } from '../lib/api';
import { formatBytes, formatTimestamp } from '../lib/format';
import type {
  ExplorerEntry, ExplorerListResponse, ExplorerRootItem, ExplorerRootsResponse,
  InboxTargetItem, NavPage, RouteMode,
} from '../types/api';

export interface ExplorerPageProps {
  onNavigate: (page: NavPage, subTab?: string) => void;
}

interface Crumb {
  ref: string;
  label: string;
}

const TAG_LABEL: Record<string, string> = { root: '根', inbox: '收件箱', library: '媒体库' };
const ROOT_ROUTE: Record<string, RouteMode> = { jav_inbox: 'jav', cn_inbox: 'cn' };

const isJunk = (e: ExplorerEntry) => e.is_junk || e.kind === 'junk';

function kindBadge(e: ExplorerEntry) {
  if (isJunk(e)) return <span className="badge b-danger">疑似推广垃圾</span>;
  switch (e.kind) {
    case 'dir': return <span className="badge">目录</span>;
    case 'video': return <span className="badge b-accent">视频</span>;
    case 'subtitle': return <span className="badge b-ok">字幕</span>;
    case 'image': return <span className="badge">图片</span>;
    default: return <span className="badge">其他</span>;
  }
}

function validName(name: string): string | null {
  const n = name.trim();
  if (!n) return '名称不能为空';
  if (/[\\/]/.test(n)) return '名称不能包含 / 或 \\';
  return null;
}

export function ExplorerPage({ onNavigate }: ExplorerPageProps) {
  const toast = useToast();
  const [roots, setRoots] = useState<ExplorerRootsResponse | null>(null);
  const [rootsLoading, setRootsLoading] = useState(true);
  const [rootsError, setRootsError] = useState('');
  const [activeKey, setActiveKey] = useState('');
  const [stack, setStack] = useState<Crumb[]>([]);
  const [data, setData] = useState<ExplorerListResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<{ message: string; status: number } | null>(null);
  const [nonce, setNonce] = useState(0);
  const [selected, setSelected] = useState<Set<string>>(new Set());

  const [renamingId, setRenamingId] = useState<string | null>(null);
  const [renameValue, setRenameValue] = useState('');
  const [renameBusy, setRenameBusy] = useState(false);

  const [mkdirOpen, setMkdirOpen] = useState(false);
  const [mkdirName, setMkdirName] = useState('');
  const [mkdirBusy, setMkdirBusy] = useState(false);

  const [deleteIds, setDeleteIds] = useState<string[] | null>(null);
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [prepareBusy, setPrepareBusy] = useState(false);

  const currentRef = stack.length > 0 ? stack[stack.length - 1]!.ref : null;
  const activeRoot: ExplorerRootItem | undefined = roots?.items.find((r) => r.key === activeKey);
  const isPathBackend = (data?.backend ?? roots?.backend) === 'cd2';
  const reload = useCallback(() => setNonce((n) => n + 1), []);

  // 书签
  useEffect(() => {
    let cancelled = false;
    void (async () => {
      try {
        const res = await api.getExplorerRoots();
        if (cancelled) return;
        setRoots(res);
        const first = res.items.find((r) => r.key === 'mixed_inbox' && r.configured)
          ?? res.items.find((r) => r.configured);
        if (first) {
          setActiveKey(first.key);
          setStack([{ ref: first.ref, label: first.label }]);
        }
      } catch (err) {
        if (!cancelled) setRootsError(err instanceof Error ? err.message : '加载书签失败');
      } finally {
        if (!cancelled) setRootsLoading(false);
      }
    })();
    return () => { cancelled = true; };
  }, []);

  // 目录列表
  useEffect(() => {
    if (currentRef === null) return;
    let cancelled = false;
    setLoading(true);
    setError(null);
    void (async () => {
      try {
        const res = await api.listExplorer(currentRef);
        if (cancelled) return;
        setData({ ...res, items: Array.isArray(res.items) ? res.items : [] });
      } catch (err) {
        if (cancelled) return;
        setData(null);
        setError({
          message: err instanceof Error ? err.message : '读取目录失败',
          status: err instanceof ApiError ? err.status : 0,
        });
      } finally {
        if (!cancelled) setLoading(false);
      }
    })();
    return () => { cancelled = true; };
  }, [currentRef, nonce]);

  const items = data?.items ?? [];
  const junkItems = useMemo(() => items.filter(isJunk), [items]);
  const selectedEntries = useMemo(() => items.filter((e) => selected.has(e.id)), [items, selected]);

  const resetTransient = () => {
    setSelected(new Set());
    setRenamingId(null);
  };

  const openRoot = (r: ExplorerRootItem) => {
    if (!r.configured) return;
    resetTransient();
    setActiveKey(r.key);
    setStack([{ ref: r.ref, label: r.label }]);
  };

  const enterDir = (e: ExplorerEntry) => {
    resetTransient();
    setStack((s) => [...s, { ref: e.id, label: e.name }]);
  };

  // 面包屑：CD2 由 current 路径推导；115 使用前端自维护的栈
  const crumbs: Crumb[] = useMemo(() => {
    if (isPathBackend && data?.current) {
      const segs = data.current.split('/').filter(Boolean);
      const out: Crumb[] = [{ ref: '/', label: '/' }];
      segs.forEach((seg, i) => out.push({ ref: `/${segs.slice(0, i + 1).join('/')}`, label: seg }));
      return out;
    }
    return stack;
  }, [isPathBackend, data?.current, stack]);

  const goCrumb = (index: number) => {
    resetTransient();
    if (isPathBackend) {
      const c = crumbs[index]!;
      setStack([{ ref: c.ref, label: c.label }]);
    } else {
      setStack((s) => s.slice(0, index + 1));
    }
  };

  const canGoUp = isPathBackend ? Boolean(data?.parent) : stack.length > 1;
  const goUp = () => {
    resetTransient();
    if (isPathBackend) {
      if (data?.parent) setStack([{ ref: data.parent, label: data.parent }]);
    } else {
      setStack((s) => (s.length > 1 ? s.slice(0, -1) : s));
    }
  };

  const toggle = (id: string) => setSelected((prev) => {
    const next = new Set(prev);
    if (next.has(id)) next.delete(id); else next.add(id);
    return next;
  });
  const allSelected = items.length > 0 && selected.size === items.length;
  const toggleAll = () => setSelected(allSelected ? new Set() : new Set(items.map((e) => e.id)));
  const selectJunk = () => setSelected(new Set(junkItems.map((e) => e.id)));

  const startRename = (e: ExplorerEntry) => { setRenamingId(e.id); setRenameValue(e.name); };
  const submitRename = async (e: ExplorerEntry) => {
    const msg = validName(renameValue);
    if (msg) { toast.warning(msg); return; }
    if (renameValue.trim() === e.name) { setRenamingId(null); return; }
    setRenameBusy(true);
    try {
      await api.renameExplorer(e.id, renameValue.trim());
      toast.success('已重命名', `${e.name} → ${renameValue.trim()}`);
      setRenamingId(null);
      setSelected(new Set());
      reload();
    } catch (err) {
      toast.error('重命名失败', err instanceof Error ? err.message : undefined);
    } finally {
      setRenameBusy(false);
    }
  };

  const submitMkdir = async () => {
    const msg = validName(mkdirName);
    if (msg) { toast.warning(msg); return; }
    setMkdirBusy(true);
    try {
      await api.mkdirExplorer(data?.current || currentRef || '', mkdirName.trim());
      toast.success('目录已创建', mkdirName.trim());
      setMkdirOpen(false);
      setMkdirName('');
      reload();
    } catch (err) {
      toast.error('新建目录失败', err instanceof Error ? err.message : undefined);
    } finally {
      setMkdirBusy(false);
    }
  };

  const toTargets = (entries: ExplorerEntry[]): InboxTargetItem[] => entries.map((e) => ({
    source_id: e.id,
    source_name: e.name,
    inbox_ref: data?.current || currentRef || '',
    route_hint: ROOT_ROUTE[activeKey] ?? 'mixed',
    is_dir: e.is_dir,
    size: e.size,
    mtime: e.mtime,
  }));

  const sendToPreview = async (entries: ExplorerEntry[]) => {
    if (entries.length === 0) return;
    setPrepareBusy(true);
    try {
      const res = await api.prepareInbox(toTargets(entries));
      if (res.prepared > 0) {
        toast.success('已送入整理预览', `${res.prepared} 项${res.failed ? `，${res.failed} 项失败` : ''}`);
        onNavigate('inbox', 'browse');
      } else {
        toast.error('送入整理预览失败', res.errors?.[0] ?? '没有可整理的条目');
      }
    } catch (err) {
      toast.error('送入整理预览失败', err instanceof Error ? err.message : undefined);
    } finally {
      setPrepareBusy(false);
    }
  };

  const confirmDelete = async () => {
    if (!deleteIds) return;
    setDeleteBusy(true);
    try {
      const res = await api.deleteExplorer(deleteIds);
      const n = typeof res.deleted === 'number' ? res.deleted : deleteIds.length;
      toast.success('已清理', `${n} 项已删除`);
      setDeleteIds(null);
      setSelected(new Set());
      reload();
    } catch (err) {
      toast.error('清理失败', err instanceof Error ? err.message : undefined);
    } finally {
      setDeleteBusy(false);
    }
  };

  const deleteNames = (deleteIds ?? []).map((id) => items.find((e) => e.id === id)?.name ?? id);
  const noStorage = (rootsLoading ? false : (roots !== null && roots.items.every((r) => !r.configured)))
    || (error !== null && error.status === 400 && /尚未配置|未配置/.test(error.message));
  const goSettings = () => onNavigate('settings', 'storage');
  const ready = currentRef !== null;

  const settingsGuide = (
    <EmptyState
      icon={<CloudOff size={20} />}
      title="云盘存储尚未配置"
      description="云盘浏览器需要先连接 CD2 或 115 存储。到「设置 → 存储」填写连接信息并测试通过后，这里就能浏览收件箱与媒体库了。"
      actions={<Button size="sm" variant="primary" onClick={goSettings}><SettingsIcon size={14} aria-hidden="true" />前往设置</Button>}
    />
  );

  let tableBody;
  if (!ready) {
    tableBody = rootsLoading
      ? <div className="panel-body">{[0, 1, 2, 3].map((i) => <Skeleton key={i} style={{ width: '100%', height: '2.25rem' }} />)}</div>
      : rootsError
        ? <EmptyState icon={<AlertCircle size={20} />} title="加载书签失败" description={rootsError} actions={<Button size="sm" onClick={() => window.location.reload()}>重试</Button>} />
        : settingsGuide;
  } else if (loading && !data) {
    tableBody = (
      <div className="panel-body" data-testid="explorer-loading">
        {[0, 1, 2, 3, 4].map((i) => <Skeleton key={i} style={{ width: '100%', height: '2.25rem' }} />)}
      </div>
    );
  } else if (error) {
    tableBody = noStorage ? settingsGuide : (
      <EmptyState
        icon={<AlertCircle size={20} />}
        title="读取目录失败"
        description={error.message}
        actions={<Button size="sm" onClick={reload}><RefreshCw size={14} aria-hidden="true" />重试</Button>}
      />
    );
  } else if (items.length === 0) {
    tableBody = (
      <EmptyState
        icon={<FolderOpen size={20} />}
        title="这个目录是空的"
        description="可以新建子目录，或把文件下载 / 转存到这里（例如离线下载到收件箱）后点「刷新」。入库整理请到「待整理」页处理。"
        actions={(
          <>
            <Button size="sm" variant="primary" onClick={() => setMkdirOpen(true)}><FolderPlus size={14} aria-hidden="true" />新建目录</Button>
            <Button size="sm" onClick={reload}><RefreshCw size={14} aria-hidden="true" />刷新</Button>
          </>
        )}
      />
    );
  } else {
    tableBody = (
      <div style={{ overflowX: 'auto', opacity: loading ? 0.6 : 1, transition: 'opacity 120ms' }} data-testid="explorer-table">
        <table className="tbl">
          <thead>
            <tr>
              <th style={{ width: '2.5rem' }}>
                <input type="checkbox" checked={allSelected} onChange={toggleAll} aria-label="全选当前目录" />
              </th>
              <th>名称</th><th>类型</th><th>大小</th><th>修改时间</th>
              <th style={{ textAlign: 'right' }}>操作</th>
            </tr>
          </thead>
          <tbody>
            {items.map((e) => {
              const junk = isJunk(e);
              const renaming = renamingId === e.id;
              return (
                <tr key={e.id}>
                  <td>
                    <input type="checkbox" checked={selected.has(e.id)} onChange={() => toggle(e.id)} aria-label={`选择 ${e.name}`} />
                  </td>
                  <td style={{ maxWidth: '30rem' }}>
                    {renaming ? (
                      <input
                        className="input"
                        style={{ width: '100%' }}
                        autoFocus
                        value={renameValue}
                        disabled={renameBusy}
                        aria-label="新名称"
                        onChange={(ev) => setRenameValue(ev.target.value)}
                        onKeyDown={(ev) => {
                          if (ev.key === 'Enter') void submitRename(e);
                          if (ev.key === 'Escape') setRenamingId(null);
                        }}
                      />
                    ) : e.is_dir ? (
                      <button type="button" className="t-item trunc" style={{ display: 'flex', alignItems: 'center', gap: '0.5rem', maxWidth: '100%', textAlign: 'left' }} onClick={() => enterDir(e)} title={e.name}>
                        <Folder size={15} aria-hidden="true" style={{ flexShrink: 0, color: 'var(--accent)' }} />
                        <span className="trunc">{e.name}</span>
                      </button>
                    ) : (
                      <span className="t-item trunc" style={{ display: 'block' }} title={e.name}>{e.name}</span>
                    )}
                  </td>
                  <td>{kindBadge(e)}</td>
                  <td className="mono t-meta tnum">{e.is_dir ? '—' : formatBytes(e.size)}</td>
                  <td className="mono t-meta tnum" style={{ whiteSpace: 'nowrap' }}>{formatTimestamp(e.mtime)}</td>
                  <td style={{ textAlign: 'right' }}>
                    <div className="row-act" style={{ justifyContent: 'flex-end' }}>
                      {renaming ? (
                        <>
                          <Button size="sm" variant="primary" loading={renameBusy} onClick={() => void submitRename(e)}>保存</Button>
                          <Button size="sm" variant="ghost" disabled={renameBusy} onClick={() => setRenamingId(null)}>取消</Button>
                        </>
                      ) : (
                        <>
                          <Button size="sm" variant="ghost" onClick={() => startRename(e)}>重命名</Button>
                          {junk ? (
                            <button type="button" className="btn btn-sm btn-danger" onClick={() => setDeleteIds([e.id])}>删除</button>
                          ) : (
                            <Button size="sm" disabled={prepareBusy} onClick={() => void sendToPreview([e])}>整理</Button>
                          )}
                        </>
                      )}
                    </div>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    );
  }

  return (
    <>
      <PageHeader
        title="云盘浏览器"
        meta={data ? `${items.length} 项` : undefined}
        actions={(
          <>
            <Button disabled={!ready || Boolean(error)} onClick={() => setMkdirOpen(true)}>
              <FolderPlus size={14} aria-hidden="true" />新建目录
            </Button>
            <Button disabled={selectedEntries.length === 0} loading={prepareBusy} onClick={() => void sendToPreview(selectedEntries)}>
              送入整理预览{selectedEntries.length > 0 ? ` (${selectedEntries.length})` : ''}
            </Button>
            <button
              type="button"
              className="btn btn-danger"
              disabled={selectedEntries.length === 0}
              onClick={() => setDeleteIds(selectedEntries.map((e) => e.id))}
            >
              清理所选垃圾 ({selectedEntries.length})
            </button>
          </>
        )}
      />

      <div className="split-exp">
        <section className="panel">
          <div className="panel-body" style={{ padding: '0.75rem', gap: '0.25rem' }}>
            {rootsLoading ? (
              [0, 1, 2, 3].map((i) => <Skeleton key={i} style={{ width: '100%', height: '2.5rem' }} />)
            ) : (roots?.items ?? []).map((r) => (
              <button
                key={r.key}
                type="button"
                className={`nav-item${activeKey === r.key ? ' active' : ''}`}
                disabled={!r.configured}
                title={r.configured ? r.ref : '未配置，请到设置 → 存储中填写该目录'}
                style={r.configured ? undefined : { opacity: 0.5, cursor: 'not-allowed' }}
                onClick={() => openRoot(r)}
              >
                <span className="nav-main">
                  <Folder size={15} aria-hidden="true" />
                  <span className="trunc">{r.label}</span>
                </span>
                <span className="badge">{r.configured ? (TAG_LABEL[r.tag] ?? r.tag) : '未配置'}</span>
              </button>
            ))}
            {!rootsLoading && roots && roots.items.some((r) => !r.configured) ? (
              <button type="button" className="btn btn-sm btn-ghost" style={{ marginTop: '0.5rem', justifyContent: 'flex-start' }} onClick={goSettings}>
                <SettingsIcon size={13} aria-hidden="true" />去设置补全目录
              </button>
            ) : null}
          </div>
        </section>

        <section className="panel">
          <div className="panel-head" style={{ flexWrap: 'wrap' }}>
            <div className="panel-title" style={{ minWidth: 0, flexWrap: 'wrap' }}>
              <Button size="sm" variant="ghost" disabled={!canGoUp} onClick={goUp} aria-label="返回上级">
                <ArrowUp size={14} aria-hidden="true" />上级
              </Button>
              <nav aria-label="路径" className="mono t-item" style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '0.125rem', minWidth: 0 }}>
                {crumbs.length === 0 ? <span className="t-meta">未选择目录</span> : crumbs.map((c, i) => {
                  const last = i === crumbs.length - 1;
                  return (
                    <span key={`${c.ref}-${i}`} style={{ display: 'inline-flex', alignItems: 'center', gap: '0.125rem' }}>
                      {i > 0 && !(isPathBackend && i === 1 && crumbs[0]!.label === '/') ? <span style={{ color: 'var(--muted)' }}>/</span> : null}
                      {last ? (
                        <strong>{c.label}</strong>
                      ) : (
                        <button type="button" style={{ color: 'var(--accent)' }} onClick={() => goCrumb(i)}>{c.label}</button>
                      )}
                    </span>
                  );
                })}
              </nav>
              {junkItems.length > 0 ? <span className="badge b-danger">{junkItems.length} 个疑似垃圾</span> : null}
            </div>
            <div className="row-act">
              {junkItems.length > 0 ? (
                <Button size="sm" onClick={selectJunk}>全选疑似垃圾</Button>
              ) : null}
              <Button size="sm" variant="ghost" disabled={!ready || loading} onClick={reload} aria-label="刷新">
                <RefreshCw size={14} aria-hidden="true" />刷新
              </Button>
            </div>
          </div>
          {tableBody}
          {activeRoot && !error && items.length > 0 ? (
            <div className="toolbar" style={{ borderTop: '1px solid var(--line-soft)' }}>
              <span className="t-meta">已选 {selectedEntries.length} / {items.length} 项{junkItems.length > 0 ? ` · 疑似垃圾 ${junkItems.length}` : ''}</span>
            </div>
          ) : null}
        </section>
      </div>

      {mkdirOpen ? (
        <Modal
          title="新建目录"
          onClose={() => { if (!mkdirBusy) setMkdirOpen(false); }}
          footer={(
            <>
              <Button variant="ghost" disabled={mkdirBusy} onClick={() => setMkdirOpen(false)}>取消</Button>
              <Button variant="primary" loading={mkdirBusy} onClick={() => void submitMkdir()}>创建</Button>
            </>
          )}
        >
          <div style={{ display: 'grid', gap: '0.5rem' }}>
            <span className="t-meta">将创建在 <span className="mono">{data?.current || currentRef || '/'}</span> 下</span>
            <input
              className="input"
              autoFocus
              value={mkdirName}
              placeholder="目录名称"
              aria-label="目录名称"
              onChange={(e) => setMkdirName(e.target.value)}
              onKeyDown={(e) => { if (e.key === 'Enter') void submitMkdir(); }}
            />
          </div>
        </Modal>
      ) : null}

      <ConfirmDialog
        open={deleteIds !== null}
        title="确认清理所选条目？"
        description={`将从云盘永久删除 ${deleteIds?.length ?? 0} 项，此操作不可撤销。收件箱与媒体库根目录受保护，不会被删除。`}
        detail={(
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.375rem', maxHeight: '10rem', overflowY: 'auto' }}>
            {deleteNames.map((n, i) => <span key={`${n}-${i}`} className="badge b-danger mono">{n}</span>)}
          </div>
        )}
        confirmLabel="确认清理"
        busy={deleteBusy}
        onCancel={() => { if (!deleteBusy) setDeleteIds(null); }}
        onConfirm={() => void confirmDelete()}
      />
    </>
  );
}
