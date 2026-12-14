import type { OfflineTask } from '../types/api';

export type OfflineTaskStatus = 'running' | 'done' | 'failed';

export function normalizeOfflineStatus(task: OfflineTask): OfflineTaskStatus {
  const raw = (task.status_text || '').trim().toLowerCase();
  if (raw === 'done' || raw === 'completed' || raw === 'success') return 'done';
  if (raw === 'failed' || raw === 'error') return 'failed';
  if (raw === 'running') return 'running';
  if (task.status === 2) return 'done';
  if (task.status === -1) return 'failed';
  return 'running';
}

export function isOfflineTaskActive(task: OfflineTask): boolean {
  return normalizeOfflineStatus(task) === 'running';
}

export function taskProgressPct(task: OfflineTask): number {
  const st = normalizeOfflineStatus(task);
  if (st === 'done') {
    if (
      typeof task.percent === 'number' &&
      Number.isFinite(task.percent) &&
      task.percent > 0
    ) {
      return Math.min(100, Math.round(task.percent));
    }
    return 100;
  }
  if (typeof task.percent !== 'number' || !Number.isFinite(task.percent)) return 0;
  return Math.max(0, Math.min(100, Math.round(task.percent)));
}
