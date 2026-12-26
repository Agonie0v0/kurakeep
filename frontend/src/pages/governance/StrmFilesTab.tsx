import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  ArrowUp,
  Check,
  Copy,
  Edit3,
  FileCode2,
  FileImage,
  FileText,
  Folder,
  FolderOpen,
  FolderX,
  Link2,
  Pencil,
  Play,
  RefreshCw,
  Save,
  Settings as SettingsIcon,
  Subtitles,
  Trash2,
} from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  Callout,
  ConfirmDialog,
  EmptyState,
  InlineRow,
  Modal,
  Panel,
  SearchInput,
  Skeleton,
  Stack,
  TableWrap,
} from '../../components/ui';
import { api } from '../../lib/api';
import { formatBytes, formatTimestamp } from '../../lib/format';
import type {
  NavPage,
  StrmFileContentResponse,
  StrmFileEntry,
  StrmFilesListResponse,
} from '../../types/api';
import { getErrorMessage } from './shared';

type FileTypeFilter = 'all' | 'strm' | 'subtitle' | 'nfo' | 'image' | 'other';

const TYPE_OPTIONS: ReadonlyArray<{ value: FileTypeFilter; label: string }> = [
  { value: 'all', label: '全部类型' },
  { value: 'strm', label: '仅 .strm' },
  { value: 'subtitle', label: '仅字幕' },
  { value: 'nfo', label: '仅 NFO' },
  { value: 'image', label: '仅图片' },
  { value: 'other', label: '其他文件' },
];

const TEXT_EDITABLE_KINDS = new Set(['strm', 'nfo', 'subtitle']);

function kindLabel(kind: string): string {
  switch (kind) {
    case 'dir':
      return '目录';
    case 'strm':
      return 'STRM';
    case 'subtitle':
      return '字幕';
    case 'nfo':
      return 'NFO';
    case 'image':
      return '图片';
    default:
      return '其他';
  }
}

function kindBadgeVariant(
  kind: string,
): 'brand' | 'ok' | 'info' | 'warn' | 'neutral' {
  switch (kind) {
    case 'strm':
      return 'brand';
    case 'subtitle':
      return 'ok';
    case 'nfo':
      return 'info';
    case 'image':
      return 'warn';
    default:
      return 'neutral';
  }
}

function FileIcon({ entry }: { entry: StrmFileEntry }) {
  if (entry.is_dir || entry.kind === 'dir') {
    return <Folder size={15} className="u-accent" aria-hidden="true" />;
  }
  switch (entry.kind) {
    case 'strm':
      return <Link2 size={15} className="u-accent" aria-hidden="true" />;
    case 'subtitle':
      return <Subtitles size={15} aria-hidden="true" />;
    case 'nfo':
      return <FileCode2 size={15} aria-hidden="true" />;
    case 'image':
      return <FileImage size={15} aria-hidden="true" />;
    default:
      return <FileText size={15} aria-hidden="true" />;
  }
}

function targetKindLabel(targetKind?: string): string {
  switch (targetKind) {
    case 'kurakeep_302':
      return 'KuraKeep 302 直链';
    case 'http_url':
      return 'HTTP/HTTPS 链接';
    case 'local_path':
      return '本地路径';
    default:
      return '未知目标';
  }
}

export interface StrmFilesTabProps {
  onOpenConfig?: () => void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

export function StrmFilesTab({ onOpenConfig, onNavigate }: StrmFilesTabProps) {
  const toast = useToast();

  const [currentPath, setCurrentPath] = useState('');
  const [queryInput, setQueryInput] = useState('');
  const [appliedQuery, setAppliedQuery] = useState('');
  const [typeFilter, setTypeFilter] = useState<FileTypeFilter>('all');

  const [data, setData] = useState<StrmFilesListResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');

  const [selectedPaths, setSelectedPaths] = useState<Set<string>>(() => new Set());
  const selectAllRef = useRef<HTMLInputElement | null>(null);

  // 文件预览/编辑弹窗
  const [viewerOpen, setViewerOpen] = useState(false);
  const [viewerLoading, setViewerLoading] = useState(false);
  const [viewerData, setViewerData] = useState<StrmFileContentResponse | null>(null);
  const [editorText, setEditorText] = useState('');
  const [savingContent, setSavingContent] = useState(false);
  const [testingPlay, setTestingPlay] = useState(false);
  const [testPlaySummary, setTestPlaySummary] = useState<{
    ok: boolean;
    text: string;
  } | null>(null);
  const [copiedTarget, setCopiedTarget] = useState(false);

  // 重命名弹窗
  const [renameTarget, setRenameTarget] = useState<StrmFileEntry | null>(null);
  const [renameValue, setRenameValue] = useState('');
  const [renameCompanions, setRenameCompanions] = useState(true);
  const [renaming, setRenaming] = useState(false);

  // 删除弹窗
  const [deleteTargets, setDeleteTargets] = useState<StrmFileEntry[]>([]);
  const [deleteCompanions, setDeleteCompanions] = useState(true);
  const [deletePruneEmpty, setDeletePruneEmpty] = useState(true);
  const [deleting, setDeleting] = useState(false);

  // 清空空目录确认
  const [pruneConfirmOpen, setPruneConfirmOpen] = useState(false);
  const [pruning, setPruning] = useState(false);

  const loadSeqRef = useRef(0);

  useEffect(() => {
    const t = window.setTimeout(() => setAppliedQuery(queryInput.trim()), 260);
    return () => window.clearTimeout(t);
  }, [queryInput]);

  const loadFiles = useCallback(
    async (pathOverride?: string) => {
      const seq = ++loadSeqRef.current;
      const targetPath = pathOverride !== undefined ? pathOverride : currentPath;
      setLoading(true);
      setError('');
      try {
        const res = await api.listStrmFiles({
          path: targetPath || undefined,
          q: appliedQuery || undefined,
          type: typeFilter !== 'all' ? typeFilter : undefined,
        });
        if (seq !== loadSeqRef.current) return;
        setData(res);
        setSelectedPaths(new Set());
      } catch (err) {
        if (seq !== loadSeqRef.current) return;
        const msg = getErrorMessage(err) ?? '读取本地 STRM 目录失败';
        setError(msg);
        toast.error('读取本地 STRM 目录失败', msg);
      } finally {
        if (seq === loadSeqRef.current) {
          setLoading(false);
        }
      }
    },
    [currentPath, appliedQuery, typeFilter, toast],
  );

  useEffect(() => {
    void loadFiles();
  }, [loadFiles]);

  const items = data?.items ?? [];
  const selectableItems = items;
  const selectedList = useMemo(
    () => selectableItems.filter((it) => selectedPaths.has(it.rel_path)),
    [selectableItems, selectedPaths],
  );
  const allSelected =
    selectableItems.length > 0 && selectedList.length === selectableItems.length;
  const someSelected =
    selectedList.length > 0 && selectedList.length < selectableItems.length;

  useEffect(() => {
    if (selectAllRef.current) {
      selectAllRef.current.indeterminate = someSelected;
    }
  }, [someSelected]);

  const breadcrumbs = useMemo(() => {
    const clean = (data?.current_path || currentPath).replace(/^\/+|\/+$/g, '');
    if (!clean) return [];
    const parts = clean.split('/').filter(Boolean);
    return parts.map((seg, idx) => ({
      label: seg,
      path: parts.slice(0, idx + 1).join('/'),
    }));
  }, [data?.current_path, currentPath]);

  const toggleSelect = (relPath: string) => {
    setSelectedPaths((prev) => {
      const next = new Set(prev);
      if (next.has(relPath)) next.delete(relPath);
      else next.add(relPath);
      return next;
    });
  };

  const toggleSelectAll = () => {
    if (allSelected) {
      setSelectedPaths(new Set());
    } else {
      setSelectedPaths(new Set(selectableItems.map((it) => it.rel_path)));
    }
  };

  const enterDir = (relPath: string) => {
    setQueryInput('');
    setAppliedQuery('');
    setTypeFilter('all');
    setCurrentPath(relPath);
  };

  const openFileViewer = async (entry: StrmFileEntry) => {
    if (entry.is_dir || entry.kind === 'dir') {
      enterDir(entry.rel_path);
      return;
    }
    if (!TEXT_EDITABLE_KINDS.has(entry.kind)) {
      toast.info('该文件类型不支持文本编辑', entry.name);
      return;
    }
    setViewerOpen(true);
    setViewerLoading(true);
    setViewerData(null);
    setEditorText('');
    setTestPlaySummary(null);
    setCopiedTarget(false);
    try {
      const res = await api.readStrmFileContent(entry.rel_path);
      setViewerData(res);
      setEditorText(res.content ?? '');
    } catch (err) {
      toast.error('读取文件内容失败', getErrorMessage(err));
      setViewerOpen(false);
    } finally {
      setViewerLoading(false);
    }
  };

  const handleSaveContent = async () => {
    if (!viewerData || savingContent) return;
    if (viewerData.kind === 'strm' && !editorText.trim()) {
      toast.warning('.strm 内容不能为空');
      return;
    }
    setSavingContent(true);
    try {
      const res = await api.writeStrmFileContent(viewerData.rel_path, editorText);
      setViewerData((prev) =>
        prev
          ? {
              ...prev,
              content: editorText,
              size: res.size,
              mtime: res.mtime,
              target: res.target ?? prev.target,
              target_kind: res.target_kind ?? prev.target_kind,
            }
          : prev,
      );
      toast.success('文件内容已保存', viewerData.name);
      void loadFiles();
    } catch (err) {
      toast.error('保存文件失败', getErrorMessage(err));
    } finally {
      setSavingContent(false);
    }
  };

  const handleTestPlay = async () => {
    if (!viewerData || testingPlay) return;
    const backend = viewerData.backend?.trim();
    const ref = viewerData.ref?.trim();
    const target = (viewerData.target || editorText.trim().split(/\r?\n/)[0] || '').trim();
    if (!backend && !ref && !target) {
      toast.warning('未解析出可测试的播放目标');
      return;
    }
    setTestingPlay(true);
    setTestPlaySummary(null);
    try {
      const req =
        backend && ref
          ? backend === '115'
            ? { backend, pick_code: ref }
            : { backend, cloud_path: ref }
          : { cloud_path: target };
      const res = await api.testStrmPlay(req);
      if (res.ok) {
        const msg = `测播成功${res.target_host ? ` · 目标主机 ${res.target_host}` : ''}${res.elapsed_ms ? ` · ${res.elapsed_ms} ms` : ''}${res.cached ? ' · 命中缓存' : ''}`;
        setTestPlaySummary({ ok: true, text: msg });
        toast.success('STRM 播放链路可用', msg);
      } else {
        const msg = res.error || '测播未通过';
        setTestPlaySummary({ ok: false, text: msg });
        toast.error('STRM 测播失败', msg);
      }
    } catch (err) {
      const msg = getErrorMessage(err) ?? '测播请求失败';
      setTestPlaySummary({ ok: false, text: msg });
      toast.error('STRM 测播失败', msg);
    } finally {
      setTestingPlay(false);
    }
  };

  const handleCopyTarget = async () => {
    const text = (viewerData?.target || editorText.trim()).trim();
    if (!text) return;
    try {
      await navigator.clipboard.writeText(text);
      setCopiedTarget(true);
      window.setTimeout(() => setCopiedTarget(false), 1800);
    } catch {
      toast.warning('复制失败，请手动选中复制');
    }
  };

  const openRenameModal = (entry: StrmFileEntry) => {
    setRenameTarget(entry);
    setRenameValue(entry.name);
    setRenameCompanions(entry.kind === 'strm');
  };

  const handleConfirmRename = async () => {
    if (!renameTarget || renaming) return;
    const nextName = renameValue.trim();
    if (!nextName) {
      toast.warning('请输入新的名称');
      return;
    }
    if (nextName === renameTarget.name) {
      setRenameTarget(null);
      return;
    }
    setRenaming(true);
    try {
      const res = await api.renameStrmFile(
        renameTarget.rel_path,
        nextName,
        renameTarget.kind === 'strm' && renameCompanions,
      );
      const compCount = res.renamed_companions?.length ?? 0;
      toast.success(
        `已重命名为「${nextName}」`,
        compCount > 0 ? `并同步重命名 ${compCount} 个伴生文件` : undefined,
      );
      setRenameTarget(null);
      await loadFiles();
    } catch (err) {
      toast.error('重命名失败', getErrorMessage(err));
    } finally {
      setRenaming(false);
    }
  };

  const openDeleteModal = (entries: StrmFileEntry[]) => {
    if (entries.length === 0) return;
    setDeleteTargets(entries);
    setDeleteCompanions(entries.some((e) => e.kind === 'strm'));
    setDeletePruneEmpty(true);
  };

  const handleConfirmDelete = async () => {
    if (deleteTargets.length === 0 || deleting) return;
    setDeleting(true);
    try {
      const res = await api.deleteStrmFiles({
        paths: deleteTargets.map((e) => e.rel_path),
        delete_companions: deleteCompanions,
        prune_empty_dirs: deletePruneEmpty,
      });
      const details: string[] = [];
      if ((res.companion_deleted ?? 0) > 0) {
        details.push(`连带清理伴生文件 ${res.companion_deleted} 个`);
      }
      if ((res.pruned_dirs?.length ?? 0) > 0) {
        details.push(`清理空目录 ${res.pruned_dirs!.length} 个`);
      }
      if (res.warnings && res.warnings.length > 0) {
        toast.warning(
          `已删除 ${res.deleted_count} 项（存在告警）`,
          res.warnings.slice(0, 2).join('；'),
        );
      } else {
        toast.success(
          `已删除 ${res.deleted_count} 项`,
          details.join(' · ') || undefined,
        );
      }
      setDeleteTargets([]);
      await loadFiles();
    } catch (err) {
      toast.error('删除失败', getErrorMessage(err));
    } finally {
      setDeleting(false);
    }
  };

  const handlePruneEmptyDirs = async () => {
    if (pruning) return;
    setPruning(true);
    try {
      const res = await api.pruneEmptyStrmDirs();
      setPruneConfirmOpen(false);
      if (res.pruned_count > 0) {
        toast.success(`已清理 ${res.pruned_count} 个空目录`);
        await loadFiles('');
        if (currentPath) setCurrentPath('');
      } else {
        toast.info('当前没有空目录需要清理');
      }
    } catch (err) {
      toast.error('清理空目录失败', getErrorMessage(err));
    } finally {
      setPruning(false);
    }
  };

  if (loading && !data) {
    return (
      <div className="stack" data-testid="strm-files-tab">
        <Skeleton size="banner" panel />
        <Skeleton size="tall" panel />
      </div>
    );
  }

  if (data && (!data.output_root || !data.exists)) {
    return (
      <div className="stack" data-testid="strm-files-tab">
        <Panel className="crystal-lens">
          <EmptyState
            icon={<FolderOpen size={20} />}
            title={
              !data.output_root
                ? '尚未配置本地 STRM 输出目录'
                : '本地 STRM 输出目录尚不存在'
            }
            description={
              data.output_root
                ? `当前配置的目录为 ${data.output_root}，请先运行一次 STRM 同步或前往配置页面检查路径。`
                : '请先在「STRM 与 302 配置」中设置本地输出根目录后再管理 STRM 文件。'
            }
            actions={
              onOpenConfig || onNavigate ? (
                <Button
                  size="sm"
                  variant="primary"
                  onClick={() => {
                    if (onOpenConfig) onOpenConfig();
                    else onNavigate?.('strm', 'config');
                  }}
                >
                  <SettingsIcon size={14} aria-hidden="true" />
                  前往 STRM 与 302 配置
                </Button>
              ) : undefined
            }
          />
        </Panel>
      </div>
    );
  }

  const stats = data?.stats;
  const contentDirty =
    viewerData !== null && editorText !== (viewerData.content ?? '');

  return (
    <div className="stack" data-testid="strm-files-tab">
      {/* 顶部概览与工具栏 */}
      <Panel className="crystal-lens">
        <div className="panel-body">
          <div className="u-flex u-between u-items-center u-wrap u-gap-2">
            <InlineRow gap="2" wrap>
              <Badge variant={data?.writable ? 'ok' : 'danger'}>
                {data?.writable ? '目录可写' : '目录只读'}
              </Badge>
              <span className="t-meta mono u-break-all" title={data?.output_root}>
                根目录：{data?.output_root || '—'}
              </span>
              {stats ? (
                <>
                  <Badge variant="brand" className="tnum">
                    .strm {stats.strm_count}
                  </Badge>
                  <Badge className="tnum">字幕 {stats.subtitle_count}</Badge>
                  <Badge className="tnum">NFO {stats.nfo_count}</Badge>
                  <Badge className="tnum">图片 {stats.image_count}</Badge>
                  {stats.total_bytes > 0 ? (
                    <span className="t-meta tnum">{formatBytes(stats.total_bytes)}</span>
                  ) : null}
                </>
              ) : null}
            </InlineRow>

            <InlineRow gap="2" wrap>
              <Button
                size="sm"
                variant="secondary"
                disabled={!data?.writable || pruning}
                onClick={() => setPruneConfirmOpen(true)}
                data-testid="strm-files-prune-empty-btn"
              >
                <FolderX size={13} aria-hidden="true" />
                清理空目录
              </Button>
              <Button
                size="sm"
                loading={loading}
                onClick={() => void loadFiles()}
                data-testid="strm-files-refresh-btn"
              >
                <RefreshCw size={13} aria-hidden="true" />
                刷新
              </Button>
            </InlineRow>
          </div>

          {/* 面包屑 + 搜索与类型筛选 */}
          <div className="u-flex u-between u-items-center u-wrap u-gap-2 u-pt-2 u-border-t">
            <InlineRow gap="1" wrap>
              <Button
                size="xs"
                variant="ghost"
                disabled={!currentPath}
                onClick={() => enterDir(data?.parent_path || '')}
                title="返回上级目录"
              >
                <ArrowUp size={13} aria-hidden="true" />
                上级
              </Button>
              <button
                type="button"
                className={`prism-crumb-pill${!currentPath ? ' is-current' : ''}`}
                onClick={() => enterDir('')}
              >
                STRM 根目录
              </button>
              {breadcrumbs.map((crumb, idx) => {
                const isLast = idx === breadcrumbs.length - 1;
                return (
                  <button
                    key={crumb.path}
                    type="button"
                    className={`prism-crumb-pill${isLast ? ' is-current' : ''}`}
                    onClick={() => enterDir(crumb.path)}
                    title={crumb.path}
                  >
                    / {crumb.label}
                  </button>
                );
              })}
            </InlineRow>

            <InlineRow gap="2" wrap>
              <select
                className="input is-sm"
                aria-label="按文件类型筛选"
                value={typeFilter}
                onChange={(e) => setTypeFilter(e.target.value as FileTypeFilter)}
                data-testid="strm-files-type-filter"
              >
                {TYPE_OPTIONS.map((opt) => (
                  <option key={opt.value} value={opt.value}>
                    {opt.label}
                  </option>
                ))}
              </select>
              <SearchInput
                size="sm"
                placeholder="递归搜索文件名或路径…"
                aria-label="搜索本地 STRM 文件"
                value={queryInput}
                onChange={setQueryInput}
                onClear={() => {
                  setQueryInput('');
                  setAppliedQuery('');
                }}
                data-testid="strm-files-search"
              />
            </InlineRow>
          </div>
        </div>
      </Panel>

      {error ? (
        <Callout tone="danger" title="加载目录失败">
          <span>{error}</span>
        </Callout>
      ) : null}

      {data?.truncated ? (
        <Callout tone="warn" title="搜索结果已截断">
          <span>仅展示前 1000 条匹配记录，请缩小关键词或进入更具体的子目录后检索。</span>
        </Callout>
      ) : null}

      {/* 批量操作条 */}
      {selectedList.length > 0 ? (
        <div className="explorer-batch-bar" style={{ borderRadius: '14px' }}>
          <span className="explorer-batch-meta">
            已选中 <strong>{selectedList.length}</strong> 项
          </span>
          <div className="explorer-batch-actions">
            <Button
              size="sm"
              variant="ghost"
              onClick={() => setSelectedPaths(new Set())}
            >
              取消选择
            </Button>
            <Button
              size="sm"
              variant="danger"
              disabled={!data?.writable}
              onClick={() => openDeleteModal(selectedList)}
              data-testid="strm-files-batch-delete-btn"
            >
              <Trash2 size={13} aria-hidden="true" />
              批量删除 ({selectedList.length})
            </Button>
          </div>
        </div>
      ) : null}

      {/* 文件列表 */}
      <Panel
        className="crystal-lens"
        title={
          data?.search_mode
            ? `筛选 / 搜索结果 (${items.length})`
            : `目录内容 (${items.length})`
        }
      >
        {loading && items.length === 0 ? (
          <div className="panel-body">
            <Skeleton size="lg" />
          </div>
        ) : items.length === 0 ? (
          <EmptyState
            compact
            icon={<FolderOpen size={20} />}
            title={
              appliedQuery || typeFilter !== 'all'
                ? '当前筛选下无匹配文件'
                : '该目录为空'
            }
            description={
              appliedQuery || typeFilter !== 'all'
                ? '可清空搜索词或切换文件类型重试。'
                : '你可以返回上级目录，或在「同步与状态」中触发一次 STRM 同步。'
            }
            actions={
              appliedQuery || typeFilter !== 'all' ? (
                <Button
                  size="sm"
                  onClick={() => {
                    setQueryInput('');
                    setAppliedQuery('');
                    setTypeFilter('all');
                  }}
                >
                  重置筛选
                </Button>
              ) : currentPath ? (
                <Button
                  size="sm"
                  onClick={() => enterDir(data?.parent_path || '')}
                >
                  返回上级
                </Button>
              ) : undefined
            }
          />
        ) : (
          <TableWrap>
            <table className="tbl" data-testid="strm-files-table">
              <thead>
                <tr>
                  <th style={{ width: '2.25rem' }}>
                    <input
                      ref={selectAllRef}
                      type="checkbox"
                      checked={allSelected}
                      aria-label="全选当前列表"
                      onChange={toggleSelectAll}
                    />
                  </th>
                  <th>名称</th>
                  <th>类型</th>
                  <th>大小</th>
                  <th>修改时间</th>
                  <th className="u-right">操作</th>
                </tr>
              </thead>
              <tbody>
                {items.map((entry) => {
                  const checked = selectedPaths.has(entry.rel_path);
                  const isDir = entry.is_dir || entry.kind === 'dir';
                  const editable = !isDir && TEXT_EDITABLE_KINDS.has(entry.kind);
                  return (
                    <tr key={entry.rel_path}>
                      <td>
                        <input
                          type="checkbox"
                          checked={checked}
                          aria-label={`选择 ${entry.name}`}
                          onChange={() => toggleSelect(entry.rel_path)}
                        />
                      </td>
                      <td>
                        <button
                          type="button"
                          className="u-flex u-items-center u-gap-2 u-left"
                          style={{ maxWidth: '100%', textAlign: 'left' }}
                          onClick={() => void openFileViewer(entry)}
                          title={entry.rel_path}
                        >
                          <FileIcon entry={entry} />
                          <span className="u-grid u-min-w-0">
                            <span className="t-item u-break-all">{entry.name}</span>
                            {data?.search_mode && entry.rel_path !== entry.name ? (
                              <span className="t-meta mono u-break-all">
                                {entry.rel_path}
                              </span>
                            ) : null}
                          </span>
                        </button>
                      </td>
                      <td>
                        <Badge variant={kindBadgeVariant(entry.kind)}>
                          {kindLabel(entry.kind)}
                          {isDir && typeof entry.child_count === 'number'
                            ? ` · ${entry.child_count}`
                            : ''}
                        </Badge>
                      </td>
                      <td className="mono t-meta tnum u-nowrap">
                        {isDir ? '—' : formatBytes(entry.size)}
                      </td>
                      <td className="mono t-meta tnum u-nowrap">
                        {entry.mtime > 0 ? formatTimestamp(entry.mtime) : '—'}
                      </td>
                      <td className="u-right u-nowrap">
                        <InlineRow gap="1" justify="end">
                          {isDir ? (
                            <Button
                              size="xs"
                              variant="ghost"
                              onClick={() => enterDir(entry.rel_path)}
                            >
                              <FolderOpen size={12} aria-hidden="true" />
                              打开
                            </Button>
                          ) : editable ? (
                            <Button
                              size="xs"
                              variant="ghost"
                              onClick={() => void openFileViewer(entry)}
                            >
                              <Edit3 size={12} aria-hidden="true" />
                              查看/编辑
                            </Button>
                          ) : null}
                          <Button
                            size="xs"
                            variant="ghost"
                            disabled={!data?.writable}
                            onClick={() => openRenameModal(entry)}
                          >
                            <Pencil size={12} aria-hidden="true" />
                            重命名
                          </Button>
                          <Button
                            size="xs"
                            variant="ghost"
                            className="btn-danger"
                            disabled={!data?.writable}
                            onClick={() => openDeleteModal([entry])}
                          >
                            <Trash2 size={12} aria-hidden="true" />
                            删除
                          </Button>
                        </InlineRow>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </TableWrap>
        )}
      </Panel>

      {/* 查看 / 编辑 STRM / NFO / 字幕内容弹窗 */}
      <Modal
        open={viewerOpen}
        onClose={savingContent ? undefined : () => setViewerOpen(false)}
        title={viewerData ? `${viewerData.name}` : '读取文件…'}
        className="media-modal-medium"
        footer={
          <>
            {viewerData?.kind === 'strm' ? (
              <Button
                variant="secondary"
                loading={testingPlay}
                disabled={viewerLoading || testingPlay}
                onClick={() => void handleTestPlay()}
                data-testid="strm-file-test-play-btn"
              >
                <Play size={13} aria-hidden="true" />
                测试播放链路
              </Button>
            ) : null}
            <Button
              variant="secondary"
              disabled={savingContent}
              onClick={() => setViewerOpen(false)}
            >
              关闭
            </Button>
            <Button
              variant="primary"
              loading={savingContent}
              disabled={viewerLoading || !data?.writable || !contentDirty}
              onClick={() => void handleSaveContent()}
              data-testid="strm-file-save-btn"
            >
              <Save size={13} aria-hidden="true" />
              保存修改
            </Button>
          </>
        }
      >
        {viewerLoading ? (
          <Skeleton size="lg" />
        ) : viewerData ? (
          <Stack gap="3">
            <div className="media-surface-box">
              <InlineRow gap="2" justify="between" wrap>
                <InlineRow gap="2" wrap>
                  <Badge variant={kindBadgeVariant(viewerData.kind)}>
                    {kindLabel(viewerData.kind)}
                  </Badge>
                  {viewerData.kind === 'strm' && viewerData.target_kind ? (
                    <Badge variant="ok">{targetKindLabel(viewerData.target_kind)}</Badge>
                  ) : null}
                  <span className="t-meta tnum">{formatBytes(viewerData.size)}</span>
                </InlineRow>
                {viewerData.kind === 'strm' ? (
                  <Button size="xs" variant="ghost" onClick={() => void handleCopyTarget()}>
                    {copiedTarget ? <Check size={12} /> : <Copy size={12} />}
                    {copiedTarget ? '已复制链接' : '复制指向链接'}
                  </Button>
                ) : null}
              </InlineRow>
              <div className="t-meta mono u-break-all">{viewerData.rel_path}</div>
            </div>

            {testPlaySummary ? (
              <Callout
                tone={testPlaySummary.ok ? 'ok' : 'danger'}
                title={testPlaySummary.ok ? '播放链路测试通过' : '播放链路测试失败'}
              >
                <span>{testPlaySummary.text}</span>
              </Callout>
            ) : null}

            <label className="kk-field">
              <span className="t-label">
                文件内容{!data?.writable ? '（当前目录只读）' : ''}
              </span>
              <textarea
                className="media-subtitle-editor"
                style={{ minHeight: viewerData.kind === 'strm' ? '7rem' : '18rem' }}
                value={editorText}
                readOnly={!data?.writable}
                onChange={(e) => setEditorText(e.target.value)}
                spellCheck={false}
                data-testid="strm-file-editor-textarea"
              />
            </label>
          </Stack>
        ) : null}
      </Modal>

      {/* 重命名弹窗 */}
      <Modal
        open={renameTarget !== null}
        onClose={renaming ? undefined : () => setRenameTarget(null)}
        title={`重命名 · ${renameTarget?.name || ''}`}
        footer={
          <>
            <Button
              variant="secondary"
              disabled={renaming}
              onClick={() => setRenameTarget(null)}
            >
              取消
            </Button>
            <Button
              variant="primary"
              loading={renaming}
              onClick={() => void handleConfirmRename()}
              data-testid="strm-file-rename-confirm"
            >
              确认重命名
            </Button>
          </>
        }
      >
        <Stack gap="3">
          <label className="kk-field">
            <span className="t-label">新名称</span>
            <input
              type="text"
              className="input mono"
              value={renameValue}
              disabled={renaming}
              onChange={(e) => setRenameValue(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && !renaming) void handleConfirmRename();
              }}
            />
          </label>
          {renameTarget?.kind === 'strm' ? (
            <label className="media-check-label">
              <input
                type="checkbox"
                checked={renameCompanions}
                disabled={renaming}
                onChange={(e) => setRenameCompanions(e.target.checked)}
              />
              同步重命名同目录同名伴生文件（.nfo、封面图、字幕）
            </label>
          ) : null}
        </Stack>
      </Modal>

      {/* 删除确认弹窗 */}
      <Modal
        open={deleteTargets.length > 0}
        onClose={deleting ? undefined : () => setDeleteTargets([])}
        title={
          deleteTargets.length === 1
            ? `删除本地文件 · ${deleteTargets[0]!.name}`
            : `批量删除 ${deleteTargets.length} 项本地文件`
        }
        footer={
          <>
            <Button
              variant="secondary"
              disabled={deleting}
              onClick={() => setDeleteTargets([])}
            >
              取消
            </Button>
            <Button
              variant="danger"
              loading={deleting}
              onClick={() => void handleConfirmDelete()}
              data-testid="strm-file-delete-confirm"
            >
              确认删除
            </Button>
          </>
        }
      >
        <Stack gap="3">
          <p className="t-meta u-m-0">
            此操作仅删除本地 STRM 输出目录中的对应文件/文件夹，不会影响云盘原始视频文件。
          </p>
          <div className="media-surface-box mono t-meta">
            {deleteTargets.slice(0, 6).map((e) => (
              <div key={e.rel_path} className="u-break-all">
                • {e.rel_path}
              </div>
            ))}
            {deleteTargets.length > 6 ? (
              <div>… 等共 {deleteTargets.length} 项</div>
            ) : null}
          </div>
          {deleteTargets.some((e) => e.kind === 'strm') ? (
            <label className="media-check-label">
              <input
                type="checkbox"
                checked={deleteCompanions}
                disabled={deleting}
                onChange={(e) => setDeleteCompanions(e.target.checked)}
              />
              同时清理同名伴生 .nfo、封面图与字幕文件
            </label>
          ) : null}
          <label className="media-check-label">
            <input
              type="checkbox"
              checked={deletePruneEmpty}
              disabled={deleting}
              onChange={(e) => setDeletePruneEmpty(e.target.checked)}
            />
            删除后自动清理变空的子目录
          </label>
        </Stack>
      </Modal>

      {/* 一键清理空目录确认 */}
      <ConfirmDialog
        open={pruneConfirmOpen}
        title="清理本地 STRM 空目录"
        tone="warning"
        confirmLabel="开始清理"
        busyLabel="正在清理…"
        busy={pruning}
        description="将递归移除 STRM 输出目录下所有不含任何文件的空子目录（不会删除根目录本身）。"
        onCancel={() => {
          if (!pruning) setPruneConfirmOpen(false);
        }}
        onConfirm={() => void handlePruneEmptyDirs()}
      />
    </div>
  );
}
