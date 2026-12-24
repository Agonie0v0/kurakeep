import { useEffect, useRef, useState } from 'react';
import {
  PRIVACY_CHANGE_EVENT,
  writePrivacyModePreference,
  type ThemePresetId,
} from './theme-presets';

export type PrivacyLevel = 'hover' | 'strict' | 'open';
export type ShaderGain = 0.65 | 1.0 | 1.38;

export interface PrismPalette {
  a: string;
  b: string;
  c: string;
}

const PRIVACY_LEVEL_KEY = 'kurakeep.prism.privacyLevel.v1';
const SHADER_GAIN_KEY = 'kurakeep.prism.shaderGain.v1';

export const PRESET_PALETTES: Record<ThemePresetId, PrismPalette> = {
  'liquid-glass': { a: '#f59e0b', b: '#3b82f6', c: '#ec4899' },
  'liquid-aurora': { a: '#14b8a6', b: '#0ea5e9', c: '#6366f1' },
  'liquid-dusk': { a: '#f97316', b: '#ec4899', c: '#fbbf24' },
  'sakura-mist': { a: '#f472b6', b: '#e11d64', c: '#fb923c' },
  'pure-light': { a: '#38bdf8', b: '#2563eb', c: '#818cf8' },
  'warm-parchment': { a: '#f59e0b', b: '#d97706', c: '#fb7185' },
  'liquid-dark': { a: '#f59e0b', b: '#60a5fa', c: '#ec4899' },
  'midnight-emerald': { a: '#10b981', b: '#06b6d4', c: '#3b82f6' },
  'velvet-crimson': { a: '#fb7185', b: '#a855f7', c: '#f59e0b' },
  'obsidian-amber': { a: '#f59e0b', b: '#fb7185', c: '#6366f1' },
  obsidian: { a: '#f59e0b', b: '#60a5fa', c: '#ec4899' },
};

export const PRIVACY_LEVEL_META: Record<
  PrivacyLevel,
  { label: string; short: string; tip: string }
> = {
  hover: {
    label: '悬停查看',
    short: '悬停查看',
    tip: '隐私遮罩（默认）：封面保持模糊，鼠标悬停或点击即可查看（Shift+P 快速锁罩）',
  },
  strict: {
    label: '始终遮罩',
    short: '始终遮罩',
    tip: '始终遮罩：全站封面保持模糊，悬停不会显示原图（Shift+P 恢复）',
  },
  open: {
    label: '关闭遮罩',
    short: '原图显示',
    tip: '关闭遮罩：直接显示全部清晰封面（Shift+P 快速锁罩）',
  },
};

function readStoredPrivacyLevel(): PrivacyLevel {
  try {
    const saved = globalThis.localStorage?.getItem(PRIVACY_LEVEL_KEY);
    if (saved === 'hover' || saved === 'strict' || saved === 'open') return saved;
  } catch {
    /* ignore */
  }
  return 'hover';
}

function readStoredShaderGain(): ShaderGain {
  try {
    const raw = Number(globalThis.localStorage?.getItem(SHADER_GAIN_KEY));
    if (raw === 0.65 || raw === 1.0 || raw === 1.38) return raw;
  } catch {
    /* ignore */
  }
  return 1.0;
}

interface PrismBusState {
  palette: PrismPalette;
  overridePalette: PrismPalette | null;
  shaderGain: ShaderGain;
  privacyLevel: PrivacyLevel;
  prevPrivacyLevel: PrivacyLevel;
}

const busState: PrismBusState = {
  palette: PRESET_PALETTES['liquid-glass'],
  overridePalette: null,
  shaderGain: readStoredShaderGain(),
  privacyLevel: readStoredPrivacyLevel(),
  prevPrivacyLevel: 'hover',
};

const listeners = new Set<() => void>();
function emit() {
  syncPrismDOM();
  for (const fn of listeners) fn();
}

export function getActivePrismPalette(): PrismPalette {
  return busState.overridePalette ?? busState.palette;
}

export function syncPrismDOM() {
  if (typeof document === 'undefined') return;
  const r = document.documentElement;
  const p = getActivePrismPalette();
  r.style.setProperty('--dyn-a', p.a);
  r.style.setProperty('--dyn-b', p.b);
  r.style.setProperty('--dyn-c', p.c);
  r.dataset.privacyLevel = busState.privacyLevel;
  // Backward compatibility with legacy [data-privacy="on"] selectors
  r.dataset.privacy = busState.privacyLevel === 'open' ? 'off' : 'on';
}

if (typeof document !== 'undefined') {
  syncPrismDOM();
}

export function setPresetPrismPalette(preset: ThemePresetId) {
  busState.palette = PRESET_PALETTES[preset] ?? PRESET_PALETTES['liquid-glass'];
  emit();
}

export function setDynamicPrismPalette(palette: PrismPalette | null) {
  const cur = busState.overridePalette;
  if (
    cur?.a === palette?.a &&
    cur?.b === palette?.b &&
    cur?.c === palette?.c
  ) {
    return;
  }
  busState.overridePalette = palette;
  emit();
}

export function getPrismShaderGain(): ShaderGain {
  return busState.shaderGain;
}

export function setPrismShaderGain(gain: ShaderGain) {
  if (busState.shaderGain === gain) return;
  busState.shaderGain = gain;
  try {
    globalThis.localStorage?.setItem(SHADER_GAIN_KEY, String(gain));
  } catch {
    /* ignore */
  }
  emit();
}

export function getPrivacyLevel(): PrivacyLevel {
  return busState.privacyLevel;
}

export function setPrivacyLevel(level: PrivacyLevel) {
  if (busState.privacyLevel === level) return;
  busState.privacyLevel = level;
  try {
    globalThis.localStorage?.setItem(PRIVACY_LEVEL_KEY, level);
  } catch {
    /* ignore */
  }
  writePrivacyModePreference(level !== 'open');
  emit();
}

export function cyclePrivacyLevel(): PrivacyLevel {
  const order: PrivacyLevel[] = ['hover', 'strict', 'open'];
  const next = order[(order.indexOf(busState.privacyLevel) + 1) % order.length]!;
  setPrivacyLevel(next);
  return next;
}

export function toggleBossKeyPrivacy(): PrivacyLevel {
  if (busState.privacyLevel === 'strict') {
    const restore =
      busState.prevPrivacyLevel === 'strict' ? 'hover' : busState.prevPrivacyLevel;
    setPrivacyLevel(restore);
    return restore;
  }
  busState.prevPrivacyLevel = busState.privacyLevel;
  setPrivacyLevel('strict');
  return 'strict';
}

export function usePrismState() {
  const [, tick] = useState(0);
  useEffect(() => {
    const fn = () => tick((n) => n + 1);
    listeners.add(fn);
    const onLegacyPrivacy = (e: Event) => {
      const legacyOn = Boolean((e as CustomEvent<boolean>).detail);
      if (!legacyOn && busState.privacyLevel !== 'open') {
        busState.privacyLevel = 'open';
        emit();
      } else if (legacyOn && busState.privacyLevel === 'open') {
        busState.privacyLevel = 'hover';
        emit();
      }
    };
    window.addEventListener(PRIVACY_CHANGE_EVENT, onLegacyPrivacy);
    return () => {
      listeners.delete(fn);
      window.removeEventListener(PRIVACY_CHANGE_EVENT, onLegacyPrivacy);
    };
  }, []);

  return {
    palette: getActivePrismPalette(),
    shaderGain: busState.shaderGain,
    privacyLevel: busState.privacyLevel,
    setShaderGain: setPrismShaderGain,
    setPrivacyLevel,
    cyclePrivacyLevel,
    toggleBossKeyPrivacy,
    setDynamicPalette: setDynamicPrismPalette,
  };
}

/** View Transition 圆形光域扩散切主题（不支持时无缝回退瞬切） */
export function runThemeIrisTransition(
  clientX: number | undefined,
  clientY: number | undefined,
  apply: () => void,
) {
  const doc = document as Document & {
    startViewTransition?: (cb: () => void) => unknown;
  };
  const reduced =
    typeof window !== 'undefined' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  if (
    typeof doc.startViewTransition === 'function' &&
    !reduced &&
    clientX !== undefined &&
    clientY !== undefined
  ) {
    document.documentElement.style.setProperty('--vt-x', `${Math.round(clientX)}px`);
    document.documentElement.style.setProperty('--vt-y', `${Math.round(clientY)}px`);
    doc.startViewTransition(apply);
  } else {
    apply();
  }
}

/** 批准入库 / 4K 洗版微粒子礼花反馈 */
export function spawnSparkles(x: number, y: number) {
  if (typeof document === 'undefined') return;
  if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;
  const cols = ['var(--dyn-a)', 'var(--dyn-b)', 'var(--dyn-c)', 'var(--ok)'];
  for (let i = 0; i < 14; i += 1) {
    const p = document.createElement('i');
    p.className = 'prism-spark';
    const ang = (Math.PI * 2 * i) / 14 + (Math.random() - 0.5) * 0.35;
    const dist = 34 + Math.random() * 44;
    p.style.left = `${x}px`;
    p.style.top = `${y}px`;
    p.style.background = cols[i % cols.length]!;
    p.style.setProperty('--tx', `${Math.round(Math.cos(ang) * dist)}px`);
    p.style.setProperty('--ty', `${Math.round(Math.sin(ang) * dist - 14)}px`);
    document.body.appendChild(p);
    window.setTimeout(() => p.remove(), 680);
  }
}

/** 平滑滚动计数 Hook */
export function useRollingNumber(target: number, duration = 420): number {
  const [display, setDisplay] = useState(target);
  const prevRef = useRef(target);

  useEffect(() => {
    const from = prevRef.current;
    if (from === target) return;
    prevRef.current = target;
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
      setDisplay(target);
      return;
    }
    let raf = 0;
    const t0 = performance.now();
    const step = (now: number) => {
      const k = Math.min(1, (now - t0) / duration);
      const ease = 1 - Math.pow(1 - k, 3);
      setDisplay(Math.round(from + (target - from) * ease));
      if (k < 1) raf = requestAnimationFrame(step);
    };
    raf = requestAnimationFrame(step);
    return () => cancelAnimationFrame(raf);
  }, [target, duration]);

  return display;
}

/** 稳定哈希为无主图影片生成电影级三色调色板 */
const FALLBACK_PALETTES: readonly PrismPalette[] = [
  { a: '#f59e0b', b: '#3b82f6', c: '#ec4899' },
  { a: '#06b6d4', b: '#f43f5e', c: '#3b82f6' },
  { a: '#f59e0b', b: '#0ea5c6', c: '#fb7185' },
  { a: '#2563eb', b: '#ec4899', c: '#38bdf8' },
  { a: '#d97706', b: '#6366f1', c: '#f59e0b' },
  { a: '#0d9488', b: '#f97316', c: '#0284c7' },
  { a: '#2563eb', b: '#eab308', c: '#06b6d4' },
];

export function paletteForKey(seed: string | number): PrismPalette {
  const s = String(seed ?? '');
  let h = 0;
  for (let i = 0; i < s.length; i += 1) {
    h = (h * 31 + s.charCodeAt(i)) | 0;
  }
  return FALLBACK_PALETTES[Math.abs(h) % FALLBACK_PALETTES.length]!;
}
