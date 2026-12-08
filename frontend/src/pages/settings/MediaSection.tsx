import {
  Badge,
  SettingGroup,
  SettingRow,
  Toggle,
} from '../../components/ui';
import type {
  CoverConfig,
  CoverMode,
  PublicAiConfig,
  PublicAppConfig,
} from '../../types/api';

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

export interface MediaSectionProps {
  config: PublicAppConfig;
  capturePercentsText: string;
  aiApiKeyInput: string;
  ffmpegAvailable: boolean;
  onChange: (next: PublicAppConfig) => void;
  onCapturePercentsChange: (val: string) => void;
  onAiApiKeyChange: (val: string) => void;
}

export function MediaSection({
  config,
  capturePercentsText,
  aiApiKeyInput,
  ffmpegAvailable,
  onChange,
  onCapturePercentsChange,
  onAiApiKeyChange,
}: MediaSectionProps) {
  const updateCover = (patch: Partial<CoverConfig>) => {
    onChange({ ...config, cover: { ...config.cover, ...patch } });
  };

  const updateAi = (patch: Partial<PublicAiConfig>) => {
    onChange({ ...config, ai: { ...config.ai, ...patch } });
  };

  return (
    <div className="settings-form">
      <SettingGroup
        title="国产封面生成"
        actions={
          <Badge variant={ffmpegAvailable ? 'ok' : 'warn'}>
            {ffmpegAvailable ? 'ffmpeg 就绪' : 'ffmpeg 未就绪'}
          </Badge>
        }
      >
        <SettingRow
          label="启用封面生成"
          control={
            <Toggle
              checked={config.cover.enabled}
              onChange={(v) => updateCover({ enabled: v })}
              ariaLabel="启用国产资源自动封面生成"
            />
          }
        />
        <SettingRow
          label="保存位置"
          control={
            <div
              className="kk-pill-group"
              role="group"
              aria-label="封面输出保存位置"
            >
              {(
                [
                  ['local_strm', '本地 STRM'],
                  ['cloud', '回传网盘'],
                  ['both', '本地 + 网盘'],
                ] as Array<[CoverMode, string]>
              ).map(([val, label]) => (
                <button
                  key={val}
                  type="button"
                  aria-pressed={config.cover.mode === val}
                  className={`kk-pill${config.cover.mode === val ? ' active' : ''}`}
                  onClick={() => updateCover({ mode: val })}
                >
                  {label}
                </button>
              ))}
            </div>
          }
        />
        <SettingRow
          label="本地 STRM 目录"
          htmlFor="cfg-cover-strm"
          control={
            <input
              id="cfg-cover-strm"
              type="text"
              value={config.cover.local_strm_root}
              onChange={(e) =>
                updateCover({ local_strm_root: e.target.value })
              }
              placeholder="/strm_cn"
              className="kk-input kk-mono"
            />
          }
        />
        <SettingRow
          label="抽帧时间点 (%)"
          htmlFor="cfg-cover-percents"
          control={
            <input
              id="cfg-cover-percents"
              type="text"
              value={capturePercentsText}
              onChange={(e) => onCapturePercentsChange(e.target.value)}
              placeholder="15, 30, 50"
              className="kk-input kk-mono"
            />
          }
        />
        <SettingRow
          label="优先包内图片"
          control={
            <Toggle
              checked={config.cover.prefer_bundled_image}
              onChange={(v) => updateCover({ prefer_bundled_image: v })}
              ariaLabel="优先复用包内自带图片"
            />
          }
        />
        <SettingRow
          label="无图时远程抽帧"
          control={
            <Toggle
              checked={config.cover.capture_enabled}
              onChange={(v) => updateCover({ capture_enabled: v })}
              ariaLabel="无可用图时远程抽帧"
            />
          }
        />
        <SettingRow
          label="生成背景图 fanart"
          control={
            <Toggle
              checked={config.cover.generate_fanart}
              onChange={(v) => updateCover({ generate_fanart: v })}
              ariaLabel="同时生成 fanart.jpg"
            />
          }
        />
        <SettingRow
          label="CD2 HTTP 基址"
          htmlFor="cfg-cover-cd2http"
          control={
            <input
              id="cfg-cover-cd2http"
              type="text"
              value={config.cover.cd2_http_base_url}
              onChange={(e) =>
                updateCover({ cd2_http_base_url: e.target.value })
              }
              placeholder="http://127.0.0.1:19798"
              className="kk-input kk-mono"
            />
          }
        />
        <SettingRow
          label="本地挂载前缀"
          htmlFor="cfg-cover-mount"
          control={
            <input
              id="cfg-cover-mount"
              type="text"
              value={config.cover.local_mount_prefix}
              onChange={(e) =>
                updateCover({ local_mount_prefix: e.target.value })
              }
              placeholder="/CloudNAS"
              className="kk-input kk-mono"
            />
          }
        />
      </SettingGroup>

      <SettingGroup title="AI 助手">
        <SettingRow
          label="启用 AI 兜底"
          control={
            <Toggle
              checked={config.ai.enabled}
              onChange={(v) => updateAi({ enabled: v })}
              ariaLabel="启用 AI 辅助清洗与主视频判定"
            />
          }
        />
        <SettingRow
          label="AI 辅助番号识别"
          control={
            <Toggle
              checked={config.ai.assist_jav_number}
              onChange={(v) => updateAi({ assist_jav_number: v })}
              ariaLabel="允许 AI 辅助疑难番号猜测"
            />
          }
        />
        <SettingRow
          label="API Base URL"
          htmlFor="cfg-ai-url"
          control={
            <input
              id="cfg-ai-url"
              type="text"
              value={config.ai.base_url}
              onChange={(e) => updateAi({ base_url: e.target.value })}
              placeholder="https://api.openai.com/v1"
              className="kk-input kk-mono"
            />
          }
        />
        <SettingRow
          label="API Key"
          htmlFor="cfg-ai-key"
          control={
            <div className="kk-input-row">
              <input
                id="cfg-ai-key"
                type="password"
                value={aiApiKeyInput}
                onChange={(e) => onAiApiKeyChange(e.target.value)}
                placeholder={config.ai.api_key_set ? '留空保持不变' : 'sk-...'}
                className="kk-input kk-mono"
              />
              {config.ai.api_key_set ? (
                <Badge variant="ok">已配置 {config.ai.api_key_masked}</Badge>
              ) : null}
            </div>
          }
        />
        <SettingRow
          label="模型名称"
          htmlFor="cfg-ai-model"
          control={
            <input
              id="cfg-ai-model"
              type="text"
              value={config.ai.model}
              onChange={(e) => updateAi({ model: e.target.value })}
              placeholder="gpt-4o-mini"
              className="kk-input kk-mono"
            />
          }
        />
      </SettingGroup>
    </div>
  );
}
