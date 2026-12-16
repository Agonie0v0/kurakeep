import type { CSSProperties } from 'react';
import { Palette, RotateCcw } from 'lucide-react';
import {
  ACCENT_SWATCHES,
  GLASS_OPACITY_MAX,
  GLASS_OPACITY_MIN,
  THEME_PRESETS,
  isLiquidGlassPreset,
  type AppearanceController,
  type ThemeMode,
  type UIDensity,
} from '../lib/theme';
import { Button, Chip, Segmented } from './ui';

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
    activePreset,
    setMode,
    selectPreset,
    setCustomAccent,
    setAmbientGlow,
    setDensity,
    setGlassOpacity,
    resetAppearance,
    syncStatus,
    receiveProfile,
  } = controller;

  const isLiquid = isLiquidGlassPreset(activePreset);
  const opacityPct = Math.round(appearance.glassOpacity * 100);
  const sliderPct =
    ((appearance.glassOpacity - GLASS_OPACITY_MIN) /
      (GLASS_OPACITY_MAX - GLASS_OPACITY_MIN)) *
    100;
  const activeMeta = THEME_PRESETS.find((p) => p.id === activePreset);
  const customAccent = appearance.customAccent.toLowerCase();
  const isPresetAccent = ACCENT_SWATCHES.some(
    (sw) => sw.color.toLowerCase() === customAccent,
  );

  return (
    <div className="appearance-studio">
      <div className="appearance-studio-head">
        <div className="appearance-studio-title-wrap">
          <Palette size={16} className="u-accent" aria-hidden="true" />
          <h2 className="appearance-studio-title">外观与主题</h2>
        </div>
        <div className="appearance-studio-head-right">
          <Button size="xs" variant="secondary" onClick={resetAppearance}>
            <RotateCcw size={13} aria-hidden="true" />
            恢复默认
          </Button>
        </div>
      </div>

      <div className="t-meta" role="status" data-testid="appearance-sync">
        {syncStatus === 'error' ? <>
          <span className="u-warn">外观同步失败，已暂存到本机。</span>{' '}
          <Button size="sm" onClick={() => receiveProfile()}>重试同步</Button>
        </> : syncStatus === 'synced' ? '已与服务器同步' : '正在同步外观…'}
        {' '}登录同一台服务器的设备共享外观。跟随系统时，各设备自行切换深浅色。封面隐私按设备设置。
      </div>

      <div className="appearance-preset-grid" role="group" aria-label="主题预设">
        {THEME_PRESETS.map((preset) => {
          const selected = activePreset === preset.id;
          const chromeBg = `color-mix(in srgb, ${preset.preview.surface} 86%, transparent)`;
          const cardInnerBg = `color-mix(in srgb, ${preset.preview.surface} 72%, transparent)`;

          return (
            <button
              key={preset.id}
              type="button"
              className="appearance-preset-card"
              aria-pressed={selected}
              title={`${preset.name} · ${preset.subtitle}`}
              data-testid={`theme-${preset.id}`}
              onClick={() => selectPreset(preset.id)}
            >
              <div
                className="appearance-mini-ui"
                style={{ background: preset.previewBg }}
                aria-hidden="true"
              >
                <div
                  className="appearance-mini-rail"
                  style={{ background: chromeBg }}
                />
                <div className="appearance-mini-main">
                  <div
                    className="appearance-mini-top"
                    style={{ background: chromeBg }}
                  />
                  <div
                    className="appearance-mini-body"
                    style={{ background: cardInnerBg }}
                  >
                    <div
                      className="appearance-mini-pill"
                      style={{ background: preset.previewAccent }}
                    />
                  </div>
                </div>
              </div>
              <div className="appearance-preset-foot">
                <span className="appearance-preset-name">{preset.name}</span>
                <span
                  className="appearance-preset-dot"
                  style={{ background: preset.previewAccent }}
                  aria-hidden="true"
                />
              </div>
            </button>
          );
        })}
      </div>

      <div className="appearance-control-bar">
        <div className="appearance-opacity-ctl">
          <label className="appearance-ctl-label" htmlFor="appearance-glass-opacity">
            界面透明度
          </label>
          <input
            id="appearance-glass-opacity"
            type="range"
            className="range"
            min={Math.round(GLASS_OPACITY_MIN * 100)}
            max={Math.round(GLASS_OPACITY_MAX * 100)}
            step={1}
            aria-label="界面透明度"
            value={opacityPct}
            disabled={!isLiquid}
            style={{ '--range-pct': `${sliderPct.toFixed(1)}%` } as CSSProperties}
            onChange={(e) => setGlassOpacity(Number(e.target.value) / 100)}
          />
          <span className="appearance-opacity-val">{opacityPct}%</span>
          {!isLiquid && <span className="t-meta">此主题使用纯色背景</span>}
        </div>

        <span className="appearance-ctl-sep" aria-hidden="true" />

        <div className="appearance-ctl-group">
          <span className="appearance-ctl-label">界面密度</span>
          <Segmented
            ariaLabel="界面密度"
            value={appearance.density}
            options={DENSITY_OPTIONS}
            onChange={setDensity}
          />
        </div>

        <span className="appearance-ctl-sep" aria-hidden="true" />

        <div className="appearance-ctl-group">
          <span className="appearance-ctl-label">背景光效</span>
          <button
            type="button"
            role="switch"
            className="switch"
            aria-checked={appearance.ambientGlow}
            aria-label="背景光效"
            onClick={() => setAmbientGlow(!appearance.ambientGlow)}
          >
            <i />
          </button>
        </div>
      </div>

      <div className="appearance-control-subbar">
        <div className="appearance-ctl-group">
          <span className="appearance-ctl-label">明暗模式</span>
          <Segmented
            ariaLabel="明暗模式"
            value={appearance.mode}
            options={MODE_OPTIONS}
            onChange={setMode}
          />
        </div>

        <div className="accent-row" role="group" aria-label="强调色">
          <span className="appearance-ctl-label">强调色</span>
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
                activeMeta?.accentHex ||
                activeMeta?.preview.accent ||
                '#087d72'
              }
              onChange={(e) => setCustomAccent(e.target.value)}
            />
            自定义
          </label>
        </div>
      </div>
    </div>
  );
}
