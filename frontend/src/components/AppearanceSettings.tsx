import type { CSSProperties } from 'react';
import { RotateCcw, SlidersHorizontal, Palette } from 'lucide-react';
import {
  ACCENT_SWATCHES,
  GLASS_OPACITY_MAX,
  GLASS_OPACITY_MIN,
  GLASS_OPACITY_PRESETS,
  THEME_PRESETS,
  isLiquidGlassPreset,
  type AppearanceController,
  type ThemeMode,
  type UIDensity,
} from '../lib/theme';
import { ThemeCards } from './ThemePicker';
import {
  Badge,
  Button,
  Chip,
  Segmented,
  SettingGroup,
  SettingRow,
  Toggle,
} from './ui';

export interface AppearanceSettingsProps {
  controller: AppearanceController;
}

const MODE_OPTIONS = [
  { value: 'system', label: '跟随系统' },
  { value: 'light', label: '浅色' },
  { value: 'dark', label: '深色' },
] as const satisfies readonly { value: ThemeMode; label: string }[];

const DENSITY_OPTIONS = [
  { value: 'modern', label: '标准' },
  { value: 'compact', label: '紧凑' },
] as const satisfies readonly { value: UIDensity; label: string }[];

export function AppearanceSettings({ controller }: AppearanceSettingsProps) {
  const {
    appearance,
    resolvedScheme,
    activePreset,
    setMode,
    selectPreset,
    setCustomAccent,
    setAmbientGlow,
    setDensity,
    setGlassOpacity,
    resetAppearance,
  } = controller;

  const isLiquid = isLiquidGlassPreset(activePreset);
  const opacityPct = Math.round(appearance.glassOpacity * 100);
  const sliderPct =
    ((appearance.glassOpacity - GLASS_OPACITY_MIN) /
      (GLASS_OPACITY_MAX - GLASS_OPACITY_MIN)) *
    100;
  const activeMeta = THEME_PRESETS.find((p) => p.id === activePreset);
  const targetLiquidPreset =
    resolvedScheme === 'dark' ? 'liquid-dark' : 'liquid-glass';
  const customAccent = appearance.customAccent.toLowerCase();
  const isPresetAccent = ACCENT_SWATCHES.some(
    (sw) => sw.color.toLowerCase() === customAccent,
  );

  return (
    <div className="appearance-settings">
      <SettingGroup
        title="主题"
        icon={<Palette size={15} />}
        tone="brand"
        actions={
          <Button size="xs" variant="secondary" onClick={resetAppearance}>
            <RotateCcw size={13} aria-hidden="true" />
            恢复默认外观
          </Button>
        }
      >
        <div style={{ padding: '1rem 1.125rem', display: 'grid', gap: '0.75rem' }}>
          <ThemeCards controller={controller} />
          <div className="t-meta">主题会自动保存，所有页面即时生效。</div>
        </div>
        <SettingRow
          label="明暗模式"
          control={
            <>
              <Segmented
                ariaLabel="明暗模式"
                value={appearance.mode}
                options={MODE_OPTIONS}
                onChange={setMode}
              />
              <span className="t-meta">
                「跟随系统」按系统明暗在已选浅色主题与暗夜琉璃之间切换
              </span>
            </>
          }
        />
      </SettingGroup>

      <SettingGroup
        title="细节配置"
        icon={<SlidersHorizontal size={15} />}
        tone="coral"
      >
        <SettingRow
          label="界面密度"
          control={
            <Segmented
              ariaLabel="界面密度"
              value={appearance.density}
              options={DENSITY_OPTIONS}
              onChange={setDensity}
            />
          }
        />
        <SettingRow
          label="氛围光"
          control={
            <Toggle
              checked={appearance.ambientGlow}
              onChange={setAmbientGlow}
              label="背景光斑"
              description="关闭后仅保留底色渐变"
              ariaLabel="氛围光"
            />
          }
        />
        <SettingRow
          label="强调色"
          align="start"
          control={
            <div className="accent-row">
              <Chip
                active={!appearance.customAccent}
                onClick={() => setCustomAccent('')}
              >
                跟随主题
              </Chip>
              {ACCENT_SWATCHES.map((sw) => (
                <button
                  key={sw.color}
                  type="button"
                  className={`accent-dot${customAccent === sw.color.toLowerCase() ? ' active' : ''}`}
                  style={{ backgroundColor: sw.color }}
                  aria-label={`强调色 ${sw.label}`}
                  title={sw.label}
                  onClick={() => setCustomAccent(sw.color)}
                />
              ))}
              <label
                className={`accent-custom${appearance.customAccent && !isPresetAccent ? ' active' : ''}`}
                title="自定义强调色"
              >
                <input
                  type="color"
                  aria-label="自定义强调色"
                  value={
                    appearance.customAccent ||
                    activeMeta?.preview.accent ||
                    '#3b6fe4'
                  }
                  onChange={(e) => setCustomAccent(e.target.value)}
                />
                自定义
              </label>
            </div>
          }
        />
        <SettingRow
          label="玻璃透明度"
          align="start"
          control={
            <div className="range-wrap" style={{ flex: '1 1 100%', maxWidth: '32rem' }}>
              <div className="opt-row">
                {isLiquid ? (
                  <Badge variant="brand">琉璃折射生效中</Badge>
                ) : (
                  <button
                    type="button"
                    className="chip"
                    onClick={() => selectPreset(targetLiquidPreset)}
                  >
                    切换到液态玻璃主题后生效
                  </button>
                )}
                <span className="t-section tnum">{opacityPct}%</span>
              </div>
              <input
                type="range"
                className="range"
                min={Math.round(GLASS_OPACITY_MIN * 100)}
                max={Math.round(GLASS_OPACITY_MAX * 100)}
                step={1}
                aria-label="玻璃透明度调节"
                value={opacityPct}
                disabled={!isLiquid}
                style={{ '--range-pct': `${sliderPct.toFixed(1)}%` } as CSSProperties}
                onChange={(e) => setGlassOpacity(Number(e.target.value) / 100)}
              />
              <div className="range-scale" aria-hidden="true">
                <span>更通透 ({Math.round(GLASS_OPACITY_MIN * 100)}%)</span>
                <span>更实体 ({Math.round(GLASS_OPACITY_MAX * 100)}%)</span>
              </div>
              <div className="filters" role="group" aria-label="玻璃透明度预设">
                {GLASS_OPACITY_PRESETS.map((preset) => (
                  <Chip
                    key={preset.label}
                    active={
                      isLiquid &&
                      Math.abs(appearance.glassOpacity - preset.value) < 0.005
                    }
                    onClick={() => isLiquid && setGlassOpacity(preset.value)}
                    title={`${preset.label}（${Math.round(preset.value * 100)}%）`}
                  >
                    {preset.label} {Math.round(preset.value * 100)}%
                  </Chip>
                ))}
              </div>
            </div>
          }
        />
      </SettingGroup>
    </div>
  );
}
