import { createElement, useSyncExternalStore, type ReactElement } from 'react';
import { VideoPlayerModal, type VideoPlayerModalProps } from './VideoPlayerModal';

export type VideoPlayerSource =
  | { type: 'media'; itemId: number; initialKind?: 'feature' | 'trailer'; hasTrailer?: boolean }
  | { type: 'emby'; embyItemId: string }
  | { type: 'history'; historyId: number };

export interface VideoPlayerLaunchPayload {
  /** 媒体库索引条目 ID（默认 media 源；兼容旧调用） */
  itemId?: number;
  /** Emby 条目 ID（指定后走 /api/emby/items/{id}/stream） */
  embyItemId?: string;
  /** 入库历史记录 ID（指定后走 /api/history/{id}/stream） */
  historyId?: number;
  title: string;
  initialKind?: VideoPlayerModalProps['initialKind'];
  hasTrailer?: boolean;
  /** 可选外部 Emby 跳转地址（播放器右上/工具栏保留一个“在 Emby 中打开”次级入口，方便需要用客户端播放时直达） */
  externalEmbyUrl?: string;
}

type Listener = () => void;

const listeners = new Set<Listener>();
let currentPayload: VideoPlayerLaunchPayload | null = null;

function emit(): void {
  for (const listener of listeners) {
    listener();
  }
}

function subscribe(listener: Listener): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function getSnapshot(): VideoPlayerLaunchPayload | null {
  return currentPayload;
}

function getServerSnapshot(): VideoPlayerLaunchPayload | null {
  return null;
}

export function openVideoPlayer(payload: VideoPlayerLaunchPayload): void {
  const cleanEmbyId = payload.embyItemId?.trim() || undefined;
  const cleanHistoryId =
    typeof payload.historyId === 'number' && payload.historyId > 0
      ? payload.historyId
      : undefined;
  const cleanItemId =
    typeof payload.itemId === 'number' && payload.itemId > 0
      ? payload.itemId
      : undefined;
  const cleanExternalUrl = payload.externalEmbyUrl?.trim() || undefined;

  currentPayload = {
    itemId: cleanItemId,
    embyItemId: cleanEmbyId,
    historyId: cleanHistoryId,
    title: payload.title,
    initialKind: payload.initialKind ?? 'feature',
    hasTrailer: Boolean(payload.hasTrailer),
    externalEmbyUrl: cleanExternalUrl,
  };
  emit();
}

export function closeVideoPlayer(): void {
  if (currentPayload === null) return;
  currentPayload = null;
  emit();
}

export function isVideoPlayerOpen(): boolean {
  return currentPayload !== null;
}

export function useVideoPlayerOpen(): boolean {
  return useSyncExternalStore(subscribe, isVideoPlayerOpen, () => false);
}

export function GlobalVideoPlayerHost(): ReactElement | null {
  const payload = useSyncExternalStore(subscribe, getSnapshot, getServerSnapshot);
  if (!payload) return null;
  return createElement(VideoPlayerModal, {
    open: true,
    itemId: payload.itemId,
    embyItemId: payload.embyItemId,
    historyId: payload.historyId,
    title: payload.title,
    initialKind: payload.initialKind ?? 'feature',
    hasTrailer: payload.hasTrailer ?? false,
    externalEmbyUrl: payload.externalEmbyUrl,
    onClose: closeVideoPlayer,
  });
}
