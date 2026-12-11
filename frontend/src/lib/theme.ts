import { useCallback, useEffect, useState } from 'react';
import {
  ACCENT_SWATCHES,
  APPEARANCE_STORAGE_KEY,
  DEFAULT_APPEARANCE,
  DEFAULT_GLASS_OPACITY,
  GLASS_OPACITY_MAX,
  GLASS_OPACITY_MIN,
  GLASS_OPACITY_PRESETS,
  HEX_ACCENT_COLOR,
  PRIVACY_CHANGE_EVENT,
  THEME_PRESETS,
  THEME_STORAGE_KEY,
  applyAppearanceToDOM,
  isLiquidGlassPreset,
  loadInitialAppearance,
  normalizePresetId,
  readPrivacyModePreference,
  resolveAppearanceTokens,
  sanitizeGlassOpacity,
  writePrivacyModePreference,
  type AppearanceState,
  type ThemeMode,
  type ThemePresetId,
  type ThemePresetMeta,
  type UIDensity,
} from './theme-presets';

export {
  ACCENT_SWATCHES,
  APPEARANCE_STORAGE_KEY,
  DEFAULT_APPEARANCE,
  DEFAULT_GLASS_OPACITY,
  GLASS_OPACITY_MAX,
  GLASS_OPACITY_MIN,
  GLASS_OPACITY_PRESETS,
  HEX_ACCENT_COLOR,
  PRIVACY_CHANGE_EVENT,
  THEME_PRESETS,
  THEME_STORAGE_KEY,
  applyAppearanceToDOM,
  isLiquidGlassPreset,
  loadInitialAppearance,
  normalizePresetId,
  readPrivacyModePreference,
  resolveAppearanceTokens,
  sanitizeGlassOpacity,
  writePrivacyModePreference,
};
export type {
  AppearanceState,
  ThemeMode,
  ThemePresetId,
  ThemePresetMeta,
  UIDensity,
};

function getSystemDarkMatches(): boolean {
  try {
    return typeof globalThis.matchMedia === 'function'
      ? globalThis.matchMedia('(prefers-color-scheme: dark)').matches
      : false;
  } catch {
    return false;
  }
}

// 首帧挂载前先同步一次主题变量，避免深色或琉璃模式出现首屏闪烁
if (typeof document !== 'undefined') {
  applyAppearanceToDOM(loadInitialAppearance(), getSystemDarkMatches());
}

export function useAppearance() {
  const [appearance, setAppearance] = useState<AppearanceState>(
    loadInitialAppearance,
  );
  const [systemDark, setSystemDark] = useState<boolean>(getSystemDarkMatches);

  useEffect(() => {
    if (typeof globalThis.matchMedia !== 'function') return;
    const media = globalThis.matchMedia('(prefers-color-scheme: dark)');
    const onChange = () => setSystemDark(media.matches);
    onChange();
    media.addEventListener('change', onChange);
    return () => media.removeEventListener('change', onChange);
  }, []);

  useEffect(() => {
    applyAppearanceToDOM(appearance, systemDark);
    try {
      globalThis.localStorage?.setItem(THEME_STORAGE_KEY, appearance.mode);
      globalThis.localStorage?.setItem(
        APPEARANCE_STORAGE_KEY,
        JSON.stringify({
          lightPreset: appearance.lightPreset,
          darkPreset: appearance.darkPreset,
          customAccent: appearance.customAccent,
          ambientGlow: appearance.ambientGlow,
          density: appearance.density,
          glassOpacity: appearance.glassOpacity,
          privacyMode: appearance.privacyMode,
        }),
      );
    } catch {
      /* Storage may be unavailable. */
    }
  }, [appearance, systemDark]);

  useEffect(() => {
    if (typeof window === 'undefined') return;
    const onPrivacyEvent = (event: Event) => {
      const next = Boolean((event as CustomEvent<boolean>).detail);
      setAppearance((prev) =>
        prev.privacyMode === next ? prev : { ...prev, privacyMode: next },
      );
    };
    window.addEventListener(PRIVACY_CHANGE_EVENT, onPrivacyEvent);
    return () => {
      window.removeEventListener(PRIVACY_CHANGE_EVENT, onPrivacyEvent);
    };
  }, []);

  const { resolvedScheme, activePreset } = resolveAppearanceTokens(
    appearance,
    systemDark,
  );

  const setMode = useCallback((mode: ThemeMode) => {
    setAppearance((prev) => ({ ...prev, mode }));
  }, []);

  const selectPreset = useCallback((presetId: ThemePresetId) => {
    const preset = THEME_PRESETS.find((p) => p.id === presetId);
    if (!preset) return;
    setAppearance((prev) => ({
      ...prev,
      mode: preset.scheme,
      lightPreset: preset.scheme === 'light' ? presetId : prev.lightPreset,
      darkPreset: preset.scheme === 'dark' ? presetId : prev.darkPreset,
    }));
  }, []);

  const bindSchemePreset = useCallback(
    (scheme: 'light' | 'dark', presetId: ThemePresetId) => {
      setAppearance((prev) => ({
        ...prev,
        lightPreset: scheme === 'light' ? presetId : prev.lightPreset,
        darkPreset: scheme === 'dark' ? presetId : prev.darkPreset,
      }));
    },
    [],
  );

  const setCustomAccent = useCallback((color: string) => {
    const clean = color.trim();
    setAppearance((prev) => ({
      ...prev,
      customAccent: HEX_ACCENT_COLOR.test(clean) ? clean : '',
    }));
  }, []);

  const setAmbientGlow = useCallback((ambientGlow: boolean) => {
    setAppearance((prev) => ({ ...prev, ambientGlow }));
  }, []);

  const setDensity = useCallback((density: UIDensity) => {
    setAppearance((prev) => ({ ...prev, density }));
  }, []);

  const setGlassOpacity = useCallback((value: number) => {
    const glassOpacity = sanitizeGlassOpacity(value, DEFAULT_GLASS_OPACITY);
    setAppearance((prev) => ({ ...prev, glassOpacity }));
  }, []);

  const setPrivacyMode = useCallback((privacyMode: boolean) => {
    setAppearance((prev) =>
      prev.privacyMode === privacyMode ? prev : { ...prev, privacyMode },
    );
    writePrivacyModePreference(privacyMode);
  }, []);

  const resetAppearance = useCallback(() => {
    setAppearance({ ...DEFAULT_APPEARANCE });
    writePrivacyModePreference(DEFAULT_APPEARANCE.privacyMode);
  }, []);

  return {
    appearance,
    resolvedScheme,
    activePreset,
    setMode,
    selectPreset,
    bindSchemePreset,
    setCustomAccent,
    setAmbientGlow,
    setDensity,
    setGlassOpacity,
    setPrivacyMode,
    resetAppearance,
  };
}

export function usePrivacyMode(): [boolean, (next: boolean) => void] {
  const [privacyMode, setLocal] = useState<boolean>(readPrivacyModePreference);

  useEffect(() => {
    if (typeof window === 'undefined') return;
    const onChange = (event: Event) => {
      const next = Boolean((event as CustomEvent<boolean>).detail);
      setLocal(next);
    };
    const onStorage = (event: StorageEvent) => {
      if (event.key === APPEARANCE_STORAGE_KEY) {
        setLocal(loadInitialAppearance().privacyMode);
      }
    };
    window.addEventListener(PRIVACY_CHANGE_EVENT, onChange);
    window.addEventListener('storage', onStorage);
    return () => {
      window.removeEventListener(PRIVACY_CHANGE_EVENT, onChange);
      window.removeEventListener('storage', onStorage);
    };
  }, []);

  const setPrivacy = useCallback((next: boolean) => {
    setLocal(next);
    writePrivacyModePreference(next);
  }, []);

  return [privacyMode, setPrivacy];
}

export type AppearanceController = ReturnType<typeof useAppearance>;
