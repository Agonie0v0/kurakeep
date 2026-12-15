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
      <Block title="自动整理">
        <div className="switch-grid-2">
          <SwitchRow
            title="自动整理仅预览"
            desc={config.engine.dry_run ? undefined : '自动整理会移动和清理文件。'}
            checked={config.engine.dry_run}
            onChange={(v) => updateEngine({ dry_run: v })}
            ariaLabel="自动整理仅预览"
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
              label="保留连接检查结果"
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

export function EnginePolicySection({ config, onChange }: EngineSectionProps) {
  const updateEngine = (patch: Partial<EngineConfig>) =>
    patchEngine(config, patch, onChange);

  return (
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
