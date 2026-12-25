import { useMemo, useState } from 'react';
import {
  ChevronRight,
  Copy,
  Eye,
  FolderOpen,
  KeyRound,
  Play,
  Plus,
  Trash2,
  X,
} from 'lucide-react';
import { DirPickerDialog } from '../../components/DirPickerDialog';
import { LocalDirPickerDialog } from '../../components/LocalDirPickerDialog';
import { TagListInput } from '../../components/TagListInput';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  Callout,
  ConfirmDialog,
  InlineRow,
  Segmented,
  Stack,
} from '../../components/ui';
import { api } from '../../lib/api';
import { formatShortTime } from '../../lib/format';
import type {
  NavPage,
  PublicAppConfig,
  PublicStrmConfig,
  StrmConfigPatch,
  StrmContentMode,
  StrmExtraSyncDir,
  StrmLayoutMode,
  StrmPlaybackMode,
  StrmPrefixRule,
  StrmPreviewResponse,
  StrmScheduleSource,
  StrmTestPlayResponse,
} from '../../types/api';
import { resolveFallbackCategories } from './StorageSection';
import {
  Block,
  Divider,
  Field,
  NumberUnit,
  ResultNote,
  SelectInput,
  Switch,
  SwitchRow,
  TextInput,
} from './fields';

export const DEFAULT_STRM_CONFIG: PublicStrmConfig = {
  enabled: false,
  output_root: '',
  layout_mode: 'preserve_category',
  content_mode: 'kurakeep_302',
  playback_base_url: '',
  playback_mode: 'redirect',
  sign_secret_set: false,
  sign_secret_masked: '',
  path_replace_from: '',
  path_replace_to: '',
  url_prefix: '',
  url_strip_prefix: '',
  url_encode: true,
  sync_subtitles: true,
  max_subtitle_mb: 10,
  sync_on_ingest: true,
  sync_on_lifecycle: true,
  clean_orphans: false,
  schedule_enabled: false,
  schedule_minutes: 360,
  schedule_source: 'index',
  schedule_target_dir: '',
  min_video_mb: 0,
  exclude_names: ['.kurakeep_recycle', '@eaDir', '#recycle'],
  prefix_rules: [],
  extra_sync_dirs: [],
};

export function normalizeStrmConfig(
  raw?: Partial<PublicStrmConfig> | null,
): PublicStrmConfig {
  return {
    ...DEFAULT_STRM_CONFIG,
    ...(raw ?? {}),
    schedule_source: raw?.schedule_source === 'storage' ? 'storage' : 'index',
    schedule_target_dir:
      typeof raw?.schedule_target_dir === 'string'
        ? raw.schedule_target_dir
        : '',
    exclude_names: Array.isArray(raw?.exclude_names)
      ? raw.exclude_names
      : [...DEFAULT_STRM_CONFIG.exclude_names],
    prefix_rules: Array.isArray(raw?.prefix_rules) ? raw.prefix_rules : [],
    extra_sync_dirs: Array.isArray(raw?.extra_sync_dirs)
      ? raw.extra_sync_dirs
      : [],
  };
}

export function buildStrmDraftPatch(strm: PublicStrmConfig): StrmConfigPatch {
  return {
    enabled: strm.enabled,
    output_root: strm.output_root.trim(),
    layout_mode: strm.layout_mode,
    content_mode: strm.content_mode,
    playback_base_url: strm.playback_base_url.trim(),
    playback_mode: strm.playback_mode,
    path_replace_from: strm.path_replace_from.trim(),
    path_replace_to: strm.path_replace_to.trim(),
    url_prefix: strm.url_prefix.trim(),
    url_strip_prefix: strm.url_strip_prefix.trim(),
    url_encode: strm.url_encode,
    sync_subtitles: strm.sync_subtitles,
    max_subtitle_mb: strm.max_subtitle_mb,
    sync_on_ingest: strm.sync_on_ingest,
    sync_on_lifecycle: strm.sync_on_lifecycle,
    clean_orphans: strm.clean_orphans,
    schedule_enabled: strm.schedule_enabled,
    schedule_minutes: strm.schedule_minutes,
    schedule_source: strm.schedule_source,
    schedule_target_dir: strm.schedule_target_dir.trim(),
    min_video_mb: strm.min_video_mb,
    exclude_names: strm.exclude_names,
    prefix_rules: strm.prefix_rules.map((rule) => ({
      cloud_prefix: rule.cloud_prefix.trim(),
      local_subdir: rule.local_subdir.trim(),
      content_prefix: (rule.content_prefix ?? '').trim(),
    })),
    extra_sync_dirs: strm.extra_sync_dirs.map((dir) => ({
      id: dir.id,
      name: dir.name.trim(),
      cloud_dir: dir.cloud_dir.trim(),
      local_subdir: dir.local_subdir.trim(),
      enabled: dir.enabled,
    })),
  };
}

const LAYOUT_MODE_OPTIONS = [
  { value: 'preserve_category', label: '按分类保留子目录' },
  { value: 'flat_legacy', label: '兼容旧平铺' },
  { value: 'prefix_map', label: '自定义前缀映射' },
] as const satisfies readonly { value: StrmLayoutMode; label: string }[];

const CONTENT_MODE_OPTIONS = [
  { value: 'kurakeep_302', label: 'KuraKeep 302 直链' },
  { value: 'path_replace', label: '本地挂载路径映射' },
  { value: 'url_prefix', label: '自定义 HTTP URL 前缀' },
] as const satisfies readonly { value: StrmContentMode; label: string }[];

const PLAYBACK_MODE_OPTIONS = [
  { value: 'redirect', label: '302 直链重定向（零流量推荐）' },
  { value: 'proxy', label: '服务端流式代理兜底' },
] as const satisfies readonly { value: StrmPlaybackMode; label: string }[];

const SCHEDULE_SOURCE_OPTIONS = [
  { value: 'index', label: '本地索引模式（0 云端请求）' },
  { value: 'storage', label: '云端扫描模式（遍历云盘目录）' },
] as const satisfies readonly { value: StrmScheduleSource; label: string }[];

export interface StrmSectionProps {
  config: PublicAppConfig;
  onChange: (next: PublicAppConfig) => void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onStrmSecretRotated?: (nextStrm: PublicStrmConfig) => void;
}

export function StrmSection({
  config,
  onChange,
  onNavigate,
  onStrmSecretRotated,
}: StrmSectionProps) {
  const toast = useToast();
  const strm = normalizeStrmConfig(config.strm);
  const categories = resolveFallbackCategories(config);

  const [confirmRotateOpen, setConfirmRotateOpen] = useState(false);
  const [rotatingSecret, setRotatingSecret] = useState(false);
  const [scheduleDirPickerOpen, setScheduleDirPickerOpen] = useState(false);
  const [strmOutputPickerOpen, setStrmOutputPickerOpen] = useState(false);

  const quickScheduleDirs = useMemo(() => {
    const seen = new Set<string>();
    const out: { label: string; dir: string }[] = [];
    for (const cat of categories) {
      const dir = (cat.library_dir ?? '').trim();
      if (!cat.enabled || !dir || seen.has(dir)) continue;
      seen.add(dir);
      out.push({ label: cat.name || cat.id, dir });
    }
    for (const extra of strm.extra_sync_dirs) {
      const dir = (extra.cloud_dir ?? '').trim();
      if (!extra.enabled || !dir || seen.has(dir)) continue;
      seen.add(dir);
      out.push({ label: extra.name || dir, dir });
    }
    return out;
  }, [categories, strm.extra_sync_dirs]);

  // 试算预览输入与结果
  const [previewCloudPath, setPreviewCloudPath] = useState(
    '/媒体库/日区/SSIS-816/SSIS-816.mkv',
  );
  const [previewFileName, setPreviewFileName] = useState('');
  const [previewCategoryId, setPreviewCategoryId] = useState('');
  const [previewPickCode, setPreviewPickCode] = useState('');
  const [previewFileId, setPreviewFileId] = useState('');
  const [previewing, setPreviewing] = useState(false);
  const [previewError, setPreviewError] = useState('');
  const [previewResult, setPreviewResult] = useState<StrmPreviewResponse | null>(null);

  // 302 取链测试输入与结果
  const [testPickCode, setTestPickCode] = useState('');
  const [testFileId, setTestFileId] = useState('');
  const [testCloudPath, setTestCloudPath] = useState('');
  const [testingPlay, setTestingPlay] = useState(false);
  const [testPlayResult, setTestPlayResult] = useState<StrmTestPlayResponse | null>(
    null,
  );

  const updateStrm = (patch: Partial<PublicStrmConfig>) => {
    onChange({
      ...config,
      strm: { ...strm, ...patch },
    });
  };

  const handleAddPrefixRule = () => {
    updateStrm({
      prefix_rules: [
        ...strm.prefix_rules,
        { cloud_prefix: '', local_subdir: '', content_prefix: '' },
      ],
    });
  };

  const handleUpdatePrefixRule = (
    idx: number,
    patch: Partial<StrmPrefixRule>,
  ) => {
    updateStrm({
      prefix_rules: strm.prefix_rules.map((rule, i) =>
        i === idx ? { ...rule, ...patch } : rule,
      ),
    });
  };

  const handleRemovePrefixRule = (idx: number) => {
    updateStrm({
      prefix_rules: strm.prefix_rules.filter((_, i) => i !== idx),
    });
  };

  const handleAddExtraDir = () => {
    const id = `extra-${Date.now().toString(36)}`;
    updateStrm({
      extra_sync_dirs: [
        ...strm.extra_sync_dirs,
        { id, name: '', cloud_dir: '', local_subdir: '', enabled: true },
      ],
    });
  };

  const handleUpdateExtraDir = (
    idx: number,
    patch: Partial<StrmExtraSyncDir>,
  ) => {
    updateStrm({
      extra_sync_dirs: strm.extra_sync_dirs.map((dir, i) =>
        i === idx ? { ...dir, ...patch } : dir,
      ),
    });
  };

  const handleRemoveExtraDir = (idx: number) => {
    updateStrm({
      extra_sync_dirs: strm.extra_sync_dirs.filter((_, i) => i !== idx),
    });
  };

  const handleRotateSecret = async () => {
    if (rotatingSecret) return;
    setRotatingSecret(true);
    try {
      const res = await api.rotateStrmSecret();
      toast.success('STRM 签名密钥已轮换', res.message);
      setConfirmRotateOpen(false);
      if (onStrmSecretRotated) {
        onStrmSecretRotated(res.strm);
      } else {
        updateStrm({
          sign_secret_set: res.strm.sign_secret_set,
          sign_secret_masked: res.strm.sign_secret_masked,
        });
      }
    } catch (err) {
      toast.error(
        '轮换签名密钥失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setRotatingSecret(false);
    }
  };

  const handlePreview = async () => {
    setPreviewing(true);
    setPreviewError('');
    try {
      const res = await api.previewStrm({
        cloud_path: previewCloudPath.trim() || undefined,
        file_name: previewFileName.trim() || undefined,
        category_id: previewCategoryId || undefined,
        pick_code: previewPickCode.trim() || undefined,
        file_id: previewFileId.trim() || undefined,
        backend: config.backend,
        strm_override: buildStrmDraftPatch(strm),
      });
      setPreviewResult(res);
    } catch (err) {
      setPreviewResult(null);
      setPreviewError(err instanceof Error ? err.message : '试算预览失败');
    } finally {
      setPreviewing(false);
    }
  };

  const handleTestPlay = async () => {
    if (
      !testPickCode.trim() &&
      !testFileId.trim() &&
      !testCloudPath.trim()
    ) {
      toast.warning('请至少填写 PickCode、FileID 或云盘路径之一');
      return;
    }
    setTestingPlay(true);
    setTestPlayResult(null);
    try {
      const res = await api.testStrmPlay({
        backend: config.backend,
        pick_code: testPickCode.trim() || undefined,
        file_id: testFileId.trim() || undefined,
        cloud_path: testCloudPath.trim() || undefined,
      });
      setTestPlayResult(res);
    } catch (err) {
      toast.error(
        '测试 302 取链失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setTestingPlay(false);
    }
  };

  const copyText = (text: string, label: string) => {
    void navigator.clipboard
      .writeText(text)
      .then(() => toast.success(`已复制${label}`))
      .catch(() => toast.warning('复制失败，请手动复制'));
  };

  return (
    <Stack gap="4" data-testid="strm-settings-section">
      <Block
        title="原生 STRM 生成与 302 播放"
        hint="默认关闭；开启后可将云盘影片镜像为本地 .strm 文件，并由 KuraKeep 提供 HMAC 签名 302 直链或代理播放。"
        actions={
          onNavigate ? (
            <Button
              size="sm"
              variant="secondary"
              data-testid="goto-strm-sync-btn"
              onClick={() => onNavigate('strm', 'sync')}
            >
              同步与状态
              <ChevronRight size={14} aria-hidden="true" />
            </Button>
          ) : undefined
        }
      >
        <div>
          <SwitchRow
            title="启用原生 STRM 生成与 302 播放"
            desc="开启后支持入库联动、批量同步生成 .strm，以及 /strm/play 签名播放接口。"
            checked={strm.enabled}
            onChange={(v) => updateStrm({ enabled: v })}
            ariaLabel="启用原生 STRM 生成与 302 播放"
          />
        </div>

        <div className="field-grid">
          <div className="field-span-2">
            <Field
              label="本地 STRM 输出目录（output_root）"
              htmlFor="cfg-strm-output-root"
              hint={
                config.cover?.local_strm_root
                  ? `留空则沿用本地 STRM 封面目录（${config.cover.local_strm_root}）。`
                  : '留空则沿用「本地 STRM 目录（cover.local_strm_root）」；请填写容器或本机可写目录。'
              }
            >
              <InlineRow gap="2" className="u-w-full">
                <TextInput
                  id="cfg-strm-output-root"
                  type="text"
                  mono
                  className="u-flex-1"
                  value={strm.output_root}
                  onChange={(e) => updateStrm({ output_root: e.target.value })}
                  placeholder={config.cover?.local_strm_root || '/strm'}
                />
                <Button
                  size="sm"
                  data-testid="pick-strm-output-root-btn"
                  onClick={() => setStrmOutputPickerOpen(true)}
                >
                  <FolderOpen size={14} aria-hidden="true" />
                  选择目录
                </Button>
              </InlineRow>
            </Field>
          </div>

          <div className="field-span-2">
            <Field label="目录布局模式（layout_mode）">
              <Segmented<StrmLayoutMode>
                ariaLabel="STRM 目录布局模式"
                className="prism-seg-glass"
                value={strm.layout_mode}
                options={LAYOUT_MODE_OPTIONS}
                onChange={(val) => updateStrm({ layout_mode: val })}
              />
            </Field>
          </div>
        </div>

        {strm.layout_mode === 'prefix_map' ? (
          <Stack gap="2">
            <InlineRow justify="between" gap="2" wrap>
              <span className="t-label">自定义前缀映射规则（prefix_rules）</span>
              <Button size="xs" onClick={handleAddPrefixRule}>
                <Plus size={13} aria-hidden="true" />
                添加映射规则
              </Button>
            </InlineRow>
            {strm.prefix_rules.length === 0 ? (
              <div className="kv">
                <span className="t-meta">
                  暂未配置前缀规则；未命中的路径将自动回退到「按分类保留子目录」布局。
                </span>
              </div>
            ) : (
              <Stack gap="2">
                {strm.prefix_rules.map((rule, idx) => (
                  <div className="kv u-gap-2" key={idx}>
                    <InlineRow gap="2" wrap>
                      <TextInput
                        mono
                        className="u-flex-wrap-item"
                        value={rule.cloud_prefix}
                        placeholder="云盘路径前缀，如 /媒体库/日区"
                        aria-label={`第 ${idx + 1} 条云盘前缀`}
                        onChange={(e) =>
                          handleUpdatePrefixRule(idx, {
                            cloud_prefix: e.target.value,
                          })
                        }
                      />
                      <TextInput
                        mono
                        className="u-flex-wrap-item"
                        value={rule.local_subdir}
                        placeholder="本地子目录，如 jav"
                        aria-label={`第 ${idx + 1} 条本地子目录`}
                        onChange={(e) =>
                          handleUpdatePrefixRule(idx, {
                            local_subdir: e.target.value,
                          })
                        }
                      />
                      <TextInput
                        mono
                        className="u-flex-wrap-item"
                        value={rule.content_prefix ?? ''}
                        placeholder="可选内容前缀（留空沿用全局）"
                        aria-label={`第 ${idx + 1} 条可选内容前缀`}
                        onChange={(e) =>
                          handleUpdatePrefixRule(idx, {
                            content_prefix: e.target.value,
                          })
                        }
                      />
                      <Button
                        size="sm"
                        variant="ghost"
                        aria-label={`删除第 ${idx + 1} 条映射规则`}
                        onClick={() => handleRemovePrefixRule(idx)}
                      >
                        <Trash2 size={14} aria-hidden="true" />
                      </Button>
                    </InlineRow>
                  </div>
                ))}
              </Stack>
            )}
          </Stack>
        ) : null}
      </Block>

      <Divider />

      <Block title=".strm 内容与 302 播放模式">
        <div className="field-grid">
          <div className="field-span-2">
            <Field label=".strm 内容生成模式（content_mode）">
              <Segmented<StrmContentMode>
                ariaLabel="STRM 内容模式"
                className="prism-seg-glass"
                value={strm.content_mode}
                options={CONTENT_MODE_OPTIONS}
                onChange={(val) => updateStrm({ content_mode: val })}
              />
            </Field>
          </div>

          {strm.content_mode === 'kurakeep_302' ? (
            <>
              <div className="field-span-2">
                <Field
                  label="对外播放基址（playback_base_url）"
                  htmlFor="cfg-strm-playback-url"
                  hint="填写播放器 / Emby 实际可访问的 KuraKeep 地址（如内网 http://192.168.1.10:8080 或公网反代 https://kk.example.com）。"
                >
                  <TextInput
                    id="cfg-strm-playback-url"
                    type="text"
                    mono
                    value={strm.playback_base_url}
                    onChange={(e) =>
                      updateStrm({ playback_base_url: e.target.value })
                    }
                    placeholder="http://192.168.1.10:8080"
                  />
                </Field>
              </div>

              <div className="field-span-2">
                <Field label="播放分发模式（playback_mode）">
                  <Segmented<StrmPlaybackMode>
                    ariaLabel="播放分发模式"
                    className="prism-seg-glass"
                    value={strm.playback_mode}
                    options={PLAYBACK_MODE_OPTIONS}
                    onChange={(val) => updateStrm({ playback_mode: val })}
                  />
                </Field>
              </div>

              <div className="field-span-2">
                <Field
                  label="HMAC 签名密钥（sign_secret）"
                  hint="服务端加密保存用于校验 /strm/play 请求签名，不明文暴露给前端。"
                  extra={
                    <InlineRow gap="2" wrap>
                      <Badge variant={strm.sign_secret_set ? 'ok' : 'neutral'}>
                        {strm.sign_secret_set
                          ? `已配置 ${strm.sign_secret_masked}`
                          : '未配置（保存或首次同步时自动生成）'}
                      </Badge>
                      <Button
                        size="xs"
                        variant="secondary"
                        data-testid="strm-rotate-secret-btn"
                        onClick={() => setConfirmRotateOpen(true)}
                      >
                        <KeyRound size={13} aria-hidden="true" />
                        轮换签名密钥
                      </Button>
                    </InlineRow>
                  }
                >
                  <span className="t-meta">
                    如密钥泄露或需要吊销历史直链，可立即轮换密钥。
                  </span>
                </Field>
              </div>
            </>
          ) : null}

          {strm.content_mode === 'path_replace' ? (
            <>
              <Field
                label="云盘源路径前缀（path_replace_from）"
                htmlFor="cfg-strm-replace-from"
              >
                <TextInput
                  id="cfg-strm-replace-from"
                  type="text"
                  mono
                  value={strm.path_replace_from}
                  onChange={(e) =>
                    updateStrm({ path_replace_from: e.target.value })
                  }
                  placeholder="/115网盘"
                />
              </Field>
              <Field
                label="本地挂载目标前缀（path_replace_to）"
                htmlFor="cfg-strm-replace-to"
              >
                <TextInput
                  id="cfg-strm-replace-to"
                  type="text"
                  mono
                  value={strm.path_replace_to}
                  onChange={(e) =>
                    updateStrm({ path_replace_to: e.target.value })
                  }
                  placeholder="/CloudNAS/115"
                />
              </Field>
            </>
          ) : null}

          {strm.content_mode === 'url_prefix' ? (
            <>
              <Field
                label="HTTP URL 前缀（url_prefix）"
                htmlFor="cfg-strm-url-prefix"
              >
                <TextInput
                  id="cfg-strm-url-prefix"
                  type="text"
                  mono
                  value={strm.url_prefix}
                  onChange={(e) => updateStrm({ url_prefix: e.target.value })}
                  placeholder="https://nas.example.com:5244/d"
                />
              </Field>
              <Field
                label="需要剥离的路径前缀（url_strip_prefix，可选）"
                htmlFor="cfg-strm-url-strip"
              >
                <TextInput
                  id="cfg-strm-url-strip"
                  type="text"
                  mono
                  value={strm.url_strip_prefix}
                  onChange={(e) =>
                    updateStrm({ url_strip_prefix: e.target.value })
                  }
                  placeholder="/115"
                />
              </Field>
              <div className="field-span-2">
                <SwitchRow
                  title="对路径片段进行 URL 编码（url_encode）"
                  desc="包含空格、中文或特殊符号的文件名建议保持开启。"
                  checked={strm.url_encode}
                  onChange={(v) => updateStrm({ url_encode: v })}
                  ariaLabel="对 URL 路径片段执行编码"
                />
              </div>
            </>
          ) : null}
        </div>
      </Block>

      <Divider />

      <Block title="生命周期与同步策略">
        <div className="switch-grid-2">
          <SwitchRow
            title="入库时实时生成 STRM"
            desc="整理入库成功后自动写入对应 .strm 与字幕。"
            checked={strm.sync_on_ingest}
            onChange={(v) => updateStrm({ sync_on_ingest: v })}
            ariaLabel="入库实时生成 STRM"
          />
          <SwitchRow
            title="洗版 / 改名 / 删重联动"
            desc="智能洗版、二次洗版重命名或删重时同步更新或清理本地 .strm。"
            checked={strm.sync_on_lifecycle}
            onChange={(v) => updateStrm({ sync_on_lifecycle: v })}
            ariaLabel="洗版改名删重联动 STRM"
          />
          <SwitchRow
            title="同步伴生字幕到本地"
            desc="将同目录外挂字幕镜像至本地 STRM 目录。"
            checked={strm.sync_subtitles}
            onChange={(v) => updateStrm({ sync_subtitles: v })}
            ariaLabel="同步伴生字幕到本地"
          />
          <SwitchRow
            title="启用定时同步"
            desc="按设定周期在后台自动增量同步 STRM（默认使用本地索引模式，0 云端请求）。"
            checked={strm.schedule_enabled}
            onChange={(v) => updateStrm({ schedule_enabled: v })}
            ariaLabel="启用定时同步 STRM"
          />
          <SwitchRow
            title="同步时自动清理失效孤儿 .strm"
            desc="高风险：仅删本地已无对应云端视频的 .strm 与空目录。"
            checked={strm.clean_orphans}
            onChange={(v) => updateStrm({ clean_orphans: v })}
            ariaLabel="同步时清理失效孤儿 STRM"
          />
        </div>

        {strm.clean_orphans ? (
          <Callout tone="warn" title="已开启自动清理失效孤儿 .strm">
            <span className="t-meta">
              建议先在「STRM 同步」页面执行一次试运行预览，确认输出目录与映射规则无误后再启用定时清理。
            </span>
          </Callout>
        ) : null}

        <div className="field-grid">
          <Field label="单字幕文件体积上限" htmlFor="cfg-strm-max-sub">
            <NumberUnit
              id="cfg-strm-max-sub"
              min={1}
              max={100}
              fallback={10}
              value={strm.max_subtitle_mb}
              unit="MB"
              onChange={(v) => updateStrm({ max_subtitle_mb: v })}
            />
          </Field>

          <Field
            label="定时同步周期"
            htmlFor="cfg-strm-sched-min"
            hint="最小 10 分钟；修改后保存即可生效。"
          >
            <NumberUnit
              id="cfg-strm-sched-min"
              min={10}
              max={10080}
              fallback={360}
              value={strm.schedule_minutes}
              unit="分钟"
              onChange={(v) => updateStrm({ schedule_minutes: v })}
            />
          </Field>

          <div className="field-span-2">
            <Field
              label="定时同步模式"
              hint={
                strm.schedule_source === 'storage'
                  ? '定期递归遍历云盘目录以发现外部直接放入云盘的新影片；若不想全盘扫描，可在下方限定单个云盘目录。'
                  : '推荐：直接根据本地媒体库索引生成/补齐 .strm，不发起任何云盘目录扫描请求，零风控且秒级完成。'
              }
            >
              <Segmented<StrmScheduleSource>
                ariaLabel="定时同步数据源"
                className="prism-seg-glass"
                value={strm.schedule_source}
                options={SCHEDULE_SOURCE_OPTIONS}
                onChange={(schedule_source) => updateStrm({ schedule_source })}
              />
            </Field>
          </div>

          {strm.schedule_source === 'storage' ? (
            <div className="field-span-2">
              <Field
                label="定时云端扫描目录（可选）"
                htmlFor="cfg-strm-sched-target-dir"
                hint="留空将扫描全部已启用分类目录与额外同步目录；选择或填写指定目录后，定时任务仅扫描该目录。"
              >
                <Stack gap="2">
                  <InlineRow gap="2" wrap>
                    <TextInput
                      id="cfg-strm-sched-target-dir"
                      mono
                      style={{ flex: 1, minWidth: 220 }}
                      value={strm.schedule_target_dir}
                      onChange={(e) =>
                        updateStrm({ schedule_target_dir: e.target.value })
                      }
                      placeholder="留空扫描全部已启用目录，例如 /115/日区"
                    />
                    <Button
                      size="sm"
                      type="button"
                      onClick={() => setScheduleDirPickerOpen(true)}
                    >
                      <FolderOpen size={14} aria-hidden="true" />
                      选择目录
                    </Button>
                    {strm.schedule_target_dir.trim() ? (
                      <Button
                        size="sm"
                        type="button"
                        variant="ghost"
                        onClick={() => updateStrm({ schedule_target_dir: '' })}
                      >
                        <X size={14} aria-hidden="true" />
                        清空
                      </Button>
                    ) : null}
                  </InlineRow>
                  {quickScheduleDirs.length > 0 ? (
                    <InlineRow gap="1" wrap>
                      <span className="t-meta">快捷选择：</span>
                      <Button
                        size="xs"
                        type="button"
                        variant={
                          strm.schedule_target_dir.trim() === ''
                            ? 'secondary'
                            : 'ghost'
                        }
                        onClick={() => updateStrm({ schedule_target_dir: '' })}
                      >
                        全部目录
                      </Button>
                      {quickScheduleDirs.map((item) => (
                        <Button
                          key={item.dir}
                          size="xs"
                          type="button"
                          variant={
                            strm.schedule_target_dir.trim() === item.dir
                              ? 'secondary'
                              : 'ghost'
                          }
                          title={item.dir}
                          onClick={() =>
                            updateStrm({ schedule_target_dir: item.dir })
                          }
                        >
                          {item.label}
                        </Button>
                      ))}
                    </InlineRow>
                  ) : null}
                </Stack>
              </Field>
            </div>
          ) : null}

          <Field
            label="最小视频体积过滤（min_video_mb）"
            htmlFor="cfg-strm-min-video"
            hint="0 表示沿用整理引擎全局最小视频大小设置。"
          >
            <NumberUnit
              id="cfg-strm-min-video"
              min={0}
              max={102400}
              fallback={0}
              value={strm.min_video_mb}
              unit="MB"
              onChange={(v) => updateStrm({ min_video_mb: v })}
            />
          </Field>

          <div className="field-span-2">
            <Field
              label="排除目录 / 文件名（exclude_names，逗号或换行分隔）"
              htmlFor="cfg-strm-exclude"
            >
              <TagListInput
                id="cfg-strm-exclude"
                mono
                value={strm.exclude_names}
                onChange={(exclude_names) => updateStrm({ exclude_names })}
                placeholder=".kurakeep_recycle, @eaDir, #recycle"
              />
            </Field>
          </div>
        </div>
      </Block>

      <Divider />

      <Block
        title="额外同步目录（extra_sync_dirs）"
        hint="只读镜像生成 STRM，绝不整理、改名或刮削网盘原件。"
        actions={
          <Button size="sm" onClick={handleAddExtraDir}>
            <Plus size={13} aria-hidden="true" />
            添加目录
          </Button>
        }
      >
        {strm.extra_sync_dirs.length === 0 ? (
          <div className="kv">
            <span className="t-meta">
              可添加未纳入 KuraKeep 自动整理的云盘目录（如电影、剧集或纪录片合集），仅只读扫描并生成本地 .strm。
            </span>
          </div>
        ) : (
          <Stack gap="2">
            {strm.extra_sync_dirs.map((dir, idx) => (
              <div className="kv u-gap-2" key={dir.id || idx}>
                <InlineRow gap="2" wrap>
                  <TextInput
                    className="u-flex-wrap-item"
                    value={dir.name}
                    placeholder="目录名称，如 4K 电影"
                    aria-label={`第 ${idx + 1} 个额外目录名称`}
                    onChange={(e) =>
                      handleUpdateExtraDir(idx, { name: e.target.value })
                    }
                  />
                  <TextInput
                    mono
                    className="u-flex-wrap-item"
                    value={dir.cloud_dir}
                    placeholder="云盘目录，如 /电影/4K"
                    aria-label={`第 ${idx + 1} 个云盘目录路径`}
                    onChange={(e) =>
                      handleUpdateExtraDir(idx, { cloud_dir: e.target.value })
                    }
                  />
                  <TextInput
                    mono
                    className="u-flex-wrap-item"
                    value={dir.local_subdir}
                    placeholder="本地子目录，如 movies-4k"
                    aria-label={`第 ${idx + 1} 个本地子目录`}
                    onChange={(e) =>
                      handleUpdateExtraDir(idx, { local_subdir: e.target.value })
                    }
                  />
                  <Switch
                    checked={dir.enabled}
                    onChange={(enabled) =>
                      handleUpdateExtraDir(idx, { enabled })
                    }
                    ariaLabel={`启用额外同步目录 ${dir.name || idx + 1}`}
                  />
                  <Button
                    size="sm"
                    variant="ghost"
                    aria-label={`删除第 ${idx + 1} 个额外同步目录`}
                    onClick={() => handleRemoveExtraDir(idx)}
                  >
                    <Trash2 size={14} aria-hidden="true" />
                  </Button>
                </InlineRow>
              </div>
            ))}
          </Stack>
        )}
      </Block>

      <Divider />

      <Block
        title="实时试算预览与 302 取链测试"
        hint="使用当前草稿配置直接试算本地 .strm 路径与文件内容，不会写入磁盘。"
      >
        <div className="field-grid">
          <div className="field-span-2">
            <Field label="样本云盘文件路径" htmlFor="strm-preview-cloud-path">
              <TextInput
                id="strm-preview-cloud-path"
                mono
                value={previewCloudPath}
                onChange={(e) => setPreviewCloudPath(e.target.value)}
                placeholder="/媒体库/日区/SSIS-816/SSIS-816.mkv"
              />
            </Field>
          </div>

          <Field label="覆盖文件名（可选）" htmlFor="strm-preview-filename">
            <TextInput
              id="strm-preview-filename"
              mono
              value={previewFileName}
              onChange={(e) => setPreviewFileName(e.target.value)}
              placeholder="留空则从云盘路径自动提取"
            />
          </Field>

          <Field label="目标分类（可选）" htmlFor="strm-preview-category">
            <SelectInput
              id="strm-preview-category"
              value={previewCategoryId}
              onChange={(e) => setPreviewCategoryId(e.target.value)}
            >
              <option value="">自动识别（按目录匹配）</option>
              {categories.map((cat) => (
                <option key={cat.id} value={cat.id}>
                  {cat.name} ({cat.id})
                </option>
              ))}
            </SelectInput>
          </Field>

          <Field label="样本 PickCode（可选，115 推荐）" htmlFor="strm-preview-pickcode">
            <TextInput
              id="strm-preview-pickcode"
              mono
              value={previewPickCode}
              onChange={(e) => setPreviewPickCode(e.target.value)}
              placeholder="例如 a1b2c3d4e5"
            />
          </Field>

          <Field label="样本 FileID（可选）" htmlFor="strm-preview-fileid">
            <TextInput
              id="strm-preview-fileid"
              mono
              value={previewFileId}
              onChange={(e) => setPreviewFileId(e.target.value)}
              placeholder="115 文件 ID 或挂载路径"
            />
          </Field>
        </div>

        <InlineRow gap="2" wrap>
          <Button
            size="sm"
            variant="primary"
            loading={previewing}
            data-testid="strm-preview-btn"
            onClick={() => void handlePreview()}
          >
            <Eye size={14} aria-hidden="true" />
            试算预览
          </Button>
          {previewResult?.strm_content ? (
            <Button
              size="sm"
              variant="ghost"
              onClick={() => copyText(previewResult.strm_content, '.strm 内容')}
            >
              <Copy size={13} aria-hidden="true" />
              复制内容
            </Button>
          ) : null}
        </InlineRow>

        {previewError ? (
          <ResultNote tone="danger" title="试算预览失败">
            <span className="t-meta">{previewError}</span>
          </ResultNote>
        ) : null}

        {previewResult ? (
          <Stack gap="2" data-testid="strm-preview-output">
            <div className="kv u-gap-1">
              <span className="t-label">将生成的本地 .strm 路径</span>
              <code className="mono t-meta u-break-all">
                {previewResult.local_strm_path}
              </code>
            </div>
            <div className="kv u-gap-1">
              <span className="t-label">.strm 文件内容</span>
              <pre className="strm-code-box">{previewResult.strm_content}</pre>
            </div>
            {previewResult.warnings?.length ? (
              <Callout tone="warn" title="试算提醒">
                <Stack gap="1">
                  {previewResult.warnings.map((w, i) => (
                    <span className="t-meta" key={i}>
                      {w}
                    </span>
                  ))}
                </Stack>
              </Callout>
            ) : null}
          </Stack>
        ) : null}

        <Divider />

        <Stack gap="2">
          <div className="opt-row">
            <Stack gap="1">
              <span className="t-item u-fw-semibold">302 取链连通性测试</span>
              <span className="t-meta">
                使用已保存的存储凭据实测直链解析耗时、缓存命中与脱敏目标 Host（不暴露真实直链与 Token）。
              </span>
            </Stack>
            <Button
              size="sm"
              loading={testingPlay}
              data-testid="strm-test-play-btn"
              onClick={() => void handleTestPlay()}
            >
              <Play size={14} aria-hidden="true" />
              测试 302 取链
            </Button>
          </div>

          <div className="field-grid">
            <Field label="PickCode（115）" htmlFor="strm-test-pickcode">
              <TextInput
                id="strm-test-pickcode"
                mono
                value={testPickCode}
                onChange={(e) => setTestPickCode(e.target.value)}
                placeholder="115 文件 PickCode"
              />
            </Field>
            <Field label="FileID" htmlFor="strm-test-fileid">
              <TextInput
                id="strm-test-fileid"
                mono
                value={testFileId}
                onChange={(e) => setTestFileId(e.target.value)}
                placeholder="云盘 FileID"
              />
            </Field>
            <div className="field-span-2">
              <Field label="云盘文件路径（CD2 / 本地）" htmlFor="strm-test-cloudpath">
                <TextInput
                  id="strm-test-cloudpath"
                  mono
                  value={testCloudPath}
                  onChange={(e) => setTestCloudPath(e.target.value)}
                  placeholder="/115/日区/SSIS-816/SSIS-816.mkv"
                />
              </Field>
            </div>
          </div>

          {testPlayResult ? (
            <ResultNote
              tone={testPlayResult.ok ? 'ok' : 'danger'}
              title={
                testPlayResult.ok
                  ? `取链成功 · ${testPlayResult.backend.toUpperCase()} (${testPlayResult.playback_mode || strm.playback_mode})`
                  : `取链失败 · ${testPlayResult.error || '未知错误'}`
              }
            >
              <InlineRow gap="2" wrap>
                {testPlayResult.target_host ? (
                  <span className="t-meta mono">
                    目标 Host：{testPlayResult.target_host}
                  </span>
                ) : null}
                {typeof testPlayResult.cached === 'boolean' ? (
                  <Badge variant={testPlayResult.cached ? 'ok' : 'neutral'}>
                    {testPlayResult.cached ? '命中缓存' : '实时解析'}
                  </Badge>
                ) : null}
                {testPlayResult.elapsed_ms !== undefined ? (
                  <span className="t-meta mono tnum">
                    耗时：{testPlayResult.elapsed_ms} ms
                  </span>
                ) : null}
                {testPlayResult.expires_at ? (
                  <span className="t-meta mono tnum">
                    有效期至：{formatShortTime(testPlayResult.expires_at)}
                  </span>
                ) : null}
              </InlineRow>
            </ResultNote>
          ) : null}
        </Stack>
      </Block>

      <ConfirmDialog
        open={confirmRotateOpen}
        title="轮换 STRM 签名密钥？"
        tone="warning"
        confirmLabel="确认轮换"
        busyLabel="轮换中…"
        busy={rotatingSecret}
        description="轮换签名密钥后，所有既有 .strm 文件中的旧签名播放链接将立即失效；轮换完成后需要执行一次 STRM 同步以更新现有 .strm 文件。"
        onCancel={() => {
          if (!rotatingSecret) setConfirmRotateOpen(false);
        }}
        onConfirm={() => void handleRotateSecret()}
      />

      <DirPickerDialog
        open={scheduleDirPickerOpen}
        title="选择定时云端扫描目录"
        initialRef={strm.schedule_target_dir.trim()}
        backend={config.backend || 'cd2'}
        onClose={() => setScheduleDirPickerOpen(false)}
        onSelect={(picked) => {
          updateStrm({ schedule_target_dir: picked.trim() });
          setScheduleDirPickerOpen(false);
        }}
      />

      <LocalDirPickerDialog
        open={strmOutputPickerOpen}
        title="选择本地 STRM 输出目录"
        initialPath={strm.output_root || config.cover?.local_strm_root || ''}
        onClose={() => setStrmOutputPickerOpen(false)}
        onSelect={(p) => updateStrm({ output_root: p })}
      />
    </Stack>
  );
}
