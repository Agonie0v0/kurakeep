import type {
  BlockedSourcePolicy,
  DeadlinkConfig,
  EngineConfig,
  PublicAppConfig,
} from '../../types/api';
import { Block, Divider, Field, NumberUnit, SelectInput, SwitchRow } from './fields';

export interface EngineSectionProps {
  config: PublicAppConfig;
  onChange: (next: PublicAppConfig) => void;
}

const DEFAULT_DEADLINK: DeadlinkConfig = {
  enabled: false,
  interval_days: 7,
  batch_limit: 50,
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
      <Block title="运行模式与调度">
        <div className="switch-grid-2">
          <SwitchRow
            title="默认试运行"
            desc="仅模拟预览，不移动文件"
            checked={config.engine.dry_run}
            onChange={(v) => updateEngine({ dry_run: v })}
            ariaLabel="默认试运行"
          />
          <SwitchRow
            title="后台定时巡检"
            desc="按下方轮询间隔自动扫描收件箱并整理"
            checked={config.engine.scheduler_enabled}
            onChange={(v) => updateEngine({ scheduler_enabled: v })}
            ariaLabel="后台定时巡检"
          />
          <SwitchRow
            title="离线完成后自动整理"
            desc="云盘离线下载落盘（含磁力秒传）后由后台自动触发整理"
            checked={Boolean(config.engine.auto_organize_offline)}
            onChange={(v) => updateEngine({ auto_organize_offline: v })}
            ariaLabel="离线完成后自动整理"
          />
        </div>

        <div className="field-grid">
          <Field label="轮询间隔" htmlFor="cfg-eng-poll">
            <NumberUnit
              id="cfg-eng-poll"
              min={10}
              value={config.engine.poll_seconds}
              unit="秒"
              onChange={(v) => updateEngine({ poll_seconds: v })}
            />
          </Field>

          <Field
            label="文件静置时间"
            htmlFor="cfg-eng-settle"
            hint="0 表示不等待静置直接处理"
          >
            <NumberUnit
              id="cfg-eng-settle"
              min={0}
              value={config.engine.settle_minutes}
              unit="分钟"
              onChange={(v) => updateEngine({ settle_minutes: v })}
            />
          </Field>

          <div className="field-span-2">
            <Field
              label="体检结果缓存时间"
              htmlFor="cfg-eng-diag-cache"
              hint="0 表示每次打开体检页都实时探测，默认 30 分钟"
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
        </div>
      </Block>

      <Divider />

      <Block title="风控与限流" hint="控制单轮处理量与操作节奏">
        <div className="field-grid">
          <div className="field-span-2">
            <Field
              label="最小主视频"
              htmlFor="cfg-eng-minmb"
              hint="0 表示不限制主视频最小体积"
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

          <Field label="单轮最多处理条目" htmlFor="cfg-eng-maxitems">
            <NumberUnit
              id="cfg-eng-maxitems"
              min={1}
              value={config.engine.max_items_per_run}
              unit="项"
              onChange={(v) => updateEngine({ max_items_per_run: v })}
            />
          </Field>

          <Field label="单轮写操作上限" htmlFor="cfg-eng-maxops">
            <NumberUnit
              id="cfg-eng-maxops"
              min={1}
              value={config.engine.max_ops_per_run}
              unit="次"
              onChange={(v) => updateEngine({ max_ops_per_run: v })}
            />
          </Field>

          <Field label="最小操作延时" htmlFor="cfg-eng-delaymin">
            <NumberUnit
              id="cfg-eng-delaymin"
              min={0}
              value={config.engine.op_delay_min_sec}
              unit="秒"
              onChange={(v) => updateEngine({ op_delay_min_sec: v })}
            />
          </Field>

          <Field label="最大操作延时" htmlFor="cfg-eng-delaymax">
            <NumberUnit
              id="cfg-eng-delaymax"
              min={0}
              value={config.engine.op_delay_max_sec}
              unit="秒"
              onChange={(v) => updateEngine({ op_delay_max_sec: v })}
            />
          </Field>
        </div>
      </Block>
    </>
  );
}

export function EnginePolicySection({ config, onChange }: EngineSectionProps) {
  const updateEngine = (patch: Partial<EngineConfig>) =>
    patchEngine(config, patch, onChange);

  return (
    <Block title="拦截与退避">
      <div className="switch-grid-2">
        <SwitchRow
          title="入库前重复拦截"
          desc="入库前比对指纹，重复时转入待确认"
          checked={Boolean(config.engine.duplicate_intercept)}
          onChange={(v) => updateEngine({ duplicate_intercept: v })}
          ariaLabel="入库前重复拦截"
        />
        <SwitchRow
          title="跨轮次熔断退避"
          desc="上轮触发风控熔断后，下轮自动拉长操作延时"
          checked={Boolean(config.engine.cross_run_backoff)}
          onChange={(v) => updateEngine({ cross_run_backoff: v })}
          ariaLabel="跨轮次熔断自动退避"
        />
      </div>

      <div className="field-grid">
        <Field label="来源黑名单命中策略" htmlFor="cfg-eng-bl-policy">
          <SelectInput
            id="cfg-eng-bl-policy"
            value={config.engine.blocked_source_policy ?? 'review'}
            onChange={(e) =>
              updateEngine({
                blocked_source_policy: e.target.value as BlockedSourcePolicy,
              })
            }
          >
            <option value="review">转入待确认队列（默认）</option>
            <option value="skip">直接跳过不入库</option>
          </SelectInput>
        </Field>

        <Field label="最大退避倍率" htmlFor="cfg-eng-backoff-max">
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
    <Block title="定时死链巡检" hint="按时间轮转低频检查失效链接">
      <div>
        <SwitchRow
          title="启用定时死链巡检"
          desc="按下方周期自动检查历史记录，失效时标记死链"
          checked={deadlink.enabled}
          onChange={(v) => updateDeadlink({ enabled: v })}
          ariaLabel="启用定时死链巡检"
        />
      </div>
      <div className="field-grid">
        <Field label="巡检间隔" htmlFor="cfg-dl-days">
          <NumberUnit
            id="cfg-dl-days"
            min={1}
            max={90}
            value={deadlink.interval_days}
            unit="天"
            onChange={(v) => updateDeadlink({ interval_days: Math.max(1, v) })}
          />
        </Field>
        <Field label="单批巡检上限" htmlFor="cfg-dl-limit">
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

export function EngineSection({ config, onChange }: EngineSectionProps) {
  return (
    <>
      <EngineCoreSection config={config} onChange={onChange} />
      <Divider />
      <EnginePolicySection config={config} onChange={onChange} />
      <Divider />
      <EngineDeadlinkSection config={config} onChange={onChange} />
    </>
  );
}
