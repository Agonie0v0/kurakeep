import { FolderRoot, Link2, Plus, RefreshCw, Sparkles, Trash2 } from 'lucide-react';
import { TagListInput } from '../../components/TagListInput';
import { Button, InlineRow, Segmented, Stack } from '../../components/ui';
import type {
  ArtworkConfig,
  CoverConfig,
  CoverMode,
  CustomWatermarkRule,
  NavPage,
  OverwritePolicy,
  PublicAiConfig,
  PublicAppConfig,
  PublicStrmConfig,
  SubtitleConfig,
  WatermarkPosition,
  WatermarkStyle,
} from '../../types/api';
import { StrmSection } from './StrmSection';
export {
  DEFAULT_STRM_CONFIG,
  StrmSection,
  buildStrmDraftPatch,
  normalizeStrmConfig,
} from './StrmSection';
import {
  Block,
  CLEAR_SECRET_SENTINEL,
  Divider,
  Field,
  NumberUnit,
  SecretStatusExtra,
  SelectInput,
  SwitchRow,
  TextInput,
} from './fields';

export const DEFAULT_CUSTOM_WATERMARK_RULES: CustomWatermarkRule[] = [
  {
    label: 'LTX',
    keywords: ['LTX'],
    color: '#10B981',
    enabled: true,
  },
];

export const DEFAULT_ARTWORK_CONFIG: ArtworkConfig = {
  enabled: true,
  mode: 'local_strm',
  metadata_root: '',
  overwrite_policy: 'fill_missing',
  download_poster: true,
  download_thumb: true,
  download_fanart: true,
  download_extrafanart: false,
  max_extrafanart: 6,
  download_trailer: false,
  prefer_hd_poster: true,
  smart_face_crop: true,
  generate_nfo: true,
  watermark_enabled: false,
  watermark_position: 'top_right',
  watermark_style: 'pill',
  watermark_badges: ['8K', '4K', 'HDR', 'VR', 'SUB', 'UC'],
  watermark_custom_rules: DEFAULT_CUSTOM_WATERMARK_RULES,
};

export const DEFAULT_SUBTITLE_CONFIG: SubtitleConfig = {
  enabled: true,
  match_local: true,
  online_enabled: false,
  online_providers: ['opensubtitles', 'subtitlecat'],
  opensubtitles_api_key_set: false,
  opensubtitles_api_key_masked: '',
  preferred_langs: ['zh-Hans', 'zh-Hant', 'zh', 'en'],
  auto_backfill: false,
};

export function parseCapturePercents(raw: string): number[] {
  const seen = new Set<number>();
  const out: number[] = [];
  for (const part of raw.split(/[,，\s]+/)) {
    const num = Number.parseInt(part.trim(), 10);
    if (!Number.isFinite(num) || num < 1 || num > 95 || seen.has(num)) {
      continue;
    }
    seen.add(num);
    out.push(num);
  }
  return out.length > 0 ? out : [15, 30, 50];
}

const COVER_MODE_OPTIONS = [
  { value: 'local_strm', label: '本地 STRM' },
  { value: 'cloud', label: '回传网盘' },
  { value: 'both', label: '本地 + 网盘' },
  { value: 'metadata_dir', label: '元数据目录' },
] as const satisfies readonly { value: CoverMode; label: string }[];

const WATERMARK_BADGE_PRESETS = ['8K', '4K', 'HDR', 'VR', 'SUB', 'UC'] as const;
const WATERMARK_COLOR_SWATCHES = [
  '#10B981',
  '#06B6D4',
  '#8B5CF6',
  '#EC4899',
  '#F59E0B',
  '#EF4444',
] as const;

function sanitizeBadgeLabel(raw: string): string {
  return raw
    .toUpperCase()
    .replace(/[^A-Z0-9._+-]/g, '')
    .slice(0, 12);
}

function normalizeHexInput(raw: string | undefined): string {
  const s = (raw || '').trim();
  return /^#[0-9a-fA-F]{6}$/.test(s) ? s.toUpperCase() : '#10B981';
}
const SUBTITLE_PROVIDER_PRESETS = [
  { id: 'opensubtitles', label: 'OpenSubtitles' },
  { id: 'subtitlecat', label: 'SubtitleCat' },
] as const;

export interface MediaCoverSectionProps {
  config: PublicAppConfig;
  capturePercentsText: string;
  ffmpegAvailable: boolean;
  onChange: (next: PublicAppConfig) => void;
  onCapturePercentsChange: (val: string) => void;
}

export interface MediaArtworkSectionProps {
  config: PublicAppConfig;
  onChange: (next: PublicAppConfig) => void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

export interface MediaSubtitleSectionProps {
  config: PublicAppConfig;
  opensubtitlesApiKeyInput: string;
  onChange: (next: PublicAppConfig) => void;
  onOpensubtitlesApiKeyChange: (val: string) => void;
}

export interface MediaAiSectionProps {
  config: PublicAppConfig;
  aiApiKeyInput: string;
  onChange: (next: PublicAppConfig) => void;
  onAiApiKeyChange: (val: string) => void;
}

export interface MediaSectionProps
  extends MediaCoverSectionProps,
    MediaSubtitleSectionProps,
    MediaAiSectionProps {
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onStrmSecretRotated?: (nextStrm: PublicStrmConfig) => void;
}

export function MediaArtworkSection({
  config,
  onChange,
  onNavigate,
}: MediaArtworkSectionProps) {
  const artwork: ArtworkConfig = {
    ...DEFAULT_ARTWORK_CONFIG,
    ...(config.artwork ?? {}),
    watermark_custom_rules:
      config.artwork?.watermark_custom_rules ?? DEFAULT_CUSTOM_WATERMARK_RULES,
  };

  const updateArtwork = (patch: Partial<ArtworkConfig>) => {
    onChange({
      ...config,
      artwork: { ...artwork, ...patch },
    });
  };

  const customRules = artwork.watermark_custom_rules ?? [];

  const updateCustomRule = (idx: number, patch: Partial<CustomWatermarkRule>) => {
    const next = customRules.map((rule, i) =>
      i === idx ? { ...rule, ...patch } : rule,
    );
    updateArtwork({ watermark_custom_rules: next });
  };

  const handleAddCustomRule = () => {
    const nextColor =
      WATERMARK_COLOR_SWATCHES[customRules.length % WATERMARK_COLOR_SWATCHES.length] ??
      '#10B981';
    updateArtwork({
      watermark_custom_rules: [
        ...customRules,
        { label: '', keywords: [], color: nextColor, enabled: true },
      ],
    });
  };

  const handleRemoveCustomRule = (idx: number) => {
    updateArtwork({
      watermark_custom_rules: customRules.filter((_, i) => i !== idx),
    });
  };

  const toggleBadge = (badge: string) => {
    const cur = artwork.watermark_badges ?? [];
    const next = cur.includes(badge)
      ? cur.filter((b) => b !== badge)
      : [...cur, badge];
    updateArtwork({ watermark_badges: next });
  };

  return (
    <Block title="图片、NFO 与水印">
      <div className="switch-grid-2">
        <SwitchRow
          title="启用资源下载与交付"
          checked={artwork.enabled}
          onChange={(v) => updateArtwork({ enabled: v })}
          ariaLabel="启用资源下载与交付"
        />
        <SwitchRow
          title="下载竖版海报（poster.jpg）"
          checked={artwork.download_poster}
          onChange={(v) => updateArtwork({ download_poster: v })}
          ariaLabel="下载竖版海报"
        />
        <SwitchRow
          title="下载横版封面（thumb.jpg）"
          checked={artwork.download_thumb}
          onChange={(v) => updateArtwork({ download_thumb: v })}
          ariaLabel="下载横版封面"
        />
        <SwitchRow
          title="下载背景图（fanart.jpg）"
          checked={artwork.download_fanart}
          onChange={(v) => updateArtwork({ download_fanart: v })}
          ariaLabel="下载背景图"
        />
        <SwitchRow
          title="下载剧照（extrafanart）"
          checked={artwork.download_extrafanart}
          onChange={(v) => updateArtwork({ download_extrafanart: v })}
          ariaLabel="下载剧照"
        />
        <SwitchRow
          title="下载预告片（trailer）"
          checked={artwork.download_trailer}
          onChange={(v) => updateArtwork({ download_trailer: v })}
          ariaLabel="下载预告片"
        />
        <SwitchRow
          title="优先高清海报"
          checked={artwork.prefer_hd_poster}
          onChange={(v) => updateArtwork({ prefer_hd_poster: v })}
          ariaLabel="优先高清海报"
        />
        <SwitchRow
          title="智能人脸偏置裁剪"
          desc="从横图裁剪竖版海报时尽量居中/偏上保护人物头部。"
          checked={artwork.smart_face_crop}
          onChange={(v) => updateArtwork({ smart_face_crop: v })}
          ariaLabel="智能人脸偏置裁剪"
        />
        <SwitchRow
          title="生成 movie.nfo"
          checked={artwork.generate_nfo}
          onChange={(v) => updateArtwork({ generate_nfo: v })}
          ariaLabel="生成 movie.nfo"
        />
        <SwitchRow
          title="启用海报角标水印"
          checked={artwork.watermark_enabled}
          onChange={(v) => updateArtwork({ watermark_enabled: v })}
          ariaLabel="启用海报角标水印"
        />
      </div>

      <div className="field-grid">
        <div className="field-span-2">
          <Field label="资源交付模式">
            <Segmented
              ariaLabel="资源交付模式"
              value={artwork.mode}
              options={COVER_MODE_OPTIONS}
              onChange={(val) => updateArtwork({ mode: val })}
            />
          </Field>
        </div>

        <Field label="独立元数据目录（metadata_root）" htmlFor="cfg-art-root">
          <TextInput
            id="cfg-art-root"
            type="text"
            mono
            value={artwork.metadata_root}
            onChange={(e) => updateArtwork({ metadata_root: e.target.value })}
            placeholder="/metadata 或 /strm"
          />
        </Field>

        <Field label="文件覆盖策略" htmlFor="cfg-art-overwrite">
          <SelectInput
            id="cfg-art-overwrite"
            value={artwork.overwrite_policy}
            onChange={(e) =>
              updateArtwork({ overwrite_policy: e.target.value as OverwritePolicy })
            }
          >
            <option value="fill_missing">仅补齐缺失（fill_missing）</option>
            <option value="overwrite">覆盖已有文件（overwrite）</option>
          </SelectInput>
        </Field>

        <Field label="剧照上限数量" htmlFor="cfg-art-maxfanart">
          <NumberUnit
            id="cfg-art-maxfanart"
            min={0}
            max={30}
            fallback={6}
            value={artwork.max_extrafanart}
            unit="张"
            onChange={(v) => updateArtwork({ max_extrafanart: v })}
          />
        </Field>

        <Field label="水印角标位置" htmlFor="cfg-art-wm-pos">
          <SelectInput
            id="cfg-art-wm-pos"
            value={artwork.watermark_position}
            onChange={(e) =>
              updateArtwork({ watermark_position: e.target.value as WatermarkPosition })
            }
          >
            <option value="top_right">右上角</option>
            <option value="top_left">左上角</option>
            <option value="bottom_right">右下角</option>
            <option value="bottom_left">左下角</option>
          </SelectInput>
        </Field>

        <Field label="水印样式" htmlFor="cfg-art-wm-style">
          <SelectInput
            id="cfg-art-wm-style"
            value={artwork.watermark_style}
            onChange={(e) =>
              updateArtwork({ watermark_style: e.target.value as WatermarkStyle })
            }
          >
            <option value="pill">胶囊徽章（Pill）</option>
            <option value="ribbon">角标丝带（Ribbon）</option>
            <option value="minimal">极简描边（Minimal）</option>
          </SelectInput>
        </Field>

        <div className="field-span-2">
          <Field label="内置水印徽章类型" hint="勾选命中影片属性时自动叠加到海报角标。">
            <div className="u-flex u-wrap u-gap-2">
              {WATERMARK_BADGE_PRESETS.map((badge) => {
                const active = (artwork.watermark_badges ?? []).includes(badge);
                return (
                  <button
                    key={badge}
                    type="button"
                    className={`chip mono${active ? ' on' : ''}`}
                    aria-pressed={active}
                    onClick={() => toggleBadge(badge)}
                  >
                    {badge}
                  </button>
                );
              })}
            </div>
          </Field>
        </div>

        <div className="field-span-2" data-testid="custom-watermark-rules">
          <Stack gap="2">
            <InlineRow justify="between" gap="2" wrap>
              <div>
                <div className="t-label">自定义水印规则（关键词自动识别）</div>
                <div className="t-meta">
                  当文件名、目录名或标签命中关键词时自动叠加对应角标（内置 LTX 规则；纯字母数字关键词按词边界匹配，角标支持 1~12 位 ASCII 字符）。
                </div>
              </div>
              <Button
                size="xs"
                variant="secondary"
                data-testid="add-custom-watermark-btn"
                onClick={handleAddCustomRule}
              >
                <Plus size={13} aria-hidden="true" />
                添加水印规则
              </Button>
            </InlineRow>

            {customRules.length === 0 ? (
              <div className="kv">
                <span className="t-meta">
                  暂无自定义水印规则；可点击右上角添加，例如 LTX、AI、60FPS 等特色资源标识。
                </span>
              </div>
            ) : (
              <Stack gap="2">
                {customRules.map((rule, idx) => {
                  const swatchColor = normalizeHexInput(rule.color);
                  return (
                    <div
                      key={idx}
                      className="kv u-gap-2"
                      data-testid={`custom-watermark-rule-${idx}`}
                    >
                      <Stack gap="2" className="u-w-full">
                        <InlineRow gap="2" wrap justify="between">
                          <InlineRow gap="2" wrap>
                            <label className="u-inline-flex u-items-center u-gap-1 t-meta">
                              <input
                                type="checkbox"
                                checked={rule.enabled}
                                aria-label={`启用第 ${idx + 1} 条自定义水印规则`}
                                onChange={(e) =>
                                  updateCustomRule(idx, { enabled: e.target.checked })
                                }
                              />
                              启用
                            </label>
                            <span
                              className="mono"
                              style={{
                                display: 'inline-flex',
                                alignItems: 'center',
                                padding: '2px 8px',
                                borderRadius: '999px',
                                fontSize: '11px',
                                fontWeight: 700,
                                letterSpacing: '0.04em',
                                color: '#fff',
                                backgroundColor: swatchColor,
                                opacity: rule.enabled ? 1 : 0.45,
                              }}
                            >
                              {rule.label.trim() || 'PREVIEW'}
                            </span>
                            <TextInput
                              mono
                              style={{ width: '128px' }}
                              maxLength={12}
                              value={rule.label}
                              placeholder="角标，如 LTX"
                              aria-label={`第 ${idx + 1} 条自定义水印角标`}
                              onChange={(e) =>
                                updateCustomRule(idx, {
                                  label: sanitizeBadgeLabel(e.target.value),
                                })
                              }
                            />
                            <input
                              type="color"
                              value={swatchColor}
                              aria-label={`第 ${idx + 1} 条自定义水印颜色`}
                              title="选择角标底色"
                              style={{
                                width: '30px',
                                height: '30px',
                                padding: '2px',
                                border: '1px solid var(--border-subtle, #d1d5db)',
                                borderRadius: '6px',
                                background: 'transparent',
                                cursor: 'pointer',
                              }}
                              onChange={(e) =>
                                updateCustomRule(idx, {
                                  color: e.target.value.toUpperCase(),
                                })
                              }
                            />
                            <InlineRow gap="1">
                              {WATERMARK_COLOR_SWATCHES.map((hex) => (
                                <button
                                  key={hex}
                                  type="button"
                                  aria-label={`选用颜色 ${hex}`}
                                  title={hex}
                                  onClick={() => updateCustomRule(idx, { color: hex })}
                                  style={{
                                    width: '16px',
                                    height: '16px',
                                    borderRadius: '999px',
                                    border:
                                      swatchColor === hex
                                        ? '2px solid currentColor'
                                        : '1px solid rgba(0,0,0,0.2)',
                                    backgroundColor: hex,
                                    cursor: 'pointer',
                                    padding: 0,
                                  }}
                                />
                              ))}
                            </InlineRow>
                          </InlineRow>
                          <Button
                            size="xs"
                            variant="ghost"
                            aria-label={`删除第 ${idx + 1} 条自定义水印规则`}
                            onClick={() => handleRemoveCustomRule(idx)}
                          >
                            <Trash2 size={13} aria-hidden="true" />
                            删除
                          </Button>
                        </InlineRow>
                        <TagListInput
                          mono
                          value={rule.keywords ?? []}
                          placeholder="触发关键词（逗号分隔），如：LTX, LTX破解"
                          aria-label={`第 ${idx + 1} 条自定义水印关键词`}
                          onChange={(keywords) => updateCustomRule(idx, { keywords })}
                        />
                      </Stack>
                    </div>
                  );
                })}
              </Stack>
            )}
          </Stack>
        </div>
      </div>

      {onNavigate ? (
        <InlineRow gap="2" wrap className="u-mt-2" data-testid="media-shortcuts">
          <Button size="xs" variant="secondary" onClick={() => onNavigate('strm', 'sync')}>
            <Link2 size={13} aria-hidden="true" />
            STRM 与直链
          </Button>
          <Button size="xs" variant="secondary" onClick={() => onNavigate('library', 'roots')}>
            <FolderRoot size={13} aria-hidden="true" />
            索引目录
          </Button>
          <Button size="xs" variant="secondary" onClick={() => onNavigate('maintenance', 'backfill')}>
            <Sparkles size={13} aria-hidden="true" />
            缺失补齐
          </Button>
          <Button size="xs" variant="secondary" onClick={() => onNavigate('maintenance', 'replacement')}>
            <RefreshCw size={13} aria-hidden="true" />
            智能洗版
          </Button>
        </InlineRow>
      ) : null}
    </Block>
  );
}

export function MediaSubtitleSection({
  config,
  opensubtitlesApiKeyInput,
  onChange,
  onOpensubtitlesApiKeyChange,
}: MediaSubtitleSectionProps) {
  const sub: SubtitleConfig = {
    ...DEFAULT_SUBTITLE_CONFIG,
    ...(config.subtitle ?? {}),
  };

  const updateSub = (patch: Partial<SubtitleConfig>) => {
    onChange({
      ...config,
      subtitle: { ...sub, ...patch },
    });
  };

  const toggleProvider = (id: string) => {
    const cur = sub.online_providers ?? [];
    const next = cur.includes(id)
      ? cur.filter((p) => p !== id)
      : [...cur, id];
    updateSub({ online_providers: next });
  };

  return (
    <Block title="字幕管理与在线补齐">
      <div className="switch-grid-2">
        <SwitchRow
          title="启用字幕管理"
          checked={sub.enabled}
          onChange={(v) => updateSub({ enabled: v })}
          ariaLabel="启用字幕管理"
        />
        <SwitchRow
          title="自动关联目录内本地字幕"
          checked={sub.match_local}
          onChange={(v) => updateSub({ match_local: v })}
          ariaLabel="自动关联目录内本地字幕"
        />
        <SwitchRow
          title="启用在线字幕搜索"
          checked={sub.online_enabled}
          onChange={(v) => updateSub({ online_enabled: v })}
          ariaLabel="启用在线字幕搜索"
        />
        <SwitchRow
          title="补齐时自动下载缺失字幕"
          checked={sub.auto_backfill}
          onChange={(v) => updateSub({ auto_backfill: v })}
          ariaLabel="补齐时自动下载缺失字幕"
        />
      </div>

      <div className="field-grid">
        <Field label="在线字幕源">
          <div className="u-flex u-wrap u-gap-2">
            {SUBTITLE_PROVIDER_PRESETS.map((p) => {
              const active = (sub.online_providers ?? []).includes(p.id);
              return (
                <button
                  key={p.id}
                  type="button"
                  className={`chip${active ? ' on' : ''}`}
                  aria-pressed={active}
                  onClick={() => toggleProvider(p.id)}
                >
                  {p.label}
                </button>
              );
            })}
          </div>
        </Field>

        <Field
          label="首选字幕语言（逗号分隔）"
          htmlFor="cfg-sub-langs"
        >
          <TagListInput
            id="cfg-sub-langs"
            mono
            separator={/[,，\s]+/}
            value={sub.preferred_langs ?? []}
            onChange={(preferred_langs) => updateSub({ preferred_langs })}
            placeholder="zh-Hans, zh-Hant, zh, en"
          />
        </Field>

        <div className="field-span-2">
          <Field
            label="OpenSubtitles API Key"
            htmlFor="cfg-sub-os-key"
            extra={
              <SecretStatusExtra
                isSet={sub.opensubtitles_api_key_set}
                masked={sub.opensubtitles_api_key_masked}
                inputValue={opensubtitlesApiKeyInput}
                onStageClear={() => onOpensubtitlesApiKeyChange(CLEAR_SECRET_SENTINEL)}
                onUndoClear={() => onOpensubtitlesApiKeyChange('')}
              />
            }
          >
            <TextInput
              id="cfg-sub-os-key"
              type="password"
              mono
              value={
                opensubtitlesApiKeyInput === CLEAR_SECRET_SENTINEL
                  ? ''
                  : opensubtitlesApiKeyInput
              }
              onChange={(e) => onOpensubtitlesApiKeyChange(e.target.value)}
              placeholder={
                opensubtitlesApiKeyInput === CLEAR_SECRET_SENTINEL
                  ? '保存后清空，输入新值可替换'
                  : sub.opensubtitles_api_key_set
                    ? '留空保持不变'
                    : '输入 OpenSubtitles API Key'
              }
            />
          </Field>
        </div>
      </div>
    </Block>
  );
}

export function MediaCoverSection({
  config,
  capturePercentsText,
  ffmpegAvailable,
  onChange,
  onCapturePercentsChange,
}: MediaCoverSectionProps) {
  void ffmpegAvailable;
  const updateCover = (patch: Partial<CoverConfig>) => {
    onChange({ ...config, cover: { ...config.cover, ...patch } });
  };

  return (
    <Block
      title="无刮削源 / 国产视频自动截帧"
      hint="仅用于无刮削源/国产视频自动截帧；已刮削的日区/欧美影片请在左侧「图片、NFO 与水印」配置。"
    >
      <div className="switch-grid-2">
        <SwitchRow
          title="自动生成封面"
          checked={config.cover.enabled}
          onChange={(v) => updateCover({ enabled: v })}
          ariaLabel="启用国产资源自动封面生成"
        />
        <SwitchRow
          title="优先使用已有图片"
          checked={config.cover.prefer_bundled_image}
          onChange={(v) => updateCover({ prefer_bundled_image: v })}
          ariaLabel="优先复用包内自带图片"
        />
        <SwitchRow
          title="没有图片时从视频截图"
          desc="将从云盘读取三处视频片段。"
          checked={config.cover.capture_enabled}
          onChange={(v) => updateCover({ capture_enabled: v })}
          ariaLabel="没有图片时从视频截图"
        />
        <SwitchRow
          title="生成背景图"
          checked={config.cover.generate_fanart}
          onChange={(v) => updateCover({ generate_fanart: v })}
          ariaLabel="同时生成 fanart.jpg"
        />
        <SwitchRow
          title="保存影片信息（NFO）"
          desc="写入标题与日期供 Emby 识别"
          checked={Boolean(config.cover.generate_nfo)}
          onChange={(v) => updateCover({ generate_nfo: v })}
          ariaLabel="国产自动生成 movie.nfo"
        />
        <SwitchRow
          title="标记疑似静止画面"
          desc="对比三张截图，画面相同时提醒。"
          checked={Boolean(config.cover.anti_fake_enabled)}
          onChange={(v) => updateCover({ anti_fake_enabled: v })}
          ariaLabel="标记疑似静止画面"
        />
      </div>

      <div className="field-grid">
        <div className="field-span-2">
          <Field label="保存位置">
            <div>
              <Segmented
                ariaLabel="封面输出保存位置"
                value={config.cover.mode}
                options={COVER_MODE_OPTIONS}
                onChange={(val) => updateCover({ mode: val })}
              />
            </div>
          </Field>
        </div>

        <details className="field-span-2 setup-fold">
          <summary>截图位置与目录</summary>
          <div className="field-grid">
            <Field label="截图位置（视频进度百分比）" htmlFor="cfg-cover-percents">
              <TextInput
                id="cfg-cover-percents"
                type="text"
                mono
                value={capturePercentsText}
                onChange={(e) => onCapturePercentsChange(e.target.value)}
                placeholder="15, 30, 50"
              />
            </Field>

            <Field label="本地 STRM 目录" htmlFor="cfg-cover-strm">
              <TextInput
                id="cfg-cover-strm"
                type="text"
                mono
                value={config.cover.local_strm_root}
                onChange={(e) => updateCover({ local_strm_root: e.target.value })}
                placeholder="/strm_cn"
              />
            </Field>

            <Field label="CloudDrive2 访问地址" htmlFor="cfg-cover-cd2http">
              <TextInput
                id="cfg-cover-cd2http"
                type="text"
                mono
                value={config.cover.cd2_http_base_url}
                onChange={(e) =>
                  updateCover({ cd2_http_base_url: e.target.value })
                }
                placeholder="http://127.0.0.1:19798"
              />
            </Field>

            <Field label="本地挂载前缀" htmlFor="cfg-cover-mount">
              <TextInput
                id="cfg-cover-mount"
                type="text"
                mono
                value={config.cover.local_mount_prefix}
                onChange={(e) =>
                  updateCover({ local_mount_prefix: e.target.value })
                }
                placeholder="/CloudNAS"
              />
            </Field>
          </div>
        </details>
      </div>
    </Block>
  );
}

export function MediaAiSection({
  config,
  aiApiKeyInput,
  onChange,
  onAiApiKeyChange,
}: MediaAiSectionProps) {
  const updateAi = (patch: Partial<PublicAiConfig>) => {
    onChange({ ...config, ai: { ...config.ai, ...patch } });
  };

  return (
    <Block title="AI 辅助">
      <div>
        <SwitchRow
          title="用 AI 识别文件"
          desc="识别主视频并整理国产影片名称。"
          checked={config.ai.enabled}
          onChange={(v) => updateAi({ enabled: v })}
          ariaLabel="启用 AI 辅助清洗与主视频判定"
        />
        <SwitchRow
          title="AI 辅助番号识别"
          desc="无法识别编号时，用 AI 推测并查询资料核对。"
          checked={config.ai.assist_jav_number}
          onChange={(v) => updateAi({ assist_jav_number: v })}
          ariaLabel="允许 AI 辅助疑难番号猜测"
        />
      </div>

      <div className="field-grid">
        <div className="field-span-2">
          <Field label="API Base URL" htmlFor="cfg-ai-url">
            <TextInput
              id="cfg-ai-url"
              type="text"
              mono
              value={config.ai.base_url}
              onChange={(e) => updateAi({ base_url: e.target.value })}
              placeholder="https://api.openai.com/v1"
            />
          </Field>
        </div>

        <Field
          label="API Key"
          htmlFor="cfg-ai-key"
          extra={
            <SecretStatusExtra
              isSet={config.ai.api_key_set}
              masked={config.ai.api_key_masked}
              inputValue={aiApiKeyInput}
              onStageClear={() => onAiApiKeyChange(CLEAR_SECRET_SENTINEL)}
              onUndoClear={() => onAiApiKeyChange('')}
            />
          }
        >
          <TextInput
            id="cfg-ai-key"
            type="password"
            mono
            value={aiApiKeyInput === CLEAR_SECRET_SENTINEL ? '' : aiApiKeyInput}
            onChange={(e) => onAiApiKeyChange(e.target.value)}
            placeholder={
              aiApiKeyInput === CLEAR_SECRET_SENTINEL
                ? '保存后清空，输入新值可替换'
                : config.ai.api_key_set
                  ? '留空保持不变'
                  : 'sk-...'
            }
          />
        </Field>

        <Field label="模型名称" htmlFor="cfg-ai-model">
          <TextInput
            id="cfg-ai-model"
            type="text"
            mono
            value={config.ai.model}
            onChange={(e) => updateAi({ model: e.target.value })}
            placeholder="gpt-4o-mini"
          />
        </Field>
      </div>
    </Block>
  );
}

export function MediaSection({
  config,
  capturePercentsText,
  opensubtitlesApiKeyInput,
  aiApiKeyInput,
  ffmpegAvailable,
  onChange,
  onCapturePercentsChange,
  onOpensubtitlesApiKeyChange,
  onAiApiKeyChange,
  onNavigate,
  onStrmSecretRotated,
}: MediaSectionProps) {
  return (
    <>
      <MediaArtworkSection config={config} onChange={onChange} onNavigate={onNavigate} />
      <Divider />
      <MediaSubtitleSection
        config={config}
        opensubtitlesApiKeyInput={opensubtitlesApiKeyInput}
        onChange={onChange}
        onOpensubtitlesApiKeyChange={onOpensubtitlesApiKeyChange}
      />
      <Divider />
      <MediaCoverSection
        config={config}
        capturePercentsText={capturePercentsText}
        ffmpegAvailable={ffmpegAvailable}
        onChange={onChange}
        onCapturePercentsChange={onCapturePercentsChange}
      />
      <Divider />
      <MediaAiSection
        config={config}
        aiApiKeyInput={aiApiKeyInput}
        onChange={onChange}
        onAiApiKeyChange={onAiApiKeyChange}
      />
      <Divider />
      <StrmSection
        config={config}
        onChange={onChange}
        onNavigate={onNavigate}
        onStrmSecretRotated={onStrmSecretRotated}
      />
    </>
  );
}
