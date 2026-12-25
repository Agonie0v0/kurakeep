import { useCallback, useEffect, useRef, useState } from 'react';
import {
  ArrowLeft,
  Check,
  ChevronRight,
  Folder,
  FolderOpen,
  FolderPlus,
  HardDrive,
} from 'lucide-react';
import { api } from '../lib/api';
import type { LocalDirEntry } from '../types/api';
import { useToast } from './Toast';
import { Button, InlineRow, Modal, Skeleton, Stack } from './ui';

export interface LocalDirPickerDialogProps {
  open: boolean;
  title?: string;
  initialPath?: string;
  allowCreate?: boolean;
  onClose: () => void;
  onSelect: (path: string) => void;
}

export function LocalDirPickerDialog({
  open,
  title = '选择本地目录',
  initialPath = '',
  allowCreate = true,
  onClose,
  onSelect,
}: LocalDirPickerDialogProps) {
  const toast = useToast();
  const [currentPath, setCurrentPath] = useState('');
  const [parentPath, setParentPath] = useState('');
  const [isRoot, setIsRoot] = useState(true);
  const [canSelect, setCanSelect] = useState(false);
  const [selectDisabledReason, setSelectDisabledReason] = useState('');
  const [canMkdir, setCanMkdir] = useState(false);
  const [fallbackFrom, setFallbackFrom] = useState('');
  const [manualInput, setManualInput] = useState(initialPath);
  const [items, setItems] = useState<LocalDirEntry[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  const [createOpen, setCreateOpen] = useState(false);
  const [newFolderName, setNewFolderName] = useState('');
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState('');

  const reqSeqRef = useRef(0);
  const createInputRef = useRef<HTMLInputElement>(null);

  const loadDir = useCallback(
    async (dirPath: string, opts?: { fallback?: boolean }) => {
      const seq = ++reqSeqRef.current;
      setLoading(true);
      setError('');
      setCreateError('');
      try {
        const data = await api.listLocalDirs(dirPath, opts);
        if (seq !== reqSeqRef.current) return;
        const nextCurrent = data.current ?? '';
        setCurrentPath(nextCurrent);
        setParentPath(data.parent ?? '');
        setIsRoot(Boolean(data.is_root));
        setCanSelect(Boolean(data.can_select));
        setSelectDisabledReason(data.select_disabled_reason ?? '');
        setCanMkdir(Boolean(data.can_mkdir));
        setFallbackFrom(data.fallback_from ?? '');
        setManualInput(nextCurrent);
        setItems(Array.isArray(data.items) ? data.items : []);
        if (!data.can_mkdir) {
          setCreateOpen(false);
          setNewFolderName('');
        }
      } catch (err) {
        if (seq !== reqSeqRef.current) return;
        setError(err instanceof Error ? err.message : '加载本地目录失败');
        setManualInput(dirPath);
        setFallbackFrom('');
        setItems(null);
      } finally {
        if (seq === reqSeqRef.current) {
          setLoading(false);
        }
      }
    },
    [],
  );

  useEffect(() => {
    if (!open) return;
    const startPath = initialPath.trim();
    setCurrentPath('');
    setParentPath('');
    setIsRoot(true);
    setCanSelect(false);
    setSelectDisabledReason('');
    setCanMkdir(false);
    setFallbackFrom('');
    setManualInput(startPath);
    setItems(null);
    setError('');
    setCreateOpen(false);
    setNewFolderName('');
    setCreating(false);
    setCreateError('');
    void loadDir(startPath, { fallback: true });
    return () => {
      reqSeqRef.current += 1;
    };
  }, [open, initialPath, loadDir]);

  useEffect(() => {
    if (createOpen) {
      createInputRef.current?.focus();
    }
  }, [createOpen]);

  const handleGoUp = () => {
    if (isRoot || loading || creating) return;
    setCreateOpen(false);
    setNewFolderName('');
    setCreateError('');
    void loadDir(parentPath);
  };

  const handleEnterDir = (entry: LocalDirEntry) => {
    if (loading || creating) return;
    setCreateOpen(false);
    setNewFolderName('');
    setCreateError('');
    void loadDir(entry.path);
  };

  const handleJump = () => {
    if (loading || creating) return;
    setCreateOpen(false);
    setNewFolderName('');
    setCreateError('');
    void loadDir(manualInput.trim());
  };

  const handleToggleCreate = () => {
    if (creating) return;
    setCreateError('');
    setCreateOpen((prev) => {
      if (prev) {
        setNewFolderName('');
      }
      return !prev;
    });
  };

  const handleCreateDir = async () => {
    const trimmedName = newFolderName.trim();
    if (!trimmedName || creating || loading) return;
    setCreating(true);
    setCreateError('');
    try {
      const created = await api.createLocalDir(currentPath, trimmedName);
      toast.success('目录已创建', created.path);
      setCreateOpen(false);
      setNewFolderName('');
      setCreateError('');
      await loadDir(created.path);
    } catch (err) {
      setCreateError(err instanceof Error ? err.message : '创建目录失败');
    } finally {
      setCreating(false);
    }
  };

  const trimmedInput = manualInput.trim();
  const hasUnloadedInput = !loading && trimmedInput !== currentPath;
  const canShowCreate = allowCreate && canMkdir;
  const isDriveRootList = currentPath === '';

  return (
    <Modal
      open={open}
      title={title}
      close={creating ? undefined : onClose}
      heading={
        <InlineRow gap="2">
          <FolderOpen size={17} className="u-accent" aria-hidden="true" />
          <h2>{title}</h2>
        </InlineRow>
      }
    >
      <div className="kk-dir-picker" data-testid="local-dir-picker-dialog">
        <div className="kk-dir-toolbar">
          <Button
            size="xs"
            variant="secondary"
            onClick={handleGoUp}
            disabled={isRoot || loading || creating}
            data-testid="local-dir-up-btn"
          >
            <ArrowLeft size={14} aria-hidden="true" />
            上级
          </Button>
          <input
            type="text"
            value={manualInput}
            aria-label="本地目录路径"
            disabled={loading || creating}
            onChange={(e) => setManualInput(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                e.preventDefault();
                handleJump();
              }
            }}
            placeholder="输入本地目录路径，如 /strm 或 D:\Media"
            className="input is-sm kk-mono u-flex-1"
            data-testid="local-dir-path-input"
          />
          <Button
            size="xs"
            variant="primary"
            onClick={handleJump}
            loading={loading}
            disabled={creating}
            data-testid="local-dir-open-btn"
          >
            {items && !error && currentPath === trimmedInput ? '刷新目录' : '打开目录'}
          </Button>
          {canShowCreate ? (
            <Button
              size="xs"
              variant="secondary"
              onClick={handleToggleCreate}
              disabled={loading || creating}
              data-testid="local-dir-mkdir-toggle"
            >
              <FolderPlus size={14} aria-hidden="true" />
              新建目录
            </Button>
          ) : null}
        </div>

        {canShowCreate && createOpen ? (
          <div className="kk-dir-mkdir" data-testid="local-dir-mkdir-bar">
            <div className="kk-dir-mkdir-row">
              <input
                ref={createInputRef}
                type="text"
                value={newFolderName}
                aria-label="新文件夹名称"
                disabled={creating}
                onChange={(e) => {
                  setNewFolderName(e.target.value);
                  if (createError) setCreateError('');
                }}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                    e.preventDefault();
                    void handleCreateDir();
                  }
                }}
                placeholder="输入新文件夹名称，如 strm"
                className="input is-sm kk-mono u-flex-1"
                data-testid="local-dir-mkdir-input"
              />
              <Button
                size="xs"
                variant="primary"
                loading={creating}
                disabled={!newFolderName.trim() || loading}
                onClick={() => void handleCreateDir()}
                data-testid="local-dir-mkdir-submit"
              >
                创建
              </Button>
              <Button
                size="xs"
                variant="secondary"
                disabled={creating}
                onClick={() => {
                  setCreateOpen(false);
                  setNewFolderName('');
                  setCreateError('');
                }}
                data-testid="local-dir-mkdir-cancel"
              >
                取消
              </Button>
            </div>
            {createError ? (
              <div
                className="t-meta u-danger"
                role="alert"
                data-testid="local-dir-mkdir-error"
              >
                {createError}
              </div>
            ) : null}
          </div>
        ) : null}

        {!error && fallbackFrom ? (
          <div
            className="t-meta u-warn u-break-word"
            role="status"
            data-testid="local-dir-fallback-note"
          >
            原路径「{fallbackFrom}」不存在，已自动定位至「
            {currentPath || '选择磁盘'}」，可浏览或直接新建目录。
          </div>
        ) : null}

        {!error && hasUnloadedInput ? (
          <div
            className="t-meta u-warn"
            role="status"
            data-testid="local-dir-unloaded-hint"
          >
            {trimmedInput
              ? '路径已修改，请先按 Enter 或点击「打开目录」加载后再选择此目录。'
              : '请点击「打开目录」加载根目录或输入目录路径。'}
          </div>
        ) : null}

        {loading ? (
          <Stack gap="2">
            <Skeleton size="row" />
            <Skeleton size="row" />
            <Skeleton size="row" />
            <Skeleton size="row" width="80" />
          </Stack>
        ) : error ? (
          <div className="update-alert" role="alert">
            <strong className="u-block u-mb-1">无法读取目录列表</strong>
            <span>{error}</span>
          </div>
        ) : !items ? (
          <div className="t-meta u-center-text u-p-5">
            打开目录后可浏览子文件夹
          </div>
        ) : items.length === 0 ? (
          <div className="t-meta u-center-text u-p-5">
            <div>当前目录下没有子文件夹</div>
            {canShowCreate ? (
              <div className="u-mt-1">可点击上方「新建目录」直接创建并进入</div>
            ) : null}
          </div>
        ) : (
          <ul className="kk-dir-list" data-testid="local-dir-list">
            {items.map((entry) => (
              <li key={entry.path}>
                <button
                  type="button"
                  onClick={() => handleEnterDir(entry)}
                  className="kk-dir-row"
                  disabled={creating}
                >
                  <InlineRow gap="2" className="u-min-w-0">
                    {isDriveRootList ? (
                      <HardDrive
                        size={16}
                        className="u-accent u-shrink-0"
                        aria-hidden="true"
                      />
                    ) : (
                      <Folder
                        size={16}
                        className="u-accent u-shrink-0"
                        aria-hidden="true"
                      />
                    )}
                    <span className="kk-truncate">{entry.name}</span>
                  </InlineRow>
                  <ChevronRight
                    size={14}
                    className="u-muted u-shrink-0"
                    aria-hidden="true"
                  />
                </button>
              </li>
            ))}
          </ul>
        )}

        {!loading && !error && !canSelect && selectDisabledReason ? (
          <div
            className="t-meta u-warn u-break-word"
            role="status"
            data-testid="local-dir-select-guard"
          >
            {selectDisabledReason}
          </div>
        ) : null}

        <div className="kk-dir-footer">
          <div className="u-min-w-0 u-flex-1 t-meta">
            <span className="muted">当前路径：</span>
            <code className="kk-mono u-break-all">
              {currentPath || '选择磁盘'}
            </code>
          </div>
          <InlineRow gap="2">
            <Button
              size="sm"
              variant="secondary"
              disabled={creating}
              onClick={onClose}
            >
              取消
            </Button>
            <Button
              size="sm"
              variant="primary"
              disabled={
                loading ||
                creating ||
                Boolean(error) ||
                !canSelect ||
                !currentPath ||
                hasUnloadedInput
              }
              title={
                hasUnloadedInput
                  ? '请先点击「打开目录」加载已输入的路径'
                  : !canSelect && selectDisabledReason
                    ? selectDisabledReason
                    : undefined
              }
              data-testid="local-dir-confirm-btn"
              onClick={() => {
                onSelect(currentPath);
                onClose();
              }}
            >
              <Check size={14} aria-hidden="true" />
              选择此目录
            </Button>
          </InlineRow>
        </div>
      </div>
    </Modal>
  );
}
