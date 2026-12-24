import { useCallback, useEffect, useState, type FormEvent } from 'react';
import {
  AlertTriangle,
  Check,
  FolderOpen,
  FolderPlus,
  HardDrive,
  Pencil,
  RefreshCw,
  ScanSearch,
  Trash2,
  Unlink,
} from 'lucide-react';
import { DirPickerDialog } from '../../components/DirPickerDialog';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  Callout,
  ConfirmDialog,
  EmptyState,
  InlineRow,
  Modal,
  Skeleton,
  Toggle,
} from '../../components/ui';
import { ApiError, api, type MediaRootDeletePreview } from '../../lib/api';
import { useCategories } from '../../lib/categories';
import { onConfigUpdated } from '../../lib/configSync';
import { formatBytes, formatTimestamp } from '../../lib/format';
import type {
  BackendType,
  MediaRoot,
  MediaScanResult,
  OrganizeMode,
} from '../../types/api';

const BACKEND_OPTIONS: ReadonlyArray<{ value: BackendType; label: string }> = [
  { value: '115', label: '115 网盘' },
  { value: 'cd2', label: 'CloudDrive2 (cd2)' },
  { value: 'local', label: '本地 / 挂载目录 (local)' },
];

const KIND_OPTIONS = [
  ['library', '媒体库 (library)'],
  ['inbox', '收件箱 (inbox)'],
  ['mixed', '混合目录 (mixed)'],
] as const;

const MODE_OPTIONS: ReadonlyArray<{ value: OrganizeMode; label: string }> = [
  { value: 'move', label: '移动 (move)' },
  { value: 'copy', label: '复制 (copy)' },
  { value: 'hardlink', label: '硬链接 (hardlink)' },
  { value: 'symlink', label: '软链接 (symlink)' },
  { value: 'inplace', label: '原地重命名 (inplace)' },
  { value: 'reorganize', label: '重新整理 (reorganize)' },
];

function rootStatusBadge(status: string) {
  switch (status) {
    case 'online':
      return <Badge variant="ok">在线</Badge>;
    case 'offline':
      return <Badge variant="danger">离线</Badge>;
    case 'error':
      return <Badge variant="warn">异常</Badge>;
    default:
      return <Badge>{status || '未知'}</Badge>;
  }
}

export interface LibraryRootsViewProps {
  onCountTextChange?: (text: string) => void;
  onRootsChanged?: () => void;
}

export function LibraryRootsView({
  onCountTextChange,
  onRootsChanged,
}: LibraryRootsViewProps) {
  const toast = useToast();
  const { categories, getMeta } = useCategories();

  const [roots, setRoots] = useState<MediaRoot[]>([]);
  const [loading, setLoading] = useState(true);
  const [scanningId, setScanningId] = useState<number | null>(null);
  const [lastScanResult, setLastScanResult] = useState<MediaScanResult | null>(null);
  const [pendingClaim, setPendingClaim] = useState<{
    root: MediaRoot;
    claim: NonNullable<MediaScanResult['claim_required']>;
  } | null>(null);

  // 新增 / 编辑弹窗
  const [activeBackend, setActiveBackend] = useState<string>('');
  const [formOpen, setFormOpen] = useState(false);
  const [editingRoot, setEditingRoot] = useState<MediaRoot | null>(null);
  const [name, setName] = useState('');
  const [backend, setBackend] = useState<string>('115');
  const [rootKind, setRootKind] = useState<string>('library');
  const [categoryId, setCategoryId] = useState<string>('jav');
  const [rootPath, setRootPath] = useState('');
  const [organizeMode, setOrganizeMode] = useState<string>('move');
  const [watchEnabled, setWatchEnabled] = useState(false);
  const [watchIntervalInput, setWatchIntervalInput] = useState<string>('300');
  const [saving, setSaving] = useState(false);
  const [dirPickerOpen, setDirPickerOpen] = useState(false);

  // 安全移除弹窗状态
  const [removeIndexTarget, setRemoveIndexTarget] = useState<MediaRoot | null>(null);
  const [deleteIndexItems, setDeleteIndexItems] = useState(true);
  const [removingIndex, setRemovingIndex] = useState(false);

  const [destroyTarget, setDestroyTarget] = useState<MediaRoot | null>(null);
  const [destroyConfirmText, setDestroyConfirmText] = useState('');
  const [destroying, setDestroying] = useState(false);
  const [destroyPreview, setDestroyPreview] = useState<MediaRootDeletePreview | null>(null);
  const [destroyPreviewLoading, setDestroyPreviewLoading] = useState(false);
  const [destroyPreviewError, setDestroyPreviewError] = useState('');

  const loadRoots = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.listMediaRoots();
      setRoots(res.items ?? []);
    } catch (err) {
      toast.error('读取索引目录失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void loadRoots();
  }, [loadRoots]);

  useEffect(() => {
    let cancelled = false;
    const syncActiveBackend = () => {
      void api
        .getStatus()
        .then((st) => {
          if (!cancelled && st.backend) {
            setActiveBackend(st.backend);
          }
        })
        .catch(() => {});
    };
    syncActiveBackend();
    const unsubscribe = onConfigUpdated(() => {
      syncActiveBackend();
    });
    return () => {
      cancelled = true;
      unsubscribe();
    };
  }, []);

  useEffect(() => {
    if (!onCountTextChange) return;
    if (loading) onCountTextChange('读取中…');
    else onCountTextChange(`${roots.length} 个索引目录`);
  }, [loading, roots.length, onCountTextChange]);

  const parseWatchIntervalSec = (raw: string): number => {
    const trimmed = raw.trim();
    if (!trimmed) return 300;
    const n = Number(trimmed);
    if (!Number.isFinite(n) || n <= 0) return 300;
    return Math.max(30, Math.round(n));
  };

  const resolveDefaultBackend = (): string => {
    if (activeBackend === '115' || activeBackend === 'cd2' || activeBackend === 'local') {
      return activeBackend;
    }
    const existing = roots[0]?.backend;
    if (existing === '115' || existing === 'cd2' || existing === 'local') {
      return existing;
    }
    return '115';
  };

  const openAddModal = () => {
    setEditingRoot(null);
    setName('');
    setBackend(resolveDefaultBackend());
    setRootKind('library');
    setCategoryId(categories[0]?.id || 'jav');
    setRootPath('');
    setOrganizeMode('move');
    setWatchEnabled(false);
    setWatchIntervalInput('300');
    setFormOpen(true);
  };

  const openEditModal = (r: MediaRoot) => {
    setEditingRoot(r);
    setName(r.name);
    setBackend(r.backend);
    setRootKind(r.root_kind);
    setCategoryId(r.category_id ?? '');
    setRootPath(r.root_path);
    setOrganizeMode(r.organize_mode || 'move');
    setWatchEnabled(Boolean(r.watch_enabled));
    setWatchIntervalInput(String(r.watch_interval_sec || 300));
    setFormOpen(true);
  };

  const closeFormModal = () => {
    setFormOpen(false);
    setEditingRoot(null);
  };

  const handleSaveRoot = async (e: FormEvent) => {
    e.preventDefault();
    if (!rootPath.trim()) {
      toast.warning('请填写目录路径或 115 目录 ID');
      return;
    }
    const resolvedInterval = parseWatchIntervalSec(watchIntervalInput);
    setWatchIntervalInput(String(resolvedInterval));
    setSaving(true);
    try {
      const payload = {
        name: name.trim() || rootPath.trim(),
        category_id: categoryId,
        backend,
        root_kind: rootKind,
        root_path: rootPath.trim(),
        organize_mode: organizeMode,
        watch_enabled: watchEnabled,
        watch_interval_sec: resolvedInterval,
      };
      if (editingRoot) {
        await api.updateMediaRoot(editingRoot.id, payload);
        if (lastScanResult?.root_id === editingRoot.id && (rootPath.trim() !== editingRoot.root_path || backend !== editingRoot.backend)) {
          setLastScanResult(null);
        }
        toast.success(`已更新索引目录「${payload.name}」`);
      } else {
        await api.createMediaRoot(payload);
        toast.success(`已添加索引目录「${payload.name}」`);
      }
      closeFormModal();
      await loadRoots();
      onRootsChanged?.();
    } catch (err) {
      toast.error('保存索引目录失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  };

  const handleScanRoot = async (r: MediaRoot, claim?: MediaScanResult['claim_required']) => {
    setScanningId(r.id);
    try {
      const res = await api.scanMediaRoot(r.id, claim);
      if (res.claim_required) {
        setPendingClaim({ root: r, claim: res.claim_required });
        return;
      }
      setLastScanResult(res);
      if (res.errors?.length) {
        toast.warning(`扫描「${r.name}」发现 ${res.errors.length} 项异常`, res.errors[0]);
      } else {
        toast.success(
          `扫描完成：${r.name}`,
          `发现 ${res.discovered_dirs} 目录 · 新增 ${res.created_items} · 更新 ${res.updated_items} · 跳过 ${res.skipped_unchanged}`,
        );
      }
      await loadRoots();
      onRootsChanged?.();
    } catch (err) {
      toast.error(`扫描「${r.name}」失败`, err instanceof Error ? err.message : undefined);
      await loadRoots();
    } finally {
      setScanningId(null);
    }
  };

  const handleConfirmRemoveIndexOnly = async () => {
    if (!removeIndexTarget) return;
    setRemovingIndex(true);
    try {
      await api.deleteMediaRoot(removeIndexTarget.id, {
        delete_files: false,
        delete_index_items: deleteIndexItems,
        confirm: false,
      });
      toast.success(
        `已仅移除索引「${removeIndexTarget.name}」`,
        '磁盘/云盘原始媒体文件未做任何修改',
      );
      setRemoveIndexTarget(null);
      await loadRoots();
      onRootsChanged?.();
    } catch (err) {
      toast.error('移除索引失败', err instanceof Error ? err.message : undefined);
    } finally {
      setRemovingIndex(false);
    }
  };

  const loadDestroyPreview = useCallback(async (r: MediaRoot) => {
    setDestroyPreview(null);
    setDestroyPreviewError('');
    setDestroyPreviewLoading(true);
    try {
      const preview = await api.prepareDeleteMediaRoot(r.id);
      setDestroyPreview(preview);
    } catch (err) {
      setDestroyPreviewError(err instanceof Error ? err.message : '读取删除预览失败');
    } finally {
      setDestroyPreviewLoading(false);
    }
  }, []);

  const openDestroyModal = (r: MediaRoot) => {
    setDestroyConfirmText('');
    setDestroyTarget(r);
    void loadDestroyPreview(r);
  };

  const handleConfirmDestroyFiles = async () => {
    if (!destroyTarget || !destroyPreview) return;
    setDestroying(true);
    try {
      await api.deleteMediaRoot(destroyTarget.id, {
        delete_files: true,
        delete_index_items: true,
        confirm: true,
        confirm_storage_scope: destroyPreview.confirm_storage_scope,
        confirm_root_path: destroyPreview.confirm_root_path,
        confirm_manifest_version: destroyPreview.confirm_manifest_version,
      });
      toast.success(`已删除索引与关联文件「${destroyTarget.name}」`);
      setDestroyTarget(null);
      setDestroyConfirmText('');
      setDestroyPreview(null);
      await loadRoots();
      onRootsChanged?.();
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        toast.error('删除确认已过期或存在冲突', err.message);
        void loadDestroyPreview(destroyTarget);
        void loadRoots();
      } else {
        toast.error('删除索引与文件失败', err instanceof Error ? err.message : undefined);
      }
    } finally {
      setDestroying(false);
    }
  };

  const destroyUnlocked =
    destroyTarget !== null &&
    destroyPreview !== null &&
    !destroyPreviewLoading &&
    !destroyPreview.exceeds_budget &&
    (destroyConfirmText.trim() === destroyTarget.name.trim() ||
      destroyConfirmText.trim().toUpperCase() === 'DELETE');

  return (
    <div data-testid="media-roots-view">
      {/* 顶部工具栏 */}
      <div className="emby-toolbar">
        <InlineRow gap="2" wrap>
          <Button
            size="sm"
            variant="primary"
            onClick={openAddModal}
            data-testid="media-roots-add-btn"
          >
            <FolderPlus size={14} aria-hidden="true" />
            添加索引目录
          </Button>
          <Button size="sm" onClick={() => void loadRoots()} disabled={loading}>
            <RefreshCw className={loading ? 'kk-spin' : undefined} size={13} aria-hidden="true" />
            刷新列表
          </Button>
        </InlineRow>
        <span className="t-meta">
          支持 115 / CD2 / 本地目录增量扫描；离线目录不会清空已有索引。
        </span>
      </div>

      {lastScanResult ? (
        <div className="library-filters">
          <Callout
            tone={lastScanResult.offline ? 'danger' : lastScanResult.errors?.length ? 'warn' : 'ok'}
            title={
              lastScanResult.offline
                ? `目录 #${lastScanResult.root_id} 当前离线`
                : `目录 #${lastScanResult.root_id} 增量扫描完成`
            }
          >
            {lastScanResult.offline ? (
              <span>{lastScanResult.offline_reason || '存储不可达，已保留既有索引。'}</span>
            ) : (
              <span className="tnum">
                发现目录 {lastScanResult.discovered_dirs} · 新增 {lastScanResult.created_items} · 更新{' '}
                {lastScanResult.updated_items} · 跳过未变更 {lastScanResult.skipped_unchanged} · 当前索引共{' '}
                {lastScanResult.total_items} 部 ({formatBytes(lastScanResult.total_bytes)})
                {lastScanResult.errors?.map((message, index) => (
                  <span key={index}><br />{message}</span>
                ))}
              </span>
            )}
          </Callout>
        </div>
      ) : null}

      {loading ? (
        <div className="media-roots-grid">
          {[0, 1, 2].map((i) => (
            <div key={i} className="media-root-card">
              <Skeleton size="row-lg" />
              <Skeleton size="row" />
            </div>
          ))}
        </div>
      ) : roots.length === 0 ? (
        <div className="panel-body">
          <EmptyState
            icon={<HardDrive size={20} />}
            title="尚未配置索引目录"
            description="添加 115、CloudDrive2 或本地目录，然后扫描影片。"
            actions={
              <Button size="sm" variant="primary" onClick={openAddModal}>
                <FolderPlus size={14} aria-hidden="true" />
                添加索引目录
              </Button>
            }
          />
        </div>
      ) : (
        <div className="media-roots-grid" data-testid="media-roots-grid">
          {roots.map((r) => {
            const cat = getMeta(r.category_id);
            const isScanning = scanningId === r.id;
            return (
              <div className="media-root-card crystal-lens" key={r.id} data-testid={`media-root-card-${r.id}`}>
                <div className="u-flex u-between u-items-start u-gap-2">
                  <div className="u-min-w-0">
                    <div className="t-section trunc" title={r.name}>
                      {r.name}
                    </div>
                    <div className="t-meta mono u-break-all">{r.root_path}</div>
                  </div>
                  {rootStatusBadge(r.status)}
                </div>

                <InlineRow gap="1" wrap>
                  <Badge variant="brand">{r.backend.toUpperCase()}</Badge>
                  <Badge>{r.root_kind}</Badge>
                  {r.category_id ? <Badge>{cat.name}</Badge> : null}
                  <Badge>{r.organize_mode || 'move'}</Badge>
                  {r.watch_enabled ? (
                    <Badge variant="ok">轮询 {r.watch_interval_sec}s</Badge>
                  ) : null}
                </InlineRow>

                {r.status === 'offline' && r.offline_reason ? (
                  <Callout tone="danger" icon={<AlertTriangle size={14} />}>
                    {r.offline_reason}
                  </Callout>
                ) : null}

                <div className="media-root-meta-grid">
                  <div>
                    <span className="t-label">索引影片：</span>
                    <strong className="tnum">{r.item_count} 部</strong>
                  </div>
                  <div>
                    <span className="t-label">总体积：</span>
                    <strong className="tnum">
                      {r.total_bytes > 0 ? formatBytes(r.total_bytes) : '—'}
                    </strong>
                  </div>
                  <div style={{ gridColumn: '1 / -1' }}>
                    <span className="t-label">上次扫描：</span>
                    <span className="mono tnum">
                      {r.last_scanned_at > 0 ? formatTimestamp(r.last_scanned_at) : '尚未扫描'}
                    </span>
                  </div>
                </div>

                <InlineRow justify="between" wrap gap="2">
                  <InlineRow gap="2">
                    <Button
                      size="sm"
                      variant="primary"
                      loading={isScanning}
                      disabled={scanningId !== null}
                      onClick={() => void handleScanRoot(r)}
                      data-testid={`media-root-scan-${r.id}`}
                    >
                      <ScanSearch size={13} aria-hidden="true" />
                      增量扫描
                    </Button>
                    <Button
                      size="sm"
                      onClick={() => openEditModal(r)}
                      data-testid={`media-root-edit-${r.id}`}
                    >
                      <Pencil size={13} aria-hidden="true" />
                      编辑
                    </Button>
                  </InlineRow>

                  <InlineRow gap="2">
                    <Button
                      size="sm"
                      onClick={() => {
                        setDeleteIndexItems(true);
                        setRemoveIndexTarget(r);
                      }}
                      data-testid={`media-root-remove-index-${r.id}`}
                    >
                      <Unlink size={13} aria-hidden="true" />
                      仅移除索引
                    </Button>
                    <Button
                      size="sm"
                      variant="danger"
                      onClick={() => openDestroyModal(r)}
                      data-testid={`media-root-delete-files-${r.id}`}
                    >
                      <Trash2 size={13} aria-hidden="true" />
                      删除索引与文件
                    </Button>
                  </InlineRow>
                </InlineRow>
              </div>
            );
          })}
        </div>
      )}

      {/* 添加 / 编辑索引目录弹窗 */}
      <Modal
        open={formOpen}
        onClose={saving ? undefined : closeFormModal}
        title={editingRoot ? `编辑索引目录 · ${editingRoot.name}` : '添加索引目录'}
        className="media-modal-medium"
        footer={
          <>
            <Button variant="secondary" onClick={closeFormModal} disabled={saving}>
              取消
            </Button>
            <Button
              variant="primary"
              loading={saving}
              onClick={(e) => void handleSaveRoot(e)}
              data-testid="media-root-save-btn"
            >
              <Check size={14} aria-hidden="true" />
              保存
            </Button>
          </>
        }
      >
        <form className="u-grid u-gap-3" onSubmit={(e) => void handleSaveRoot(e)}>
          <div className="media-field-grid">
            <div className="media-field-row">
              <label className="t-label" htmlFor="root-name">
                目录名称
              </label>
              <input
                id="root-name"
                className="input is-sm"
                placeholder="例如：115 日区主库"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </div>

            <div className="media-field-row">
              <label className="t-label" htmlFor="root-backend">
                存储后端
              </label>
              <select
                id="root-backend"
                className="input is-sm"
                value={backend}
                onChange={(e) => setBackend(e.target.value)}
              >
                {BACKEND_OPTIONS.map((opt) => (
                  <option key={opt.value} value={opt.value}>
                    {opt.label}
                  </option>
                ))}
              </select>
            </div>

            <div className="media-field-row">
              <label className="t-label" htmlFor="root-kind">
                目录用途
              </label>
              <select
                id="root-kind"
                className="input is-sm"
                value={rootKind}
                onChange={(e) => setRootKind(e.target.value)}
              >
                {KIND_OPTIONS.map(([val, lbl]) => (
                  <option key={val} value={val}>
                    {lbl}
                  </option>
                ))}
              </select>
            </div>

            <div className="media-field-row">
              <label className="t-label" htmlFor="root-category">
                关联分类
              </label>
              <select
                id="root-category"
                className="input is-sm"
                value={categoryId}
                onChange={(e) => setCategoryId(e.target.value)}
              >
                <option value="">通用 / 不限</option>
                {categories.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.name} ({c.id})
                  </option>
                ))}
              </select>
            </div>

            <div className="media-field-row is-span-2">
              <label className="t-label" htmlFor="root-path">
                目录路径 / 115 CID *
              </label>
              <InlineRow gap="2">
                <input
                  id="root-path"
                  className="input is-sm mono u-flex-1"
                  required
                  placeholder={
                    backend === 'local'
                      ? '例如：/media/jav 或 D:\\Media\\JAV'
                      : backend === '115'
                        ? '输入 115 目录 CID 或 /路径'
                        : '输入 CD2 路径，如 /115/JAV'
                  }
                  value={rootPath}
                  onChange={(e) => setRootPath(e.target.value)}
                />
                {backend === '115' || backend === 'cd2' || backend === 'local' ? (
                  <Button size="sm" onClick={() => setDirPickerOpen(true)}>
                    <FolderOpen size={13} aria-hidden="true" />
                    浏览选择
                  </Button>
                ) : null}
              </InlineRow>
            </div>

            <div className="media-field-row">
              <label className="t-label" htmlFor="root-org-mode">
                默认整理模式
              </label>
              <select
                id="root-org-mode"
                className="input is-sm"
                value={organizeMode}
                onChange={(e) => setOrganizeMode(e.target.value)}
              >
                {MODE_OPTIONS.map((opt) => (
                  <option key={opt.value} value={opt.value}>
                    {opt.label}
                  </option>
                ))}
              </select>
            </div>

            <div className="media-field-row">
              <label className="t-label" htmlFor="root-watch-sec">
                自动监控间隔（秒）
              </label>
              <input
                id="root-watch-sec"
                type="number"
                min={30}
                className="input is-sm tnum"
                value={watchIntervalInput}
                onChange={(e) => setWatchIntervalInput(e.target.value)}
                onBlur={() => setWatchIntervalInput(String(parseWatchIntervalSec(watchIntervalInput)))}
              />
            </div>

            <div className="media-field-row is-span-2">
              <Toggle
                checked={watchEnabled}
                onChange={setWatchEnabled}
                label="启用目录定时增量扫描"
                description="按设定间隔自动检查新入库或变动目录"
              />
            </div>
          </div>
          {editingRoot &&
          (rootPath.trim() !== editingRoot.root_path || backend !== editingRoot.backend) ? (
            <Callout tone="warn" icon={<AlertTriangle size={15} />} title="路径或存储后端已变更">
              保存后将重置该目录的扫描状态、解绑原路径下的旧索引归属，并立即停止轮询原路径。
            </Callout>
          ) : null}
        </form>
      </Modal>

      <DirPickerDialog
        open={dirPickerOpen}
        title={
          backend === 'local'
            ? '选择本地目录'
            : backend === '115'
              ? '选择 115 目录'
              : '选择云盘目录'
        }
        backend={backend}
        initialRef={rootPath}
        onClose={() => setDirPickerOpen(false)}
        onSelect={(ref) => setRootPath(ref)}
      />

      <ConfirmDialog
        open={pendingClaim !== null}
        title="确认旧索引对应的原始存储"
        tone="warning"
        description="部分旧记录缺少存储或文件身份。请核对目录里的文件仍是原件。确认后将以当前内容建立校验记录，后续重整和删除会以此为准。"
        detail={pendingClaim && (
          <div>
            <div>存储实例 {pendingClaim.claim.confirm_storage_scope}</div>
            <div>原始路径 {pendingClaim.claim.confirm_root_path}</div>
          </div>
        )}
        confirmLabel="已核对原件，开始扫描"
        onCancel={() => setPendingClaim(null)}
        onConfirm={() => {
          if (pendingClaim) void handleScanRoot(pendingClaim.root, pendingClaim.claim);
          setPendingClaim(null);
        }}
      />

      {/* 安全确认 1：仅移除索引（绝不触碰磁盘/云盘文件） */}
      <ConfirmDialog
        open={removeIndexTarget !== null}
        title="仅移除索引（不删除任何媒体文件）？"
        tone="warning"
        description={`确定将「${removeIndexTarget?.name ?? ''}」从索引目录移除吗？磁盘或云盘上的原始文件将 100% 保留不受影响。`}
        detail={
          <label className="media-check-label u-mt-2">
            <input
              type="checkbox"
              checked={deleteIndexItems}
              onChange={(e) => setDeleteIndexItems(e.target.checked)}
            />
            同时清理数据库内属于该目录的索引条目（仅清理数据库记录，不删除实际文件）
          </label>
        }
        confirmLabel="确认仅移除索引"
        busy={removingIndex}
        onCancel={() => setRemoveIndexTarget(null)}
        onConfirm={() => void handleConfirmRemoveIndexOnly()}
      />

      {/* 安全确认 2：危险操作 —— 删除索引与已索引文件（必须二次输入确认） */}
      <Modal
        open={destroyTarget !== null}
        onClose={destroying ? undefined : () => setDestroyTarget(null)}
        title="高危操作：删除索引与已索引文件"
        className="confirm-dialog"
        footer={
          <>
            <Button
              variant="secondary"
              disabled={destroying}
              onClick={() => setDestroyTarget(null)}
            >
              取消
            </Button>
            <Button
              variant="danger"
              loading={destroying}
              disabled={!destroyUnlocked}
              onClick={() => void handleConfirmDestroyFiles()}
              data-testid="media-root-confirm-destroy"
            >
              确认永久删除索引与已索引文件
            </Button>
          </>
        }
      >
        {destroyTarget ? (
          <div className="u-grid u-gap-3">
            <Callout
              tone="danger"
              icon={<AlertTriangle size={16} />}
              title="警告：此操作将不可逆地删除已索引媒体文件与追踪资产！"
            >
              将仅删除路径 <code className="mono">{destroyTarget.root_path}</code>{' '}
              下由 KuraKeep 索引追踪且内容未变更的媒体文件与关联资产（NFO、海报、字幕等），并安全清理因此变空的子目录与数据库索引记录；未纳入索引的文件、内容已修改的文件以及回收站目录（含{' '}
              <code className="mono">.kurakeep_recycle</code> 与自定义回收目录）将被保留。
            </Callout>
            {destroyPreviewLoading ? (
              <Skeleton size="row-lg" />
            ) : destroyPreviewError ? (
              <Callout tone="danger" title="无法获取删除清单预览">
                <div className="u-grid u-gap-2">
                  <span>{destroyPreviewError}</span>
                  <div>
                    <Button size="sm" onClick={() => void loadDestroyPreview(destroyTarget)}>
                      重新获取预览
                    </Button>
                  </div>
                </div>
              </Callout>
            ) : destroyPreview ? (
              <div className="media-trace-detail u-grid u-gap-1">
                <div>
                  <span className="t-label">存储实例：</span>
                  <span className="mono u-break-all">{destroyPreview.confirm_storage_scope}</span>
                </div>
                <div>
                  <span className="t-label">确认路径：</span>
                  <span className="mono u-break-all">{destroyPreview.confirm_root_path}</span>
                </div>
                <div>
                  <span className="t-label">清单版本：</span>
                  <span className="mono u-break-all">{destroyPreview.confirm_manifest_version}</span>
                </div>
                <div className="tnum">
                  <span className="t-label">预计操作：</span>
                  {destroyPreview.item_count} 条索引 · {destroyPreview.tracked_file_count} 个已追踪文件 ·{' '}
                  {destroyPreview.candidate_dir_count} 个候选空目录（共 {destroyPreview.ops_needed} 次操作
                  {destroyPreview.max_ops_per_run > 0 ? ` / 上限 ${destroyPreview.max_ops_per_run}` : ''}）
                </div>
                {destroyPreview.exceeds_budget ? (
                  <Callout tone="warn" title="操作次数超出单次上限">
                    本次删除需要 {destroyPreview.ops_needed} 次操作，超出单次操作上限 {destroyPreview.max_ops_per_run}
                    ，请先在设置中调高上限或先拆批清理部分条目后再重试。
                  </Callout>
                ) : null}
              </div>
            ) : null}
            <div className="u-grid u-gap-1">
              <label className="t-meta" htmlFor="destroy-root-confirm">
                请输入目录名称 <strong className="mono">{destroyTarget.name}</strong> 或输入{' '}
                <strong className="mono">DELETE</strong> 以解锁确认按钮：
              </label>
              <input
                id="destroy-root-confirm"
                className="input is-sm mono"
                value={destroyConfirmText}
                onChange={(e) => setDestroyConfirmText(e.target.value)}
                placeholder={destroyTarget.name}
                data-testid="media-root-destroy-input"
              />
            </div>
          </div>
        ) : null}
      </Modal>
    </div>
  );
}
