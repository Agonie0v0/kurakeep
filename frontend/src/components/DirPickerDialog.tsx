import { useCallback, useEffect, useRef, useState } from 'react';
import {
  ArrowLeft,
  Check,
  Folder,
  FolderOpen,
  RefreshCw,
} from 'lucide-react';
import { api } from '../lib/api';
import type { DirEntryItem } from '../types/api';
import { Button, InlineRow, Modal, Skeleton, Stack } from './ui';

export interface DirPickerDialogProps {
  open: boolean;
  title?: string;
  initialRef?: string;
  backend?: string;
  onClose: () => void;
  onSelect: (ref: string) => void;
}

export function DirPickerDialog({
  open,
  title = '选择云端目录',
  initialRef = '',
  backend = 'cd2',
  onClose,
  onSelect,
}: DirPickerDialogProps) {
  const [currentRef, setCurrentRef] = useState(initialRef);
  const [manualInput, setManualInput] = useState(initialRef);
  const [historyStack, setHistoryStack] = useState<string[]>([]);
  const [items, setItems] = useState<DirEntryItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const reqSeqRef = useRef(0);
  const rootRef = backend === '115' ? '0' : '/';

  const loadDir = useCallback(
    async (ref: string, stackUpdater?: (prev: string[]) => string[]) => {
      const seq = ++reqSeqRef.current;
      setLoading(true);
      setError('');
      try {
        const data = await api.listDirs(ref);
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
        setItems([]);
      } finally {
        if (seq === reqSeqRef.current) {
          setLoading(false);
        }
      }
    },
    [rootRef],
  );

  useEffect(() => {
    if (!open) {
      reqSeqRef.current += 1;
      return;
    }
    setHistoryStack([]);
    const startRef = initialRef.trim() || rootRef;
    void loadDir(startRef);
  }, [open, initialRef, rootRef, loadDir]);

  const isAtRoot = !currentRef || currentRef === '/' || currentRef === '0';
  const canGoUp = historyStack.length > 0 || !isAtRoot;

  const handleGoUp = () => {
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
    const nextRef =
      entry.id ||
      (currentRef === '/'
        ? `/${entry.name}`
        : `${currentRef.replace(/\/$/, '')}/${entry.name}`);
    const prevRef = currentRef;
    void loadDir(nextRef, (prev) => [...prev, prevRef]);
  };

  const handleJump = () => {
    const target = manualInput.trim() || rootRef;
    void loadDir(target, () => []);
  };

  return (
    <Modal
      open={open}
      title={title}
      close={onClose}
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
            disabled={!canGoUp || loading}
          >
            <ArrowLeft size={14} aria-hidden="true" />
            上级
          </Button>
          <input
            type="text"
            value={manualInput}
            onChange={(e) => setManualInput(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') handleJump();
            }}
            placeholder={
              backend === '115'
                ? '输入 115 目录 ID 或 /路径'
                : '输入云端目录路径，如 /downloads'
            }
            className="input is-sm kk-mono u-flex-1"
          />
          <Button
            size="xs"
            variant="secondary"
            onClick={handleJump}
            disabled={loading}
          >
            前往
          </Button>
          <Button
            size="xs"
            variant="ghost"
            onClick={() => void loadDir(currentRef)}
            disabled={loading}
            aria-label="刷新目录"
          >
            <RefreshCw
              size={14}
              className={loading ? 'kk-spin' : undefined}
              aria-hidden="true"
            />
          </Button>
        </div>

        {loading ? (
          <Stack gap="2">
            <Skeleton size="row" />
            <Skeleton size="row" />
            <Skeleton size="row" />
            <Skeleton size="row" width="80" />
          </Stack>
        ) : error ? (
          <div className="update-alert">
            <strong className="u-block u-mb-1">
              无法读取目录列表
            </strong>
            <span>{error}</span>
            <p className="muted">
              请确认已在「系统设置」中配置有效的存储后端凭据并保存。
            </p>
          </div>
        ) : items.length === 0 ? (
          <div className="t-meta u-center-text u-p-5">
            当前目录下没有子文件夹
          </div>
        ) : (
          <ul className="kk-dir-list">
            {items.map((entry) => (
              <li key={entry.id || entry.name}>
                <button
                  type="button"
                  onClick={() => handleEnterDir(entry)}
                  className="kk-dir-row"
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
            <Button size="sm" variant="secondary" onClick={onClose}>
              取消
            </Button>
            <Button
              size="sm"
              variant="primary"
              onClick={() => {
                onSelect(currentRef || manualInput.trim());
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
