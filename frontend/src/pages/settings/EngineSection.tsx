import { SettingGroup, SettingRow, Toggle } from '../../components/ui';
import type { EngineConfig, PublicAppConfig } from '../../types/api';

export interface EngineSectionProps {
  config: PublicAppConfig;
  onChange: (next: PublicAppConfig) => void;
}

function NumberInput({
  id,
  min = 1,
  value,
  onChange,
}: {
  id: string;
  min?: number;
  value: number;
  onChange: (next: number) => void;
}) {
  return (
    <input
      id={id}
      type="number"
      min={min}
      value={value}
      onChange={(e) => {
        const parsed = Number(e.target.value);
        onChange(Number.isFinite(parsed) ? Math.max(min, parsed) : min);
      }}
      className="kk-input tabular-nums"
    />
  );
}

export function EngineSection({ config, onChange }: EngineSectionProps) {
  const updateEngine = (patch: Partial<EngineConfig>) => {
    onChange({ ...config, engine: { ...config.engine, ...patch } });
  };

  return (
    <div className="settings-form">
      <SettingGroup title="运行模式与调度">
        <SettingRow
          label="默认干跑模式"
          control={
            <Toggle
              checked={config.engine.dry_run}
              onChange={(v) => updateEngine({ dry_run: v })}
              ariaLabel="默认干跑模式"
            />
          }
        />
        <SettingRow
          label="后台定时巡检"
          control={
            <Toggle
              checked={config.engine.scheduler_enabled}
              onChange={(v) => updateEngine({ scheduler_enabled: v })}
              ariaLabel="后台定时巡检"
            />
          }
        />
        <SettingRow
          label="轮询间隔（秒）"
          htmlFor="cfg-eng-poll"
          control={
            <NumberInput
              id="cfg-eng-poll"
              min={10}
              value={config.engine.poll_seconds}
              onChange={(v) => updateEngine({ poll_seconds: v })}
            />
          }
        />
        <SettingRow
          label="文件静置时间（分）"
          htmlFor="cfg-eng-settle"
          control={
            <NumberInput
              id="cfg-eng-settle"
              min={0}
              value={config.engine.settle_minutes}
              onChange={(v) => updateEngine({ settle_minutes: v })}
            />
          }
        />
      </SettingGroup>

      <SettingGroup title="风控与限流">
        <SettingRow
          label="最小主视频（MB）"
          htmlFor="cfg-eng-minmb"
          control={
            <NumberInput
              id="cfg-eng-minmb"
              min={1}
              value={config.engine.min_video_mb}
              onChange={(v) => updateEngine({ min_video_mb: v })}
            />
          }
        />
        <SettingRow
          label="单轮最多处理条目"
          htmlFor="cfg-eng-maxitems"
          control={
            <NumberInput
              id="cfg-eng-maxitems"
              min={1}
              value={config.engine.max_items_per_run}
              onChange={(v) => updateEngine({ max_items_per_run: v })}
            />
          }
        />
        <SettingRow
          label="单轮写操作上限"
          htmlFor="cfg-eng-maxops"
          control={
            <NumberInput
              id="cfg-eng-maxops"
              min={1}
              value={config.engine.max_ops_per_run}
              onChange={(v) => updateEngine({ max_ops_per_run: v })}
            />
          }
        />
        <SettingRow
          label="最小操作延时（秒）"
          htmlFor="cfg-eng-delaymin"
          control={
            <NumberInput
              id="cfg-eng-delaymin"
              min={0}
              value={config.engine.op_delay_min_sec}
              onChange={(v) => updateEngine({ op_delay_min_sec: v })}
            />
          }
        />
        <SettingRow
          label="最大操作延时（秒）"
          htmlFor="cfg-eng-delaymax"
          control={
            <NumberInput
              id="cfg-eng-delaymax"
              min={0}
              value={config.engine.op_delay_max_sec}
              onChange={(v) => updateEngine({ op_delay_max_sec: v })}
            />
          }
        />
      </SettingGroup>
    </div>
  );
}
