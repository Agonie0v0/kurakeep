import type { CSSProperties } from 'react';
import {
  Check,
  Monitor,
  Moon,
  RotateCcw,
  SlidersHorizontal,
  Sun,
  SunMoon,
} from 'lucide-react';
import {
  ACCENT_SWATCHES,
  GLASS_OPACITY_MAX,
  GLASS_OPACITY_MIN,
  GLASS_OPACITY_PRESETS,
  THEME_PRESETS,
  isLiquidGlassPreset,
  type AppearanceController,
} from '../lib/theme';
import { Badge, Button, SettingGroup, Toggle } from './ui';

export interface AppearanceSettingsProps {
  controller: AppearanceController;
}

export function AppearanceSettings({ controller }: AppearanceSettingsProps) {
  const {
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
    resetAppearance,
  } = controller;

  const isLiquid = isLiquidGlassPreset(activePreset);
  const opacityPct = Math.round(appearance.glassOpacity * 100);
  const sliderPct =
    ((appearance.glassOpacity - GLASS_OPACITY_MIN) /
      (GLASS_OPACITY_MAX - GLASS_OPACITY_MIN)) *
    100;

  const lightPresets = THEME_PRESETS.filter((p) => p.scheme === 'light');
  const darkPresets = THEME_PRESETS.filter((p) => p.scheme === 'dark');
  const targetLiquidPreset =
    resolvedScheme === 'dark' ? 'liquid-dark' : 'liquid-glass';

  return (
    <div className="appearance-settings">
      <SettingGroup
        title="明暗模式"
        icon={<SunMoon size={15} />}
        tone="brand"
        actions={
          <Button size="xs" variant="secondary" onClick={resetAppearance}>
            <RotateCcw size={13} aria-hidden="true" />
            恢复默认外观
          </Button>
        }
      >
        <div style={{ padding: '1rem 1.125rem' }}>
          <div
            className="appearance-mode-cards"
            role="group"
            aria-label="明暗模式"
          >
            {(
              [
                ['system', '跟随系统', Monitor],
                ['light', '浅色', Sun],
                ['dark', '深色', Moon],
              ] as const
            ).map(([id, title, Icon]) => (
              <button
                key={id}
                type="button"
                className={`appearance-mode-card ${appearance.mode === id ? 'active' : ''}`}
                aria-pressed={appearance.mode === id}
                onClick={() => setMode(id)}
              >
                <Icon size={16} aria-hidden="true" />
                <strong>{title}</strong>
                {appearance.mode === id ? (
                  <span className="appearance-mode-check">
                    <Check size={15} aria-hidden="true" />
                  </span>
                ) : null}
              </button>
            ))}
          </div>
        </div>
      </SettingGroup>

      <div className="kk-split-2">
        <SettingGroup title="浅色主题" icon={<Sun size={15} />} tone="warn">
          <div style={{ padding: '0.875rem 1rem' }}>
            <div
              className="appearance-gallery"
              style={{
                gridTemplateColumns: 'repeat(auto-fit, minmax(11rem, 1fr))',
              }}
            >
              {lightPresets.map((preset) => {
                const isCurrent = activePreset === preset.id;
                const isDayDefault = appearance.lightPreset === preset.id;
                return (
                  <div
                    key={preset.id}
                    className={`appearance-theme-card ${isCurrent ? 'active' : ''}`}
                  >
                    <button
                      type="button"
                      className="appearance-card-trigger"
                      onClick={() => selectPreset(preset.id)}
                    >
                      <div
                        className="appearance-card-canvas"
                        data-material={preset.material}
                        style={{
                          background: preset.preview.bg,
                          color: preset.preview.ink,
                        }}
                      >
                        <div
                          className="mock-nav"
                          style={{ background: preset.preview.surface }}
                        >
                          <span
                            className="mock-dot"
                            style={{ background: preset.preview.accent }}
                          />
                          <span className="mock-line short" />
                        </div>
                        <div
                          className="mock-card"
                          style={{ background: preset.preview.surface }}
                        >
                          <span
                            className="mock-btn"
                            style={{ background: preset.preview.accent }}
                          />
                          <span className="mock-line" />
                          <span className="mock-line mid" />
                        </div>
                      </div>
                      <div className="appearance-card-meta">
                        <strong>{preset.name}</strong>
                        {isCurrent ? (
                          <span
                            aria-label="当前主题"
                            style={{
                              color: 'var(--accent)',
                              display: 'inline-flex',
                              alignItems: 'center',
                            }}
                          >
                            <Check size={15} aria-hidden="true" />
                          </span>
                        ) : null}
                      </div>
                    </button>
                    <div className="appearance-card-foot">
                      <button
                        type="button"
                        className="text-button"
                        style={{
                          color: isDayDefault ? 'var(--accent)' : 'var(--muted)',
                          fontWeight: isDayDefault ? 650 : 500,
                        }}
                        onClick={() => bindSchemePreset('light', preset.id)}
                      >
                        {isDayDefault ? '✓ 日间首选' : '设为日间首选'}
                      </button>
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        </SettingGroup>

        <SettingGroup title="深色主题" icon={<Moon size={15} />} tone="violet">
          <div style={{ padding: '0.875rem 1rem' }}>
            <div
              className="appearance-gallery"
              style={{
                gridTemplateColumns: 'repeat(auto-fit, minmax(11rem, 1fr))',
              }}
            >
              {darkPresets.map((preset) => {
                const isCurrent = activePreset === preset.id;
                const isNightDefault = appearance.darkPreset === preset.id;
                return (
                  <div
                    key={preset.id}
                    className={`appearance-theme-card ${isCurrent ? 'active' : ''}`}
                  >
                    <button
                      type="button"
                      className="appearance-card-trigger"
                      onClick={() => selectPreset(preset.id)}
                    >
                      <div
                        className="appearance-card-canvas"
                        data-material={preset.material}
                        style={{
                          background: preset.preview.bg,
                          color: preset.preview.ink,
                        }}
                      >
                        <div
                          className="mock-nav"
                          style={{ background: preset.preview.surface }}
                        >
                          <span
                            className="mock-dot"
                            style={{ background: preset.preview.accent }}
                          />
                          <span className="mock-line short" />
                        </div>
                        <div
                          className="mock-card"
                          style={{ background: preset.preview.surface }}
                        >
                          <span
                            className="mock-btn"
                            style={{ background: preset.preview.accent }}
                          />
                          <span className="mock-line" />
                          <span className="mock-line mid" />
                        </div>
                      </div>
                      <div className="appearance-card-meta">
                        <strong>{preset.name}</strong>
                        {isCurrent ? (
                          <span
                            aria-label="当前主题"
                            style={{
                              color: 'var(--accent)',
                              display: 'inline-flex',
                              alignItems: 'center',
                            }}
                          >
                            <Check size={15} aria-hidden="true" />
                          </span>
                        ) : null}
                      </div>
                    </button>
                    <div className="appearance-card-foot">
                      <button
                        type="button"
                        className="text-button"
                        style={{
                          color: isNightDefault ? 'var(--accent)' : 'var(--muted)',
                          fontWeight: isNightDefault ? 650 : 500,
                        }}
                        onClick={() => bindSchemePreset('dark', preset.id)}
                      >
                        {isNightDefault ? '✓ 夜间首选' : '设为夜间首选'}
                      </button>
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        </SettingGroup>
      </div>

      <SettingGroup
        title="细节配置"
        icon={<SlidersHorizontal size={15} />}
        tone="coral"
      >
        <div className="settings-bento-grid">
          <div className="settings-switch-card">
            <Toggle
              label="环境氛围流光"
              checked={appearance.ambientGlow}
              onChange={setAmbientGlow}
              ariaLabel="环境氛围流光"
            />
          </div>

          <div className="settings-field">
            <span className="settings-field-label">界面排版密度</span>
            <div
              className="theme-density-switch"
              role="group"
              aria-label="信息密度模式"
            >
              <button
                type="button"
                aria-pressed={appearance.density === 'modern'}
                onClick={() => setDensity('modern')}
              >
                现代标准
              </button>
              <button
                type="button"
                aria-pressed={appearance.density === 'compact'}
                onClick={() => setDensity('compact')}
              >
                紧凑高密
              </button>
            </div>
          </div>

          <div className="settings-field">
            <span className="settings-field-label">主题强调色</span>
            <div className="accent-swatch-row large" style={{ width: '100%' }}>
              {ACCENT_SWATCHES.map((sw) => (
                <button
                  key={sw.color}
                  type="button"
                  className={`accent-dot ${
                    appearance.customAccent.toLowerCase() ===
                    sw.color.toLowerCase()
                      ? 'active'
                      : ''
                  }`}
                  style={{ backgroundColor: sw.color }}
                  aria-label={`强调色 ${sw.label}`}
                  title={sw.label}
                  onClick={() => setCustomAccent(sw.color)}
                />
              ))}
              <label
                className={`accent-custom-pick ${
                  appearance.customAccent &&
                  !ACCENT_SWATCHES.some(
                    (sw) =>
                      sw.color.toLowerCase() ===
                      appearance.customAccent.toLowerCase(),
                  )
                    ? 'active'
                    : ''
                }`}
                title="自定义强调色"
              >
                <input
                  type="color"
                  aria-label="自定义强调色选择器"
                  value={
                    appearance.customAccent ||
                    THEME_PRESETS.find((p) => p.id === activePreset)?.preview
                      .accent ||
                    '#2563eb'
                  }
                  onChange={(e) => setCustomAccent(e.target.value)}
                />
                <span>自定义</span>
              </label>
              <button
                type="button"
                className={`appearance-preset-follow-btn ${!appearance.customAccent ? 'active' : ''}`}
                aria-pressed={!appearance.customAccent}
                onClick={() => setCustomAccent('')}
              >
                跟随色板
              </button>
            </div>
          </div>

          <div className="settings-field">
            <div className="appearance-detail-head kk-bar">
              <span className="settings-field-label">Liquid Glass 透明度</span>
              <div className="kk-bar-group">
                {isLiquid ? (
                  <Badge variant="brand">琉璃折射生效中</Badge>
                ) : (
                  <button
                    type="button"
                    className="appearance-preset-follow-btn"
                    onClick={() => selectPreset(targetLiquidPreset)}
                  >
                    切换到液态琉璃预览
                  </button>
                )}
                <span className="appearance-glass-opacity-val">
                  {opacityPct}%
                </span>
              </div>
            </div>

            <div
              className="theme-glass-opacity-slider"
              style={
                {
                  '--lg-range-pct': `${sliderPct.toFixed(1)}%`,
                } as CSSProperties
              }
            >
              <input
                type="range"
                min={Math.round(GLASS_OPACITY_MIN * 100)}
                max={Math.round(GLASS_OPACITY_MAX * 100)}
                step={1}
                aria-label="玻璃透明度调节"
                value={opacityPct}
                onChange={(e) => setGlassOpacity(Number(e.target.value) / 100)}
              />
            </div>

            <div className="theme-glass-opacity-scale" aria-hidden="true">
              <span>更通透 (35%)</span>
              <span>更实体 (95%)</span>
            </div>

            <div
              className="theme-glass-opacity-presets"
              role="group"
              aria-label="玻璃透明度预设"
            >
              {GLASS_OPACITY_PRESETS.map((preset) => {
                const active =
                  Math.abs(appearance.glassOpacity - preset.value) < 0.005;
                return (
                  <button
                    key={preset.label}
                    type="button"
                    className={`theme-glass-preset-btn ${active ? 'active' : ''}`}
                    aria-pressed={active}
                    title={`${preset.label}（${Math.round(preset.value * 100)}%）`}
                    onClick={() => setGlassOpacity(preset.value)}
                  >
                    {preset.label} {Math.round(preset.value * 100)}%
                  </button>
                );
              })}
            </div>
          </div>
        </div>
      </SettingGroup>
    </div>
  );
}
