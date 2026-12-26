import { useCallback, useEffect, useRef, useState } from 'react';
import {
  ArrowLeft,
  Check,
  Folder,
  FolderOpen,
  FolderPlus,
} from 'lucide-react';
import { api } from '../lib/api';
import type { DirEntryItem } from '../types/api';
import { useToast } from './Toast';
import { Button, InlineRow, Modal, Skeleton, Stack } from './ui';

export interface DirPickerDialogProps {
  open: boolean;
  title?: string;
  initialRef?: string;
  backend?: string;
  allowCreate?: boolean;
  onClose: () => void;
  onSelect: (ref: string) => void;
}

export function DirPickerDialog({
  open,
  title = '选择云盘目录',
  initialRef = '',
  backend = 'cd2',
  allowCreate = true,
  onClose,
  onSelect,
}: DirPickerDialogProps) {
  const toast = useToast();
  const [currentRef, setCurrentRef] = useState(initialRef);
  const [manualInput, setManualInput] = useState(initialRef);
  const [historyStack, setHistoryStack] = useState<string[]>([]);
  const [items, setItems] = useState<DirEntryItem[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  const [createOpen, setCreateOpen] = useState(false);
  const [newFolderName, setNewFolderName] = useState('');
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState('');

  const reqSeqRef = useRef(0);
  const createInputRef = useRef<HTMLInputElement>(null);
  const rootRef = backend === '115' ? '0' : '/';

  const resetCreateState = useCallback(() => {
    setCreateOpen(false);
    setNewFolderName('');
    setCreateError('');
  }, []);

  const loadDir = useCallback(
    async (ref: string, stackUpdater?: (prev: string[]) => string[]) => {
      const seq = ++reqSeqRef.current;
      setLoading(true);
      setError('');
      setCreateError('');
      try {
        const data = await api.listDirs(ref, backend ? { backend } : undefined);
        if (seq !== reqSeqRef.current) return;
        const resolved = data.current || ref || rootRef;
        if (stackUpdater) {
          setHistoryStack(stackUpdater);
        }
        setCurrentRef(resolved);
        setManualInput(resolved);
        setItems(Array.isArray(data.items) ? data.items : []);
      } catch (err) {
        if (seq !== reqSeqRef.current) return;
        setError(err instanceof Error ? err.message : '加载目录失败');
        setManualInput(ref);
        setItems(null);
      } finally {
        if (seq === reqSeqRef.current) {
          setLoading(false);
        }
      }
    },
    [backend, rootRef],
  );

  useEffect(() => {
    if (!open) {
      resetCreateState();
      setCreating(false);
      return;
    }
    const startRef = initialRef.trim() || rootRef;
    setCurrentRef(startRef);
    setManualInput(startRef);
    setItems(null);
    setHistoryStack([]);
    setError('');
    resetCreateState();
    setCreating(false);
    void loadDir(startRef);
    return () => {
      reqSeqRef.current += 1;
    };
  }, [open, initialRef, rootRef, loadDir, resetCreateState]);

  useEffect(() => {
    if (createOpen) {
      createInputRef.current?.focus();
    }
  }, [createOpen]);

  const isAtRoot = !currentRef || currentRef === '/' || currentRef === '0';
  const canGoUp = historyStack.length > 0 || !isAtRoot;

  const trimmedInput = manualInput.trim();
  const hasUnloadedInput = !loading && trimmedInput !== currentRef;

  const handleGoUp = () => {
    if (loading || creating) return;
    resetCreateState();
    if (historyStack.length > 0) {
      const prev = historyStack[historyStack.length - 1] ?? rootRef;
      void loadDir(prev, (s) => s.slice(0, -1));
      return;
    }
    if (currentRef.startsWith('/') && currentRef !== '/') {
      const parts = currentRef.split('/').filter(Boolean);
      parts.pop();
      const parent = parts.length > 0 ? `/${parts.join('/')}` : '/';
      void loadDir(parent);
      return;
    }
    if (!isAtRoot) {
      void loadDir(rootRef);
    }
  };

  const handleEnterDir = (entry: DirEntryItem) => {
    if (loading || creating) return;
    resetCreateState();
    const nextRef =
      entry.id ||
      (currentRef === '/'
        ? `/${entry.name}`
        : `${currentRef.replace(/\/$/, '')}/${entry.name}`);
    const prevRef = currentRef;
    void loadDir(nextRef, (prev) => [...prev, prevRef]);
  };

  const handleJump = () => {
    if (loading || creating) return;
    resetCreateState();
    const target = manualInput.trim() || rootRef;
    void loadDir(target, target === currentRef ? undefined : () => []);
  };

  const handleToggleCreate = () => {
    if (loading || creating || Boolean(error) || hasUnloadedInput) return;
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
    if (!trimmedName || creating || loading || Boolean(error) || hasUnloadedInput) {
      return;
    }
    const parentRef = currentRef || rootRef;
    setCreating(true);
    setCreateError('');
    try {
      const created = await api.createDir(
        parentRef,
        trimmedName,
        backend ? { backend } : undefined,
      );
      toast.success('文件夹已创建', created.name || trimmedName);
      resetCreateState();
      const fallbackNextPath =
        parentRef === '/'
          ? `/${trimmedName}`
          : `${parentRef.replace(/\/$/, '')}/${trimmedName}`;
      const nextRef = created.id || fallbackNextPath;
      await loadDir(nextRef, (prev) => [...prev, parentRef]);
    } catch (err) {
      setCreateError(err instanceof Error ? err.message : '创建文件夹失败');
    } finally {
      setCreating(false);
    }
  };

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
      <div className="kk-dir-picker">
        <div className="kk-dir-toolbar">
          <Button
            size="xs"
            variant="secondary"
            onClick={handleGoUp}
            disabled={!canGoUp || loading || creating}
          >
            <ArrowLeft size={14} aria-hidden="true" />
            上级
          </Button>
          <input
            type="text"
            value={manualInput}
            aria-label="目录路径或 ID"
            disabled={loading || creating}
            onChange={(e) => setManualInput(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                e.preventDefault();
                handleJump();
              }
            }}
            placeholder={
              backend === '115'
                ? '输入 115 目录 ID 或 /路径'
                : '输入目录路径，如 /downloads'
            }
            className="input is-sm kk-mono u-flex-1"
          />
          <Button
            size="xs"
            variant="primary"
            onClick={handleJump}
            loading={loading}
            disabled={creating}
          >
            {items && currentRef === trimmedInput ? '刷新目录' : '打开目录'}
          </Button>
          {allowCreate ? (
            <Button
              size="xs"
              variant="secondary"
              onClick={handleToggleCreate}
              disabled={loading || creating || Boolean(error) || hasUnloadedInput}
              data-testid="dir-picker-mkdir-toggle"
            >
              <FolderPlus size={14} aria-hidden="true" />
              新建文件夹
            </Button>
          ) : null}
        </div>

        {allowCreate && createOpen ? (
          <div className="kk-dir-mkdir" data-testid="dir-picker-mkdir-bar">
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
                  } else if (
                    e.key === 'Escape' &&
                    !e.nativeEvent.isComposing &&
                    !creating
                  ) {
                    e.preventDefault();
                    e.stopPropagation();
                    e.nativeEvent.stopPropagation();
                    resetCreateState();
                  }
                }}
                placeholder="输入新文件夹名称，如 BunnyUmi"
                className="input is-sm kk-mono u-flex-1"
                data-testid="dir-picker-mkdir-input"
              />
              <Button
                size="xs"
                variant="primary"
                loading={creating}
                disabled={
                  !newFolderName.trim() ||
                  loading ||
                  Boolean(error) ||
                  hasUnloadedInput
                }
                onClick={() => void handleCreateDir()}
                data-testid="dir-picker-mkdir-submit"
              >
                创建
              </Button>
              <Button
                size="xs"
                variant="secondary"
                disabled={creating}
                onClick={resetCreateState}
                data-testid="dir-picker-mkdir-cancel"
              >
                取消
              </Button>
            </div>
            {createError ? (
              <div
                className="t-meta u-danger"
                role="alert"
                data-testid="dir-picker-mkdir-error"
              >
                {createError}
              </div>
            ) : null}
          </div>
        ) : null}

        {!error && hasUnloadedInput ? (
          <div
            className="t-meta u-warn"
            role="status"
            data-testid="dir-picker-unloaded-hint"
          >
            {trimmedInput
              ? '路径已修改，请先按 Enter 或点击「打开目录」加载后再选择此目录。'
              : '请输入目录路径并点击「打开目录」。'}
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
            <strong className="u-block u-mb-1">
              无法读取目录列表
            </strong>
            <span>{error}</span>
          </div>
        ) : !items ? (
          <div className="t-meta u-center-text u-p-5">
            打开目录后可浏览子文件夹
          </div>
        ) : items.length === 0 ? (
          <div className="t-meta u-center-text u-p-5">
            <div>当前目录下没有子文件夹</div>
            {allowCreate ? (
              <div className="u-mt-1">可点击上方「新建文件夹」直接创建并进入</div>
            ) : null}
          </div>
        ) : (
          <ul className="kk-dir-list">
            {items.map((entry) => (
              <li key={entry.id || entry.name}>
                <button
                  type="button"
                  onClick={() => handleEnterDir(entry)}
                  className="kk-dir-row"
                  disabled={creating}
                >
                  <InlineRow gap="2" className="u-min-w-0">
                    <Folder
                      size={16}
                      className="u-accent u-shrink-0"
                      aria-hidden="true"
                    />
                    <span className="kk-truncate">{entry.name}</span>
                  </InlineRow>
                  <span className="kk-mono t-meta u-shrink-0">
                    {entry.id}
                  </span>
                </button>
              </li>
            ))}
          </ul>
        )}

        <div className="kk-dir-footer">
          <div className="u-min-w-0 u-flex-1 t-meta">
            <span className="muted">当前选中：</span>
            <code className="kk-mono u-break-all">
              {currentRef || rootRef}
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
                !currentRef ||
                hasUnloadedInput
              }
              title={
                hasUnloadedInput ? '请先点击「打开目录」加载已输入的路径' : undefined
              }
              onClick={() => {
                onSelect(currentRef);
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
