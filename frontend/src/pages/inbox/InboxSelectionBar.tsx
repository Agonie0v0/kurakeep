import { useEffect, useMemo, useState, type MouseEvent } from 'react';
import { CheckCheck, FolderInput, FolderSearch, Tags, TestTube2, X } from 'lucide-react';
import { Button } from '../../components/ui';
import type { CategoryConfig, TargetDirMode } from '../../types/api';
import type { InboxTab } from './types';

function targetDirLeaf(raw: string): string {
  const clean = raw.replace(/[\\/]+$/, '');
  const idx = Math.max(clean.lastIndexOf('/'), clean.lastIndexOf('\\'));
  return idx >= 0 && idx < clean.length - 1 ? clean.slice(idx + 1) : clean;
}

export interface InboxSelectionBarProps {
  activeTab: InboxTab;
  browseCount: number;
  browseBatchBusy: 'prepare' | 'dry' | 'live' | 'dismiss' | null;
  browseTargetDir?: string;
  browseTargetDirMode?: TargetDirMode;
  onPickBrowseTargetDir?: () => void;
  onToggleBrowseTargetDirMode?: () => void;
  onClearBrowseTargetDir?: () => void;
  queueCount: number;
  queueBatchBusy: 'dry' | 'live' | null;
  queueAssignBusy?: boolean;
  categories?: readonly CategoryConfig[];
  engineRunning: boolean;
  disabled?: boolean;
  onClearBrowse: () => void;
  onPrepareBrowse: () => void;
  onDryRunBrowse: () => void;
  onLiveBrowse: (event?: MouseEvent<HTMLButtonElement>) => void;
  onDismissBrowse: () => void;
  onClearQueue: () => void;
  onBatchAssignQueue?: (categoryId: string) => void;
  onDryRunQueue: () => void;
  onLiveQueue: (event?: MouseEvent<HTMLButtonElement>) => void;
}

export function InboxSelectionBar({
  activeTab,
  browseCount,
  browseBatchBusy,
  browseTargetDir = '',
  browseTargetDirMode = 'direct',
  onPickBrowseTargetDir,
  onToggleBrowseTargetDirMode,
  onClearBrowseTargetDir,
  queueCount,
  queueBatchBusy,
  queueAssignBusy = false,
  categories = [],
  engineRunning,
  disabled,
  onClearBrowse,
  onPrepareBrowse,
  onDryRunBrowse,
  onLiveBrowse,
  onDismissBrowse,
  onClearQueue,
  onBatchAssignQueue,
  onDryRunQueue,
  onLiveQueue,
}: InboxSelectionBarProps) {
  const assignableCategories = useMemo(() => {
    const enabled = categories.filter((c) => c.enabled);
    return enabled.length > 0 ? enabled : categories;
  }, [categories]);

  const defaultCatId = useMemo(() => {
    return (
      assignableCategories.find((c) => c.id === 'cn')?.id ??
      assignableCategories.find((c) => c.pipeline === 'clean')?.id ??
      assignableCategories[0]?.id ??
      ''
    );
  }, [assignableCategories]);

  const [selectedCatId, setSelectedCatId] = useState(defaultCatId);

  useEffect(() => {
    if (!selectedCatId || !assignableCategories.some((c) => c.id === selectedCatId)) {
      setSelectedCatId(defaultCatId);
    }
  }, [assignableCategories, defaultCatId, selectedCatId]);
  if (activeTab === 'browse' && browseCount > 0) {
    const busy = disabled || browseBatchBusy !== null;
    return (
      <div className="selection-bar prism-selection-bar" role="region" aria-label="批量操作">
        <span className="prism-sel-count">
          <i className="prism-sel-dot" aria-hidden="true" />
          已选 <b>{browseCount}</b> 项
        </span>
        <div>
          <Button size="xs" variant="ghost" disabled={busy} onClick={onClearBrowse}>
            取消
          </Button>
          {onPickBrowseTargetDir ? (
            <>
              <span className="prism-sel-divider" aria-hidden="true" />
              <Button
                size="xs"
                variant="secondary"
                disabled={busy}
                title={
                  browseTargetDir
                    ? `目标目录：${browseTargetDir}（点击更换）`
                    : '指定本次批量整理的目标文件夹'
                }
                data-testid="browse-batch-target-dir-btn"
                onClick={onPickBrowseTargetDir}
              >
                <FolderInput size={13} aria-hidden="true" />
                {browseTargetDir ? `目标: ${targetDirLeaf(browseTargetDir)}` : '目标文件夹'}
              </Button>
              {browseTargetDir && onToggleBrowseTargetDirMode ? (
                <Button
                  size="xs"
                  variant="ghost"
                  disabled={busy}
                  title="点击切换「直接放入此目录」与「按规则建子目录」"
                  onClick={onToggleBrowseTargetDirMode}
                >
                  {browseTargetDirMode === 'nested' ? '建子目录' : '直接放入'}
                </Button>
              ) : null}
              {browseTargetDir && onClearBrowseTargetDir ? (
                <Button
                  size="xs"
                  variant="ghost"
                  disabled={busy}
                  aria-label="恢复默认目标库"
                  title="恢复按分类默认目标库"
                  onClick={onClearBrowseTargetDir}
                >
                  <X size={12} aria-hidden="true" />
                </Button>
              ) : null}
              <span className="prism-sel-divider" aria-hidden="true" />
            </>
          ) : null}
          <Button size="xs" variant="secondary" loading={browseBatchBusy === 'prepare'} disabled={busy} onClick={onPrepareBrowse}>
            <FolderSearch size={13} aria-hidden="true" />
            预览
          </Button>
          <Button size="xs" variant="secondary" loading={browseBatchBusy === 'dry'} disabled={busy || engineRunning} onClick={onDryRunBrowse}>
            <TestTube2 size={13} aria-hidden="true" />
            试运行
          </Button>
          <Button size="xs" variant="primary" loading={browseBatchBusy === 'live'} disabled={busy || engineRunning} onClick={(e) => onLiveBrowse(e)}>
            <CheckCheck size={13} aria-hidden="true" />
            开始整理
          </Button>
          <Button size="xs" variant="ghost" loading={browseBatchBusy === 'dismiss'} disabled={busy} onClick={onDismissBrowse}>
            <X size={13} aria-hidden="true" />
            忽略
          </Button>
        </div>
      </div>
    );
  }

  if (activeTab === 'queue' && queueCount > 0) {
    const busy = disabled || queueBatchBusy !== null || queueAssignBusy;
    const effectiveCatId = selectedCatId || defaultCatId;
    return (
      <div className="selection-bar prism-selection-bar" role="region" aria-label="批量审核操作">
        <span className="prism-sel-count">
          <i className="prism-sel-dot" aria-hidden="true" />
          已选 <b>{queueCount}</b> 项
        </span>
        <div>
          <Button size="xs" variant="ghost" disabled={busy} onClick={onClearQueue}>
            取消
          </Button>
          {onBatchAssignQueue && assignableCategories.length > 0 ? (
            <>
              <span className="prism-sel-divider" aria-hidden="true" />
              <div className="prism-sel-assign">
                <select
                  className="input prism-sel-cat-select"
                  value={effectiveCatId}
                  disabled={busy}
                  aria-label="批量设置目标分类"
                  onChange={(e) => setSelectedCatId(e.target.value)}
                >
                  {assignableCategories.map((cat) => (
                    <option key={cat.id} value={cat.id}>
                      {cat.name}
                    </option>
                  ))}
                </select>
                <Button
                  size="xs"
                  variant="secondary"
                  loading={queueAssignBusy}
                  disabled={busy || !effectiveCatId}
                  title="为所有已勾选条目批量设置该分类并生成整理计划"
                  onClick={() => {
                    if (effectiveCatId) onBatchAssignQueue(effectiveCatId);
                  }}
                >
                  <Tags size={13} aria-hidden="true" />
                  设为分类
                </Button>
              </div>
              <span className="prism-sel-divider" aria-hidden="true" />
            </>
          ) : null}
          <Button size="xs" variant="secondary" loading={queueBatchBusy === 'dry'} disabled={busy || engineRunning} onClick={onDryRunQueue}>
            <TestTube2 size={13} aria-hidden="true" />
            试运行
          </Button>
          <Button size="xs" variant="primary" loading={queueBatchBusy === 'live'} disabled={busy || engineRunning} onClick={(e) => onLiveQueue(e)}>
            <CheckCheck size={13} aria-hidden="true" />
            开始整理
          </Button>
        </div>
      </div>
    );
  }

  return null;
}
