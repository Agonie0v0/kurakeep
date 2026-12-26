export type ThemeMode = 'system' | 'light' | 'dark';

export type ThemePresetId =
  | 'liquid-glass'
  | 'liquid-aurora'
  | 'liquid-dusk'
  | 'sakura-mist'
  | 'pure-light'
  | 'warm-parchment'
  | 'liquid-dark'
  | 'midnight-emerald'
  | 'velvet-crimson'
  | 'obsidian-amber'
  // 旧版预设：仅用于读取历史本地存储，会被映射到合法预设（见 normalizePresetId）
  | 'obsidian';

export type UIDensity = 'modern' | 'compact';

export interface ThemePresetMeta {
  id: ThemePresetId;
  name: string;
  subtitle: string;
  scheme: 'light' | 'dark';
  /** 兼容旧调用方的十六进制近似色（取色器、迷你预览） */
  preview: {
    bg: string;
    surface: string;
    accent: string;
    ink: string;
  };
  /** 主题预览卡背景（OKLCH 渐变，与 themes.css 的光斑一致） */
  previewBg: string;
  /** 主题预览卡强调色条（OKLCH） */
  previewAccent: string;
  /** 与 themes.css 对齐的精确十六进制强调色（供 Favicon 等无 CSS 变量上下文同步） */
  accentHex: string;
  material?: 'liquid-glass';
}

export const THEME_PRESETS: readonly ThemePresetMeta[] = [
  {
    id: 'liquid-glass',
    name: '默认浅色',
    subtitle: '浅色玻璃 · 蓝调',
    scheme: 'light',
    preview: {
      bg: '#f6f7fc',
      surface: '#ffffff',
      accent: '#2563eb',
      ink: '#0f1626',
    },
    previewBg:
      'linear-gradient(135deg, #fff7ed 0%, #eff6ff 55%, #fdf2f8 100%)',
    previewAccent: '#2563eb',
    accentHex: '#2563eb',
    material: 'liquid-glass',
  },
  {
    id: 'liquid-aurora',
    name: '薄荷浅绿',
    subtitle: '浅色玻璃 · 青绿',
    scheme: 'light',
    preview: {
      bg: '#dcf3ee',
      surface: '#f3fbf9',
      accent: '#13867d',
      ink: '#12202a',
    },
    previewBg:
      'radial-gradient(circle at 20% 20%, oklch(0.86 0.11 190), transparent 60%), radial-gradient(circle at 85% 30%, oklch(0.88 0.1 150), transparent 60%), oklch(0.95 0.03 200)',
    previewAccent: 'oklch(0.52 0.12 185)',
    accentHex: '#0d9488',
    material: 'liquid-glass',
  },
  {
    id: 'liquid-dusk',
    name: '暖霞浅粉',
    subtitle: '浅色玻璃 · 暖橙',
    scheme: 'light',
    preview: {
      bg: '#fbe6dc',
      surface: '#fff6f2',
      accent: '#d9503f',
      ink: '#2a1a20',
    },
    previewBg:
      'radial-gradient(circle at 20% 20%, oklch(0.9 0.09 55), transparent 60%), radial-gradient(circle at 85% 30%, oklch(0.88 0.1 340), transparent 60%), oklch(0.95 0.03 20)',
    previewAccent: 'oklch(0.58 0.19 28)',
    accentHex: '#ea580c',
    material: 'liquid-glass',
  },
  {
    id: 'sakura-mist',
    name: '浅樱柔白',
    subtitle: '浅色玻璃 · 樱粉',
    scheme: 'light',
    preview: {
      bg: '#fbe9f0',
      surface: '#ffffff',
      accent: '#d62865',
      ink: '#2a1620',
    },
    previewBg:
      'radial-gradient(circle at 20% 20%, oklch(0.89 0.09 350), transparent 60%), radial-gradient(circle at 85% 30%, oklch(0.92 0.06 15), transparent 60%), oklch(0.97 0.015 350)',
    previewAccent: 'oklch(0.56 0.21 358)',
    accentHex: '#d62865',
    material: 'liquid-glass',
  },
  {
    id: 'pure-light',
    name: '纯净浅蓝',
    subtitle: '浅色纯底 · 清爽',
    scheme: 'light',
    preview: {
      bg: '#eef3fb',
      surface: '#ffffff',
      accent: '#3b6fe4',
      ink: '#141a2e',
    },
    previewBg:
      'linear-gradient(135deg, oklch(0.96 0.02 238), oklch(0.93 0.035 255))',
    previewAccent: 'oklch(0.56 0.19 258)',
    accentHex: '#1d4ed8',
  },
  {
    id: 'warm-parchment',
    name: '暖白纸感',
    subtitle: '浅色纯底 · 护眼',
    scheme: 'light',
    preview: {
      bg: '#f1e8d8',
      surface: '#fcf9f2',
      accent: '#b45309',
      ink: '#261f17',
    },
    previewBg:
      'linear-gradient(135deg, oklch(0.95 0.025 82), oklch(0.9 0.04 74))',
    previewAccent: 'oklch(0.55 0.16 55)',
    accentHex: '#b45309',
  },
  {
    id: 'liquid-dark',
    name: '默认深色',
    subtitle: '深色玻璃 · 蓝调',
    scheme: 'dark',
    preview: {
      bg: '#060912',
      surface: '#161e34',
      accent: '#60a5fa',
      ink: '#f4f7ff',
    },
    previewBg:
      'linear-gradient(135deg, #090d1a 0%, #172554 55%, #3b0764 100%)',
    previewAccent: '#60a5fa',
    accentHex: '#60a5fa',
    material: 'liquid-glass',
  },
  {
    id: 'midnight-emerald',
    name: '深海青绿',
    subtitle: '深色玻璃 · 青绿',
    scheme: 'dark',
    preview: {
      bg: '#0b181b',
      surface: '#15292e',
      accent: '#2dd4bf',
      ink: '#e6f7f4',
    },
    previewBg:
      'radial-gradient(circle at 20% 20%, oklch(0.42 0.11 178), transparent 60%), radial-gradient(circle at 85% 30%, oklch(0.36 0.09 195), transparent 60%), oklch(0.16 0.025 192)',
    previewAccent: 'oklch(0.76 0.14 176)',
    accentHex: '#2dd4bf',
    material: 'liquid-glass',
  },
  {
    id: 'velvet-crimson',
    name: '暗夜绯红',
    subtitle: '深色玻璃 · 绯红',
    scheme: 'dark',
    preview: {
      bg: '#180f18',
      surface: '#281a27',
      accent: '#fb7185',
      ink: '#faedf3',
    },
    previewBg:
      'radial-gradient(circle at 20% 20%, oklch(0.38 0.14 352), transparent 60%), radial-gradient(circle at 85% 30%, oklch(0.32 0.12 320), transparent 60%), oklch(0.16 0.03 335)',
    previewAccent: 'oklch(0.71 0.18 12)',
    accentHex: '#fb7185',
    material: 'liquid-glass',
  },
  {
    id: 'obsidian-amber',
    name: '炭黑暖金',
    subtitle: '深色纯底 · 暖金',
    scheme: 'dark',
    preview: {
      bg: '#14120f',
      surface: '#24201b',
      accent: '#f59e0b',
      ink: '#f7f2e9',
    },
    previewBg:
      'linear-gradient(145deg, oklch(0.18 0.02 65), oklch(0.24 0.04 72))',
    previewAccent: 'oklch(0.76 0.17 75)',
    accentHex: '#f59e0b',
  },
];

export const LIQUID_GLASS_PRESETS: ReadonlySet<string> = new Set([
  'liquid-glass',
  'liquid-aurora',
  'liquid-dusk',
  'sakura-mist',
  'liquid-dark',
  'midnight-emerald',
  'velvet-crimson',
]);

/** 浅色与深色玻璃材质预设集合（透明度滑块仅对它们生效） */
export function isLiquidGlassPreset(id: string): boolean {
  return LIQUID_GLASS_PRESETS.has(id);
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
export const DEFAULT_GLASS_OPACITY = 0.56;
export const GLASS_OPACITY_PRESETS = [
  { label: '轻透', value: 0.4 },
  { label: '标准', value: 0.56 },
  { label: '凝实', value: 0.82 },
] as const;

export const THEME_STORAGE_KEY = 'kurakeep-theme';
export const APPEARANCE_STORAGE_KEY = 'kurakeep-appearance';
export const PRIVACY_CHANGE_EVENT = 'kk:privacy-change';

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
  privacyMode: boolean;
}

export type SharedAppearance = Omit<AppearanceState, 'privacyMode'>;

export interface AppearanceProfile {
  revision: number;
  appearance: SharedAppearance;
}

export const DEFAULT_APPEARANCE: AppearanceState = {
  mode: 'light',
  lightPreset: 'liquid-glass',
  darkPreset: 'liquid-dark',
  customAccent: '',
  ambientGlow: true,
  density: 'modern',
  glassOpacity: DEFAULT_GLASS_OPACITY,
  privacyMode: false,
};

const VALID_LIGHT = new Set<ThemePresetId>(
  THEME_PRESETS.filter((p) => p.scheme === 'light').map((p) => p.id),
);
const VALID_DARK = new Set<ThemePresetId>(
  THEME_PRESETS.filter((p) => p.scheme === 'dark').map((p) => p.id),
);
export const HEX_ACCENT_COLOR = /^#[0-9a-fA-F]{6}$/;

/** 将任意（含历史）预设值映射为对应明暗方案下的合法预设 */
export function normalizePresetId(
  value: unknown,
  scheme: 'light' | 'dark',
): ThemePresetId {
  const valid = scheme === 'light' ? VALID_LIGHT : VALID_DARK;
  if (typeof value === 'string' && valid.has(value as ThemePresetId)) {
    return value as ThemePresetId;
  }
  // 旧版「曜石录音室」等深色值 → 暗夜琉璃
  return scheme === 'light'
    ? DEFAULT_APPEARANCE.lightPreset
    : DEFAULT_APPEARANCE.darkPreset;
}

function readInitialMode(): ThemeMode {
  try {
    const saved = globalThis.localStorage?.getItem(THEME_STORAGE_KEY);
    if (saved === 'light' || saved === 'dark' || saved === 'system') {
      return saved;
    }
    return DEFAULT_APPEARANCE.mode;
  } catch {
    return DEFAULT_APPEARANCE.mode;
  }
}

export function loadInitialAppearance(): AppearanceState {
  const mode = readInitialMode();
  try {
    const raw = JSON.parse(
      globalThis.localStorage?.getItem(APPEARANCE_STORAGE_KEY) || 'null',
    );
    if (raw && typeof raw === 'object') {
      const lightPreset = normalizePresetId(raw.lightPreset, 'light');
      const darkPreset = normalizePresetId(raw.darkPreset, 'dark');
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
      // 旧版默认透明度 0.7 视为未自定义，迁移到新默认值
      const glassOpacity =
        raw.glassOpacity === 0.7 && !raw.version
          ? DEFAULT_APPEARANCE.glassOpacity
          : sanitizeGlassOpacity(
              raw.glassOpacity,
              DEFAULT_APPEARANCE.glassOpacity,
            );
      const privacyMode =
        typeof raw.privacyMode === 'boolean'
          ? raw.privacyMode
          : DEFAULT_APPEARANCE.privacyMode;
      return {
        mode,
        lightPreset,
        darkPreset,
        customAccent,
        ambientGlow,
        density,
        glassOpacity,
        privacyMode,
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

function mixHex(hexA: string, hexB: string, weightB: number): string {
  const parse = (hex: string) => [
    Number.parseInt(hex.slice(1, 3), 16),
    Number.parseInt(hex.slice(3, 5), 16),
    Number.parseInt(hex.slice(5, 7), 16),
  ];
  const [r1, g1, b1] = parse(hexA);
  const [r2, g2, b2] = parse(hexB);
  const t = Math.min(1, Math.max(0, weightB));
  const ch = (a: number, b: number) =>
    Math.round(a * (1 - t) + b * t)
      .toString(16)
      .padStart(2, '0');
  return `#${ch(r1 ?? 0, r2 ?? 0)}${ch(g1 ?? 0, g2 ?? 0)}${ch(b1 ?? 0, b2 ?? 0)}`;
}

function buildFaviconDataUrl(accentHex: string): string {
  const fg = pickOnAccentColor(accentHex);
  const stop2 = mixHex(accentHex, '#000000', 0.12);
  const svg =
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32" fill="none">` +
    `<defs><linearGradient id="g" x1="0" y1="0" x2="32" y2="32" gradientUnits="userSpaceOnUse">` +
    `<stop offset="0%" stop-color="${accentHex}"/><stop offset="100%" stop-color="${stop2}"/>` +
    `</linearGradient></defs>` +
    `<rect width="32" height="32" rx="8" fill="url(#g)"/>` +
    `<g transform="translate(16 16) scale(0.84) translate(-16 -16)">` +
    `<rect x="4.8" y="5" width="4.6" height="22" rx="2.3" fill="${fg}"/>` +
    `<path d="M19.6 5H25.4L16.6 16L25.4 27H19.6L11 16.7V15.3L19.6 5Z" fill="${fg}"/>` +
    `<path d="M20.6 15.49L26.4 11.81Q27.2 11.3 27.2 12.3V19.7Q27.2 20.7 26.4 20.19L20.6 16.51Q19.8 16 20.6 15.49Z" fill="${fg}"/>` +
    `</g></svg>`;
  return `data:image/svg+xml,${encodeURIComponent(svg)}`;
}

function syncDocumentThemeColor(statusBarHex: string): void {
  if (typeof document === 'undefined' || !document.head) return;
  const metas = Array.from(
    document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]'),
  );
  if (metas.length === 0) {
    const meta = document.createElement('meta');
    meta.name = 'theme-color';
    meta.content = statusBarHex;
    document.head.appendChild(meta);
    return;
  }
  for (const meta of metas) {
    meta.content = statusBarHex;
  }
}

function syncDocumentFavicon(accentHex: string): void {
  if (typeof document === 'undefined' || !document.head) return;
  let link = document.querySelector<HTMLLinkElement>(
    'link#kk-favicon, link[rel*="icon"]',
  );
  if (!link) {
    link = document.createElement('link');
    link.id = 'kk-favicon';
    link.rel = 'icon';
    link.type = 'image/svg+xml';
    document.head.appendChild(link);
  } else if (!link.id) {
    link.id = 'kk-favicon';
  }
  link.href = buildFaviconDataUrl(accentHex);
}

export function readPrivacyModePreference(): boolean {
  if (typeof document !== 'undefined' && document.documentElement.dataset.privacy) {
    return document.documentElement.dataset.privacy === 'on';
  }
  return loadInitialAppearance().privacyMode;
}

export function writePrivacyModePreference(next: boolean): void {
  if (typeof document !== 'undefined') {
    document.documentElement.dataset.privacy = next ? 'on' : 'off';
  }
  try {
    const raw = JSON.parse(
      globalThis.localStorage?.getItem(APPEARANCE_STORAGE_KEY) || '{}',
    );
    const merged = raw && typeof raw === 'object' ? { ...raw, privacyMode: next } : { privacyMode: next };
    globalThis.localStorage?.setItem(
      APPEARANCE_STORAGE_KEY,
      JSON.stringify(merged),
    );
  } catch {
    /* Storage may be unavailable. */
  }
  if (typeof window !== 'undefined') {
    window.dispatchEvent(
      new CustomEvent<boolean>(PRIVACY_CHANGE_EVENT, { detail: next }),
    );
  }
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
  root.dataset.privacy = state.privacyMode ? 'on' : 'off';
  root.classList.toggle('dark', resolvedScheme === 'dark');
  root.style.colorScheme = resolvedScheme;

  const presetMeta = THEME_PRESETS.find((p) => p.id === activePreset);
  const statusBarHex =
    presetMeta?.preview.bg ??
    (resolvedScheme === 'dark' ? '#060912' : '#f6f7fc');
  let activeAccentHex = presetMeta?.accentHex ?? '#087d72';

  if (state.customAccent && HEX_ACCENT_COLOR.test(state.customAccent)) {
    const c = state.customAccent;
    activeAccentHex = c;
    root.style.setProperty('--accent', c);
    root.style.setProperty('--on-accent', pickOnAccentColor(c));
    root.style.setProperty(
      '--accent-hover',
      `color-mix(in srgb, ${c} 86%, #000000)`,
    );
    root.style.setProperty(
      '--accent-soft',
      `color-mix(in srgb, ${c} 12%, transparent)`,
    );
    root.style.setProperty(
      '--accent-ink',
      resolvedScheme === 'dark'
        ? `color-mix(in srgb, ${c} 80%, #ffffff)`
        : `color-mix(in srgb, ${c} 32%, #052620)`,
    );
    root.style.setProperty(
      '--accent-line',
      `color-mix(in srgb, ${c} 34%, transparent)`,
    );
    root.style.setProperty('--soft', 'var(--accent-soft)');
  } else {
    root.style.removeProperty('--accent');
    root.style.removeProperty('--on-accent');
    root.style.removeProperty('--accent-hover');
    root.style.removeProperty('--accent-soft');
    root.style.removeProperty('--accent-ink');
    root.style.removeProperty('--accent-line');
    root.style.removeProperty('--soft');
  }

  if (isLiquidGlassPreset(activePreset)) {
    const op = sanitizeGlassOpacity(state.glassOpacity, DEFAULT_GLASS_OPACITY);
    root.style.setProperty('--lg-opacity', String(Math.round(op * 1000) / 1000));
  } else {
    root.style.removeProperty('--lg-opacity');
  }

  syncDocumentFavicon(activeAccentHex);
  syncDocumentThemeColor(statusBarHex);
}
