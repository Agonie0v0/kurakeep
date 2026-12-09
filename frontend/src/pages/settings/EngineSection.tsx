import type { EngineConfig, PublicAppConfig } from '../../types/api';
import { Block, Divider, Field, NumberUnit, SwitchRow } from './fields';

export interface EngineSectionProps {
  config: PublicAppConfig;
  onChange: (next: PublicAppConfig) => void;
}

export function EngineSection({ config, onChange }: EngineSectionProps) {
  const updateEngine = (patch: Partial<EngineConfig>) => {
    onChange({ ...config, engine: { ...config.engine, ...patch } });
  };

  return (
    <>
      <Block title="运行模式与调度">
        <div>
          <SwitchRow
            title="默认干跑模式"
            desc="只生成预览不真正移动文件，确认无误后再关闭"
            checked={config.engine.dry_run}
            onChange={(v) => updateEngine({ dry_run: v })}
            ariaLabel="默认干跑模式"
          />
          <SwitchRow
            title="后台定时巡检"
            desc="按下方轮询间隔自动扫描收件箱并整理"
            checked={config.engine.scheduler_enabled}
            onChange={(v) => updateEngine({ scheduler_enabled: v })}
            ariaLabel="后台定时巡检"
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

          <Field label="文件静置时间" htmlFor="cfg-eng-settle">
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

      <Block title="风控与限流" hint="控制每轮的处理量与写操作节奏，避免触发网盘风控">
        <div className="field-grid">
          <Field label="最小主视频" htmlFor="cfg-eng-minmb">
            <NumberUnit
              id="cfg-eng-minmb"
              min={1}
              value={config.engine.min_video_mb}
              unit="MB"
              onChange={(v) => updateEngine({ min_video_mb: v })}
            />
          </Field>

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

          <span aria-hidden="true" />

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
