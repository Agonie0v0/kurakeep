import { useState } from 'react';
import { FolderOpen } from 'lucide-react';
import { LocalDirPickerDialog } from '../../components/LocalDirPickerDialog';
import { TagListInput } from '../../components/TagListInput';
import { Button, InlineRow } from '../../components/ui';
import type {
  BlockedSourcePolicy,
  DeadlinkConfig,
  EngineConfig,
  PublicAppConfig,
  ReplacementConfig,
} from '../../types/api';
import { Block, Divider, Field, NumberUnit, SelectInput, SwitchRow, TextInput } from './fields';

export interface EngineSectionProps {
  config: PublicAppConfig;
  onChange: (next: PublicAppConfig) => void;
}

const DEFAULT_DEADLINK: DeadlinkConfig = {
  enabled: false,
  interval_days: 7,
  batch_limit: 50,
};

export const DEFAULT_REPLACEMENT_CONFIG: ReplacementConfig = {
  enabled: true,
  auto_replace: false,
  prefer_subtitle: true,
  quality_order: ['8K', '4K', '2K', '1080P', '720P', 'SD'],
  min_size_gain_pct: 20,
  recycle_dir: '.kurakeep_recycle',
  retention_days: 30,
  whitelist_numbers: [],
  link_strm_original: true,
};

function patchEngine(
  config: PublicAppConfig,
  patch: Partial<EngineConfig>,
  onChange: (next: PublicAppConfig) => void,
) {
  onChange({ ...config, engine: { ...config.engine, ...patch } });
}

export function EngineCoreSection({ config, onChange }: EngineSectionProps) {
  const updateEngine = (patch: Partial<EngineConfig>) =>
    patchEngine(config, patch, onChange);

  return (
    <>
      <Block title="自动整理">
        <div className="switch-grid-2">
          <SwitchRow
            title="默认只预览"
            desc="开启后，按计划整理时不会移动文件。"
            checked={config.engine.dry_run}
            onChange={(v) => updateEngine({ dry_run: v })}
            ariaLabel="默认只预览"
          />
          <SwitchRow
            title="定时整理"
            checked={config.engine.scheduler_enabled}
            onChange={(v) => updateEngine({ scheduler_enabled: v })}
            ariaLabel="定时整理"
          />
          <SwitchRow
            title="离线完成后自动整理"
            checked={Boolean(config.engine.auto_organize_offline)}
            onChange={(v) => updateEngine({ auto_organize_offline: v })}
            ariaLabel="离线完成后自动整理"
          />
        </div>

        <div className="field-grid">
          <Field label="检查收件箱间隔" htmlFor="cfg-eng-poll">
            <NumberUnit
              id="cfg-eng-poll"
              min={10}
              value={config.engine.poll_seconds}
              unit="秒"
              onChange={(v) => updateEngine({ poll_seconds: v })}
            />
          </Field>

          <Field
            label="修改后等待"
            htmlFor="cfg-eng-settle"
            hint="填 0 可立即处理"
          >
            <NumberUnit
              id="cfg-eng-settle"
              min={0}
              value={config.engine.settle_minutes}
              unit="分钟"
              onChange={(v) => updateEngine({ settle_minutes: v })}
            />
          </Field>

        </div>
      </Block>

      <Divider />

      <details className="setup-fold">
        <summary>操作间隔与数量限制</summary>
        <div className="field-grid">
          <div className="field-span-2">
            <Field
              label="最小视频大小"
              htmlFor="cfg-eng-minmb"
              hint="填 0 接受任意大小"
            >
              <NumberUnit
                id="cfg-eng-minmb"
                min={0}
                value={config.engine.min_video_mb}
                unit="MB"
                onChange={(v) => updateEngine({ min_video_mb: v })}
              />
            </Field>
          </div>

          <Field label="每次最多整理" htmlFor="cfg-eng-maxitems">
            <NumberUnit
              id="cfg-eng-maxitems"
              min={1}
              value={config.engine.max_items_per_run}
              unit="项"
              onChange={(v) => updateEngine({ max_items_per_run: v })}
            />
          </Field>

          <Field label="每次最多修改云盘" htmlFor="cfg-eng-maxops">
            <NumberUnit
              id="cfg-eng-maxops"
              min={1}
              value={config.engine.max_ops_per_run}
              unit="次"
              onChange={(v) => updateEngine({ max_ops_per_run: v })}
            />
          </Field>

          <Field label="最短操作间隔" htmlFor="cfg-eng-delaymin">
            <NumberUnit
              id="cfg-eng-delaymin"
              min={0}
              value={config.engine.op_delay_min_sec}
              unit="秒"
              onChange={(v) => updateEngine({ op_delay_min_sec: v })}
            />
          </Field>

          <Field label="最长操作间隔" htmlFor="cfg-eng-delaymax">
            <NumberUnit
              id="cfg-eng-delaymax"
              min={0}
              value={config.engine.op_delay_max_sec}
              unit="秒"
              onChange={(v) => updateEngine({ op_delay_max_sec: v })}
            />
          </Field>
        </div>
          <div className="u-mt-3">
            <Field
              label="保留体检结果"
              htmlFor="cfg-eng-diag-cache"
              hint="填 0 每次重新检查"
            >
              <NumberUnit
                id="cfg-eng-diag-cache"
                min={0}
                max={1440}
                value={config.engine.diagnostics_cache_min ?? 30}
                unit="分钟"
                onChange={(v) =>
                  updateEngine({
                    diagnostics_cache_min: Math.min(1440, Math.max(0, v)),
                  })
                }
              />
            </Field>
          </div>
      </details>
    </>
  );
}

export function EngineExtractSection({ config, onChange }: EngineSectionProps) {
  const [localPickerOpen, setLocalPickerOpen] = useState(false);
  const updateEngine = (patch: Partial<EngineConfig>) =>
    patchEngine(config, patch, onChange);

  return (
    <>
      <Block
        title="压缩包手动解压设置"
        hint="配置手动解压时使用的本机临时目录、常用密码本与内层嵌套压缩包递归层数。"
      >
        <div className="field-grid">
          <div className="field-span-2">
            <Field
              label="本地临时解压目录"
              htmlFor="cfg-eng-extract-temp"
              hint="留空默认使用 <dataDir>/tmp/extract。必须填本机可写硬盘目录（解压大包建议在 Docker 挂载大容量本地盘如 /extract_tmp），切勿指向 /CloudNAS 等网盘挂载或只读目录。"
            >
              <InlineRow gap="2" className="u-w-full">
                <TextInput
                  id="cfg-eng-extract-temp"
                  type="text"
                  mono
                  className="u-flex-1"
                  value={config.engine.extract_temp_dir ?? ''}
                  onChange={(e) =>
                    updateEngine({ extract_temp_dir: e.target.value })
                  }
                  placeholder="/tmp/kurakeep-extract 或 D:\Temp\Extract"
                />
                <Button
                  size="sm"
                  data-testid="pick-extract-temp-dir-btn"
                  onClick={() => setLocalPickerOpen(true)}
                >
                  <FolderOpen size={14} aria-hidden="true" />
                  选择本地目录
                </Button>
              </InlineRow>
            </Field>
          </div>

          <div className="field-span-2">
            <Field
              label="常用解压密码本"
              htmlFor="cfg-eng-extract-passwords"
              hint="逗号或换行分隔，解压时自动按序尝试，无需每次手动输入。"
            >
              <TagListInput
                id="cfg-eng-extract-passwords"
                mono
                multiline
                rows={2}
                value={config.engine.extract_passwords ?? []}
                onChange={(extract_passwords) =>
                  updateEngine({ extract_passwords })
                }
                placeholder="password1, 123456"
              />
            </Field>
          </div>

          <Field
            label="最大套娃解压层数"
            htmlFor="cfg-eng-extract-depth"
            hint="范围 0–5 层，默认 2 层，填 0 禁用套娃解压。"
          >
            <NumberUnit
              id="cfg-eng-extract-depth"
              min={0}
              max={5}
              fallback={2}
              value={config.engine.extract_max_nested_depth ?? 2}
              unit="层"
              onChange={(v) =>
                updateEngine({
                  extract_max_nested_depth: Math.min(5, Math.max(0, v)),
                })
              }
            />
          </Field>
        </div>
      </Block>

      <LocalDirPickerDialog
        open={localPickerOpen}
        title="选择本地临时解压目录"
        initialPath={config.engine.extract_temp_dir ?? ''}
        onClose={() => setLocalPickerOpen(false)}
        onSelect={(path) => updateEngine({ extract_temp_dir: path })}
      />
    </>
  );
}

export function EnginePolicySection({ config, onChange }: EngineSectionProps) {
  const updateEngine = (patch: Partial<EngineConfig>) =>
    patchEngine(config, patch, onChange);

  return (
    <>
      <Block title="异常处理">
        <div className="switch-grid-2">
          <SwitchRow
            title="检查重复文件"
            desc="重复文件移到待确认。"
            checked={Boolean(config.engine.duplicate_intercept)}
            onChange={(v) => updateEngine({ duplicate_intercept: v })}
            ariaLabel="检查重复文件"
          />
          <SwitchRow
            title="云盘限速后放慢整理"
            desc="下次整理时自动延长操作间隔。"
            checked={Boolean(config.engine.cross_run_backoff)}
            onChange={(v) => updateEngine({ cross_run_backoff: v })}
            ariaLabel="云盘限速后放慢整理"
          />
          <SwitchRow
            title="正式整理前先生成计划"
            desc="生成 OrganizePlan 快照，便于审计与确认。"
            checked={Boolean(config.engine.preview_before_live)}
            onChange={(v) => updateEngine({ preview_before_live: v })}
            ariaLabel="正式整理前先生成计划"
          />
          <SwitchRow
            title="保护未知附件文件"
            desc="避免清理目录中未识别的自定义文件；国产等清洗类分类设置最小视频大小后，低于该大小的小附件将直接清理。"
            checked={config.engine.protect_unknown_files ?? true}
            onChange={(v) => updateEngine({ protect_unknown_files: v })}
            ariaLabel="保护未知附件文件"
          />
        </div>

        <div className="field-grid">
          <Field label="遇到已屏蔽的来源" htmlFor="cfg-eng-bl-policy">
            <SelectInput
              id="cfg-eng-bl-policy"
              value={config.engine.blocked_source_policy ?? 'review'}
              onChange={(e) =>
                updateEngine({
                  blocked_source_policy: e.target.value as BlockedSourcePolicy,
                })
              }
            >
              <option value="review">移到待确认</option>
              <option value="skip">跳过</option>
            </SelectInput>
          </Field>

          <Field label="最长间隔倍数" htmlFor="cfg-eng-backoff-max">
            <NumberUnit
              id="cfg-eng-backoff-max"
              min={1}
              max={10}
              value={config.engine.backoff_max_multiplier ?? 3}
              unit="倍"
              onChange={(v) =>
                updateEngine({ backoff_max_multiplier: Math.min(10, Math.max(1, v)) })
              }
            />
          </Field>
        </div>
      </Block>
    </>
  );
}

export function EngineDeadlinkSection({ config, onChange }: EngineSectionProps) {
  const deadlink: DeadlinkConfig = {
    ...DEFAULT_DEADLINK,
    ...(config.deadlink ?? {}),
  };

  const updateDeadlink = (patch: Partial<DeadlinkConfig>) => {
    onChange({ ...config, deadlink: { ...deadlink, ...patch } });
  };

  return (
    <Block title="失效链接">
      <div>
        <SwitchRow
          title="定时检查链接"
          checked={deadlink.enabled}
          onChange={(v) => updateDeadlink({ enabled: v })}
          ariaLabel="定时检查链接"
        />
      </div>
      <div className="field-grid">
        <Field label="检查间隔" htmlFor="cfg-dl-days">
          <NumberUnit
            id="cfg-dl-days"
            min={1}
            max={90}
            value={deadlink.interval_days}
            unit="天"
            onChange={(v) => updateDeadlink({ interval_days: Math.max(1, v) })}
          />
        </Field>
        <Field label="每次最多检查" htmlFor="cfg-dl-limit">
          <NumberUnit
            id="cfg-dl-limit"
            min={5}
            max={500}
            value={deadlink.batch_limit}
            unit="条"
            onChange={(v) => updateDeadlink({ batch_limit: Math.max(5, v) })}
          />
        </Field>
      </div>
    </Block>
  );
}

export function EngineReplacementSection({ config, onChange }: EngineSectionProps) {
  const rep: ReplacementConfig = {
    ...DEFAULT_REPLACEMENT_CONFIG,
    ...(config.replacement ?? {}),
  };

  const updateRep = (patch: Partial<ReplacementConfig>) => {
    onChange({ ...config, replacement: { ...rep, ...patch } });
  };

  return (
    <Block title="智能洗版策略" hint="高画质或带中字版本入库时，将旧版安全移入回收站并支持一键恢复。">
      <div className="switch-grid-2">
        <SwitchRow
          title="启用智能洗版"
          checked={rep.enabled}
          onChange={(v) => updateRep({ enabled: v })}
          ariaLabel="启用智能洗版"
        />
        <SwitchRow
          title="符合规则自动替换"
          desc="关闭时仅生成对比计划，需人工确认执行。"
          checked={rep.auto_replace}
          onChange={(v) => updateRep({ auto_replace: v })}
          ariaLabel="符合规则自动替换"
        />
        <SwitchRow
          title="中字优先"
          desc="同分辨率或高权重场景下优先保留中字版本。"
          checked={rep.prefer_subtitle}
          onChange={(v) => updateRep({ prefer_subtitle: v })}
          ariaLabel="中字优先"
        />
        <SwitchRow
          title="STRM 关联原文件保护"
          desc="防止替换 STRM 时误移底层源视频。"
          checked={rep.link_strm_original}
          onChange={(v) => updateRep({ link_strm_original: v })}
          ariaLabel="STRM 关联原文件保护"
        />
      </div>

      <div className="field-grid">
        <Field label="画质优先级" htmlFor="cfg-rep-quality" hint="高到低，逗号分隔">
          <TagListInput
            id="cfg-rep-quality"
            mono
            uppercase
            separator={/[,，\s]+/}
            value={rep.quality_order ?? []}
            onChange={(quality_order) => updateRep({ quality_order })}
            placeholder="8K, 4K, 2K, 1080P, 720P, SD"
          />
        </Field>

        <Field label="同画质体积增益阈值" htmlFor="cfg-rep-gain">
          <NumberUnit
            id="cfg-rep-gain"
            min={0}
            max={500}
            value={rep.min_size_gain_pct}
            unit="%"
            onChange={(v) => updateRep({ min_size_gain_pct: v })}
          />
        </Field>

        <Field label="洗版回收站目录" htmlFor="cfg-rep-recycle">
          <TextInput
            id="cfg-rep-recycle"
            type="text"
            mono
            value={rep.recycle_dir}
            onChange={(e) => updateRep({ recycle_dir: e.target.value })}
            placeholder=".kurakeep_recycle"
          />
        </Field>

        <Field label="回收站保留天数" htmlFor="cfg-rep-days">
          <NumberUnit
            id="cfg-rep-days"
            min={1}
            max={365}
            value={rep.retention_days}
            unit="天"
            onChange={(v) => updateRep({ retention_days: Math.max(1, v) })}
          />
        </Field>

        <div className="field-span-2">
          <Field label="免洗版白名单番号" htmlFor="cfg-rep-whitelist" hint="逗号分隔，命中后不自动替换">
            <TagListInput
              id="cfg-rep-whitelist"
              mono
              uppercase
              separator={/[,，\s]+/}
              value={rep.whitelist_numbers ?? []}
              onChange={(whitelist_numbers) => updateRep({ whitelist_numbers })}
              placeholder="SSIS-001, IPZZ-100"
            />
          </Field>
        </div>
      </div>
    </Block>
  );
}

export function EngineSection({ config, onChange }: EngineSectionProps) {
  return (
    <>
      <EngineCoreSection config={config} onChange={onChange} />
      <Divider />
      <EngineExtractSection config={config} onChange={onChange} />
      <Divider />
      <EnginePolicySection config={config} onChange={onChange} />
      <Divider />
      <EngineReplacementSection config={config} onChange={onChange} />
      <Divider />
      <EngineDeadlinkSection config={config} onChange={onChange} />
    </>
  );
}
