import { Segmented } from '../../components/ui';
import type {
  CoverConfig,
  CoverMode,
  PublicAiConfig,
  PublicAppConfig,
} from '../../types/api';
import {
  Block,
  CLEAR_SECRET_SENTINEL,
  Divider,
  Field,
  SecretStatusExtra,
  SwitchRow,
  TextInput,
} from './fields';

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
] as const satisfies readonly { value: CoverMode; label: string }[];

export interface MediaCoverSectionProps {
  config: PublicAppConfig;
  capturePercentsText: string;
  ffmpegAvailable: boolean;
  onChange: (next: PublicAppConfig) => void;
  onCapturePercentsChange: (val: string) => void;
}

export interface MediaAiSectionProps {
  config: PublicAppConfig;
  aiApiKeyInput: string;
  onChange: (next: PublicAppConfig) => void;
  onAiApiKeyChange: (val: string) => void;
}

export interface MediaSectionProps
  extends MediaCoverSectionProps,
    MediaAiSectionProps {}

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
    <Block title="国产影片封面与资料">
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
  aiApiKeyInput,
  ffmpegAvailable,
  onChange,
  onCapturePercentsChange,
  onAiApiKeyChange,
}: MediaSectionProps) {
  return (
    <>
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
    </>
  );
}
