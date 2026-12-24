import type { CSSProperties, MouseEvent as ReactMouseEvent } from 'react';
import { Palette, RotateCcw, ShieldCheck, Sparkles } from 'lucide-react';
import {
  PRIVACY_LEVEL_META,
  runThemeIrisTransition,
  usePrismState,
  type PrivacyLevel,
  type ShaderGain,
} from '../lib/prism-bus';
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

const SHADER_GAIN_OPTIONS: ReadonlyArray<{ value: ShaderGain; label: string }> = [
  { value: 0.65, label: '柔和' },
  { value: 1.0, label: '标准' },
  { value: 1.38, label: '炫彩' },
];

const PRIVACY_LEVEL_OPTIONS: ReadonlyArray<{ value: PrivacyLevel; label: string }> = [
  { value: 'hover', label: '光学雾幕 · 悬停揭幕' },
  { value: 'strict', label: '完全隐身 · 锁死' },
  { value: 'open', label: '影院全清' },
];

export function AppearanceSettings({ controller }: AppearanceSettingsProps) {
  const {
    appearance,
    activePreset,
    resolvedScheme,
    setMode,
    selectPreset,
    setCustomAccent,
    setAmbientGlow,
    setDensity,
    setGlassOpacity,
    setPrivacyMode,
    resetAppearance,
    syncStatus,
    receiveProfile,
  } = controller;

  const {
    shaderGain,
    setShaderGain,
    privacyLevel,
    setPrivacyLevel,
  } = usePrismState();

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

  const handleSelectPreset = (
    presetId: (typeof THEME_PRESETS)[number]['id'],
    scheme: 'light' | 'dark',
    e: ReactMouseEvent<HTMLButtonElement>,
  ) => {
    if (scheme !== resolvedScheme) {
      runThemeIrisTransition(e.clientX, e.clientY, () => selectPreset(presetId));
    } else {
      selectPreset(presetId);
    }
  };

  const handlePrivacyChange = (next: PrivacyLevel) => {
    setPrivacyLevel(next);
    setPrivacyMode(next !== 'open');
  };

  const handleModeChange = (next: ThemeMode) => {
    runThemeIrisTransition(undefined, undefined, () => setMode(next));
  };

  return (
    <div className="appearance-studio">
      <div className="appearance-studio-head">
        <div className="appearance-studio-title-wrap">
          <Palette size={16} className="u-accent" aria-hidden="true" />
          <h2 className="appearance-studio-title">活态光场材质主题</h2>
        </div>
        <div className="appearance-studio-head-right">
          <Segmented
            ariaLabel="明暗模式"
            className="prism-seg-glass"
            value={appearance.mode}
            options={MODE_OPTIONS}
            onChange={handleModeChange}
          />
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
          const isDark = preset.scheme === 'dark';
          const cardBg = isDark
            ? 'rgba(22, 30, 52, 0.72)'
            : 'rgba(255, 255, 255, 0.78)';
          const cardBorder = isDark
            ? 'rgba(255, 255, 255, 0.16)'
            : 'rgba(255, 255, 255, 0.92)';
          const dockBg = isDark
            ? 'rgba(15, 21, 37, 0.86)'
            : 'rgba(255, 255, 255, 0.88)';
          const dockBorder = isDark
            ? 'rgba(255, 255, 255, 0.14)'
            : 'rgba(15, 23, 42, 0.08)';
          const dotBg = isDark
            ? 'rgba(255, 255, 255, 0.24)'
            : 'rgba(15, 23, 42, 0.16)';

          return (
            <button
              key={preset.id}
              type="button"
              className="appearance-preset-card"
              aria-pressed={selected}
              title={`${preset.name} · ${preset.subtitle}`}
              data-testid={`theme-${preset.id}`}
              onClick={(e) => handleSelectPreset(preset.id, preset.scheme, e)}
            >
              <div
                className="th-mini-win"
                style={{ background: preset.previewBg }}
                aria-hidden="true"
              >
                <div className="th-mini-row">
                  <span
                    className="th-mini-card"
                    style={{
                      background: cardBg,
                      border: `1px solid ${cardBorder}`,
                    }}
                  />
                  <span
                    className="th-mini-orb"
                    style={{
                      background: preset.previewAccent,
                      boxShadow: `0 2px 10px ${preset.accentHex}66`,
                    }}
                  />
                </div>
                <div
                  className="th-mini-dock"
                  style={{
                    background: dockBg,
                    border: `1px solid ${dockBorder}`,
                  }}
                >
                  <span
                    className="th-mini-dock-pill"
                    style={{ background: preset.previewAccent }}
                  />
                  <span className="th-mini-dock-dot" style={{ background: dotBg }} />
                  <span className="th-mini-dock-dot" style={{ background: dotBg }} />
                  <span className="th-mini-dock-dot" style={{ background: dotBg }} />
                </div>
              </div>
              <div className="appearance-preset-foot">
                <div className="appearance-preset-copy">
                  <span className="appearance-preset-name">{preset.name}</span>
                  <span className="appearance-preset-sub">{preset.subtitle}</span>
                </div>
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

      {/* PRISM OS 核心视觉控制三栏：自定义主色 / 透镜凝实度 / WebGL 光场强度 */}
      <div className="prism-appearance-controls">
        <div className="prism-appearance-cell">
          <span className="appearance-ctl-label">自定义棱镜主色</span>
          <div className="accent-row" role="group" aria-label="强调色">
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
                  '#2563eb'
                }
                onChange={(e) => setCustomAccent(e.target.value)}
              />
              自定义
            </label>
          </div>
        </div>

        <div className="prism-appearance-cell">
          <div className="prism-appearance-cell-head">
            <label className="appearance-ctl-label" htmlFor="appearance-glass-opacity">
              界面透明度
            </label>
            <span className="appearance-opacity-val mono">{opacityPct}%</span>
          </div>
          <div className="appearance-opacity-ctl">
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
          </div>
          {!isLiquid ? <span className="t-meta">此主题使用纯色背景</span> : null}
        </div>

        <div className="prism-appearance-cell">
          <div className="prism-appearance-cell-head">
            <span className="appearance-ctl-label u-inline-flex u-items-center u-gap-1">
              <Sparkles size={13} className="u-accent" aria-hidden="true" />
              WebGL 光场强度
            </span>
            <span className="t-meta mono">{shaderGain.toFixed(2)}×</span>
          </div>
          <div
            className="prism-seg-glass"
            role="group"
            aria-label="WebGL 光场强度"
            data-testid="prism-shader-gain"
          >
            {SHADER_GAIN_OPTIONS.map((opt) => (
              <button
                key={opt.value}
                type="button"
                className={`prism-seg-btn${shaderGain === opt.value ? ' is-active' : ''}`}
                aria-pressed={shaderGain === opt.value}
                onClick={() => setShaderGain(opt.value)}
              >
                {opt.label}
              </button>
            ))}
          </div>
        </div>
      </div>

      {/* 三级隐私光学面纱 + 界面密度 & 背景光效 */}
      <div className="prism-privacy-bar">
        <div className="prism-privacy-left">
          <span className="appearance-ctl-label u-inline-flex u-items-center u-gap-1">
            <ShieldCheck size={14} className="u-accent" aria-hidden="true" />
            三级隐私光学面纱
          </span>
          <div
            className="prism-seg-glass"
            role="group"
            aria-label="三级隐私光学面纱"
            data-testid="prism-privacy-level"
          >
            {PRIVACY_LEVEL_OPTIONS.map((opt) => (
              <button
                key={opt.value}
                type="button"
                className={`prism-seg-btn${privacyLevel === opt.value ? ' is-active' : ''}`}
                aria-pressed={privacyLevel === opt.value}
                title={PRIVACY_LEVEL_META[opt.value].tip}
                onClick={() => handlePrivacyChange(opt.value)}
              >
                {opt.label}
              </button>
            ))}
          </div>
          <span className="badge mono" title="随时按 Shift+P 一键锁死全站封面">
            Shift+P 急锁
          </span>
        </div>

        <div className="appearance-control-bar">
          <div className="appearance-ctl-group">
            <span className="appearance-ctl-label">界面密度</span>
            <Segmented
              ariaLabel="界面密度"
              className="prism-seg-glass"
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
      </div>
    </div>
  );
}
