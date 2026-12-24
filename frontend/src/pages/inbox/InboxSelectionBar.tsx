import type { MouseEvent } from 'react';
import { CheckCheck, FolderSearch, TestTube2, X } from 'lucide-react';
import { Button } from '../../components/ui';
import type { InboxTab } from './types';

export interface InboxSelectionBarProps {
  activeTab: InboxTab;
  browseCount: number;
  browseBatchBusy: 'prepare' | 'dry' | 'live' | 'dismiss' | null;
  queueCount: number;
  queueBatchBusy: 'dry' | 'live' | null;
  engineRunning: boolean;
  disabled?: boolean;
  onClearBrowse: () => void;
  onPrepareBrowse: () => void;
  onDryRunBrowse: () => void;
  onLiveBrowse: (event?: MouseEvent<HTMLButtonElement>) => void;
  onDismissBrowse: () => void;
  onClearQueue: () => void;
  onDryRunQueue: () => void;
  onLiveQueue: (event?: MouseEvent<HTMLButtonElement>) => void;
}

export function InboxSelectionBar({
  activeTab,
  browseCount,
  browseBatchBusy,
  queueCount,
  queueBatchBusy,
  engineRunning,
  disabled,
  onClearBrowse,
  onPrepareBrowse,
  onDryRunBrowse,
  onLiveBrowse,
  onDismissBrowse,
  onClearQueue,
  onDryRunQueue,
  onLiveQueue,
}: InboxSelectionBarProps) {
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
    const busy = disabled || queueBatchBusy !== null;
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
