export type ThemeMode = 'system' | 'light' | 'dark';

export type ThemePresetId =
  | 'pure-light'
  | 'liquid-glass'
  | 'obsidian'
  | 'liquid-dark';

export type UIDensity = 'modern' | 'compact';

export interface ThemePresetMeta {
  id: ThemePresetId;
  name: string;
  subtitle: string;
  scheme: 'light' | 'dark';
  preview: {
    bg: string;
    surface: string;
    accent: string;
    ink: string;
  };
  material?: 'liquid-glass';
}

export const THEME_PRESETS: readonly ThemePresetMeta[] = [
  {
    id: 'pure-light',
    name: '纯净晨雾',
    subtitle: '经典冷白 · 清透现代',
    scheme: 'light',
    preview: {
      bg: '#f4f6fa',
      surface: '#ffffff',
      accent: '#2563eb',
      ink: '#0f172a',
    },
  },
  {
    id: 'liquid-glass',
    name: '液态琉璃',
    subtitle: '澄澈水光 · 镜面折射',
    scheme: 'light',
    preview: {
      bg: '#e9f2fb',
      surface: '#f7fbff',
      accent: '#0071e3',
      ink: '#0b1628',
    },
    material: 'liquid-glass',
  },
  {
    id: 'obsidian',
    name: '曜石录音室',
    subtitle: '深空炭黑 · 专业声场',
    scheme: 'dark',
    preview: {
      bg: '#090b10',
      surface: '#12151e',
      accent: '#60a5fa',
      ink: '#f8fafc',
    },
  },
  {
    id: 'liquid-dark',
    name: '暗夜琉璃',
    subtitle: '深海晶透 · 冰银折光',
    scheme: 'dark',
    preview: {
      bg: '#07101f',
      surface: '#10203a',
      accent: '#38bdf8',
      ink: '#f4f8ff',
    },
    material: 'liquid-glass',
  },
];

export function isLiquidGlassPreset(id: string): boolean {
  return id === 'liquid-glass' || id === 'liquid-dark';
}

export const ACCENT_SWATCHES = [
  { label: '钴蓝', color: '#2563eb' },
  { label: '天青', color: '#0284c7' },
  { label: '翡翠', color: '#10b981' },
  { label: '琥珀金', color: '#d97706' },
  { label: '绯樱', color: '#e11d48' },
  { label: '紫罗兰', color: '#8b5cf6' },
] as const;

export const GLASS_OPACITY_MIN = 0.35;
export const GLASS_OPACITY_MAX = 0.95;
export const DEFAULT_GLASS_OPACITY = 0.7;
export const GLASS_OPACITY_PRESETS = [
  { label: '轻透', value: 0.5 },
  { label: '标准', value: 0.7 },
  { label: '凝实', value: 0.86 },
] as const;

export const THEME_STORAGE_KEY = 'kurakeep-theme';
export const APPEARANCE_STORAGE_KEY = 'kurakeep-appearance';

function clampNumber(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value));
}

export function sanitizeGlassOpacity(
  value: unknown,
  fallback = DEFAULT_GLASS_OPACITY,
): number {
  const raw =
    typeof value === 'number'
      ? value
      : typeof value === 'string' && value.trim() !== ''
        ? Number(value)
        : Number.NaN;
  const target = Number.isFinite(raw)
    ? raw
    : Number.isFinite(fallback)
      ? fallback
      : DEFAULT_GLASS_OPACITY;
  return (
    Math.round(
      clampNumber(target, GLASS_OPACITY_MIN, GLASS_OPACITY_MAX) * 100,
    ) / 100
  );
}

export interface AppearanceState {
  mode: ThemeMode;
  lightPreset: ThemePresetId;
  darkPreset: ThemePresetId;
  customAccent: string;
  ambientGlow: boolean;
  density: UIDensity;
  glassOpacity: number;
}

export const DEFAULT_APPEARANCE: AppearanceState = {
  mode: 'system',
  lightPreset: 'pure-light',
  darkPreset: 'obsidian',
  customAccent: '',
  ambientGlow: true,
  density: 'modern',
  glassOpacity: DEFAULT_GLASS_OPACITY,
};

const VALID_LIGHT = new Set<ThemePresetId>(
  THEME_PRESETS.filter((p) => p.scheme === 'light').map((p) => p.id),
);
const VALID_DARK = new Set<ThemePresetId>(
  THEME_PRESETS.filter((p) => p.scheme === 'dark').map((p) => p.id),
);
export const HEX_ACCENT_COLOR = /^#[0-9a-fA-F]{6}$/;

function readInitialMode(): ThemeMode {
  try {
    const saved = globalThis.localStorage?.getItem(THEME_STORAGE_KEY);
    return saved === 'light' || saved === 'dark' ? saved : 'system';
  } catch {
    return 'system';
  }
}

export function loadInitialAppearance(): AppearanceState {
  const mode = readInitialMode();
  try {
    const raw = JSON.parse(
      globalThis.localStorage?.getItem(APPEARANCE_STORAGE_KEY) || 'null',
    );
    if (raw && typeof raw === 'object') {
      const lightPreset: ThemePresetId = VALID_LIGHT.has(raw.lightPreset)
        ? raw.lightPreset
        : DEFAULT_APPEARANCE.lightPreset;
      const darkPreset: ThemePresetId = VALID_DARK.has(raw.darkPreset)
        ? raw.darkPreset
        : DEFAULT_APPEARANCE.darkPreset;
      const customAccent =
        typeof raw.customAccent === 'string' &&
        HEX_ACCENT_COLOR.test(raw.customAccent)
          ? raw.customAccent
          : '';
      const ambientGlow =
        typeof raw.ambientGlow === 'boolean'
          ? raw.ambientGlow
          : DEFAULT_APPEARANCE.ambientGlow;
      const density: UIDensity =
        raw.density === 'compact' ? 'compact' : 'modern';
      const glassOpacity = sanitizeGlassOpacity(
        raw.glassOpacity,
        DEFAULT_APPEARANCE.glassOpacity,
      );
      return {
        mode,
        lightPreset,
        darkPreset,
        customAccent,
        ambientGlow,
        density,
        glassOpacity,
      };
    }
  } catch {
    /* Optional browser preferences. */
  }
  return { ...DEFAULT_APPEARANCE, mode };
}

export function resolveAppearanceTokens(
  state: AppearanceState,
  systemDark: boolean,
) {
  const resolvedScheme: 'light' | 'dark' =
    state.mode === 'system' ? (systemDark ? 'dark' : 'light') : state.mode;
  const activePreset =
    resolvedScheme === 'dark' ? state.darkPreset : state.lightPreset;
  return { resolvedScheme, activePreset };
}

function pickOnAccentColor(hex: string): '#ffffff' | '#071324' {
  const rRaw = Number.parseInt(hex.slice(1, 3), 16) / 255;
  const gRaw = Number.parseInt(hex.slice(3, 5), 16) / 255;
  const bRaw = Number.parseInt(hex.slice(5, 7), 16) / 255;
  const toLinear = (c: number) =>
    c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  const lum =
    0.2126 * toLinear(rRaw) + 0.7152 * toLinear(gRaw) + 0.0722 * toLinear(bRaw);
  const whiteContrast = 1.05 / (lum + 0.05);
  const darkContrast = (lum + 0.05) / (0.00635 + 0.05);
  return whiteContrast >= darkContrast ? '#ffffff' : '#071324';
}

export function applyAppearanceToDOM(
  state: AppearanceState,
  systemDark: boolean,
) {
  if (typeof document === 'undefined') return;
  const root = document.documentElement;
  const { resolvedScheme, activePreset } = resolveAppearanceTokens(
    state,
    systemDark,
  );

  root.dataset.theme = resolvedScheme;
  root.dataset.preset = activePreset;
  root.dataset.density = state.density;
  root.dataset.ambient = state.ambientGlow ? 'on' : 'off';
  root.classList.toggle('dark', resolvedScheme === 'dark');

  if (state.customAccent && HEX_ACCENT_COLOR.test(state.customAccent)) {
    root.style.setProperty('--accent', state.customAccent);
    root.style.setProperty(
      '--on-accent',
      pickOnAccentColor(state.customAccent),
    );
    root.style.setProperty(
      '--soft',
      `color-mix(in srgb, ${state.customAccent} 14%, transparent)`,
    );
    root.style.setProperty(
      '--ambient-glow',
      `color-mix(in srgb, ${state.customAccent} 16%, transparent)`,
    );
  } else {
    root.style.removeProperty('--accent');
    root.style.removeProperty('--on-accent');
    root.style.removeProperty('--soft');
    root.style.removeProperty('--ambient-glow');
  }

  if (isLiquidGlassPreset(activePreset)) {
    const formatAlpha = (n: number) => String(Math.round(n * 1000) / 1000);
    const op = sanitizeGlassOpacity(state.glassOpacity, DEFAULT_GLASS_OPACITY);
    root.style.setProperty('--lg-opacity', formatAlpha(op));
    root.style.setProperty(
      '--lg-opacity-strong',
      formatAlpha(clampNumber(op + 0.16, 0.56, 0.96)),
    );
    root.style.setProperty(
      '--lg-opacity-subtle',
      formatAlpha(clampNumber(op - 0.14, 0.24, 0.82)),
    );
    root.style.setProperty(
      '--lg-opacity-header',
      formatAlpha(clampNumber(op + 0.06, 0.44, 0.94)),
    );
    root.style.setProperty(
      '--lg-opacity-player',
      formatAlpha(clampNumber(op + 0.1, 0.48, 0.95)),
    );
  } else {
    root.style.removeProperty('--lg-opacity');
    root.style.removeProperty('--lg-opacity-strong');
    root.style.removeProperty('--lg-opacity-subtle');
    root.style.removeProperty('--lg-opacity-header');
    root.style.removeProperty('--lg-opacity-player');
  }
}
