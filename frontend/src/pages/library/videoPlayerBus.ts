import { createElement, useSyncExternalStore, type ReactElement } from 'react';
import { VideoPlayerModal, type VideoPlayerModalProps } from './VideoPlayerModal';

export interface VideoPlayerLaunchPayload {
  itemId: number;
  title: string;
  initialKind?: VideoPlayerModalProps['initialKind'];
  hasTrailer?: boolean;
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
  currentPayload = {
    itemId: payload.itemId,
    title: payload.title,
    initialKind: payload.initialKind ?? 'feature',
    hasTrailer: Boolean(payload.hasTrailer),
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
    title: payload.title,
    initialKind: payload.initialKind ?? 'feature',
    hasTrailer: payload.hasTrailer ?? false,
    onClose: closeVideoPlayer,
  });
}
