import { Gauge, ShieldCheck } from 'lucide-react';
import { SettingGroup, Toggle } from '../../components/ui';
import type { EngineConfig, PublicAppConfig } from '../../types/api';

export interface EngineSectionProps {
  config: PublicAppConfig;
  onChange: (next: PublicAppConfig) => void;
}

function NumberUnitInput({
  id,
  min = 1,
  value,
  unit,
  onChange,
}: {
  id: string;
  min?: number;
  value: number;
  unit: string;
  onChange: (next: number) => void;
}) {
  return (
    <div className="settings-unit-wrap">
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
      <span className="settings-unit-suffix">{unit}</span>
    </div>
  );
}

export function EngineSection({ config, onChange }: EngineSectionProps) {
  const updateEngine = (patch: Partial<EngineConfig>) => {
    onChange({ ...config, engine: { ...config.engine, ...patch } });
  };

  return (
    <div className="settings-form">
      <SettingGroup title="运行模式与调度" icon={<Gauge size={15} />} tone="ok">
        <div className="settings-bento-grid">
          <div className="settings-switch-card">
            <Toggle
              label="默认干跑模式"
              checked={config.engine.dry_run}
              onChange={(v) => updateEngine({ dry_run: v })}
              ariaLabel="默认干跑模式"
            />
          </div>

          <div className="settings-switch-card">
            <Toggle
              label="后台定时巡检"
              checked={config.engine.scheduler_enabled}
              onChange={(v) => updateEngine({ scheduler_enabled: v })}
              ariaLabel="后台定时巡检"
            />
          </div>

          <div className="settings-field">
            <label className="settings-field-label" htmlFor="cfg-eng-poll">
              轮询间隔
            </label>
            <NumberUnitInput
              id="cfg-eng-poll"
              min={10}
              value={config.engine.poll_seconds}
              unit="秒"
              onChange={(v) => updateEngine({ poll_seconds: v })}
            />
          </div>

          <div className="settings-field">
            <label className="settings-field-label" htmlFor="cfg-eng-settle">
              文件静置时间
            </label>
            <NumberUnitInput
              id="cfg-eng-settle"
              min={0}
              value={config.engine.settle_minutes}
              unit="分钟"
              onChange={(v) => updateEngine({ settle_minutes: v })}
            />
          </div>
        </div>
      </SettingGroup>

      <SettingGroup
        title="风控与限流"
        icon={<ShieldCheck size={15} />}
        tone="warn"
      >
        <div className="settings-bento-3">
          <div className="settings-field">
            <label className="settings-field-label" htmlFor="cfg-eng-minmb">
              最小主视频
            </label>
            <NumberUnitInput
              id="cfg-eng-minmb"
              min={1}
              value={config.engine.min_video_mb}
              unit="MB"
              onChange={(v) => updateEngine({ min_video_mb: v })}
            />
          </div>

          <div className="settings-field">
            <label className="settings-field-label" htmlFor="cfg-eng-maxitems">
              单轮最多处理条目
            </label>
            <NumberUnitInput
              id="cfg-eng-maxitems"
              min={1}
              value={config.engine.max_items_per_run}
              unit="项"
              onChange={(v) => updateEngine({ max_items_per_run: v })}
            />
          </div>

          <div className="settings-field">
            <label className="settings-field-label" htmlFor="cfg-eng-maxops">
              单轮写操作上限
            </label>
            <NumberUnitInput
              id="cfg-eng-maxops"
              min={1}
              value={config.engine.max_ops_per_run}
              unit="次"
              onChange={(v) => updateEngine({ max_ops_per_run: v })}
            />
          </div>
        </div>

        <div className="settings-bento-grid">
          <div className="settings-field">
            <label className="settings-field-label" htmlFor="cfg-eng-delaymin">
              最小操作延时
            </label>
            <NumberUnitInput
              id="cfg-eng-delaymin"
              min={0}
              value={config.engine.op_delay_min_sec}
              unit="秒"
              onChange={(v) => updateEngine({ op_delay_min_sec: v })}
            />
          </div>

          <div className="settings-field">
            <label className="settings-field-label" htmlFor="cfg-eng-delaymax">
              最大操作延时
            </label>
            <NumberUnitInput
              id="cfg-eng-delaymax"
              min={0}
              value={config.engine.op_delay_max_sec}
              unit="秒"
              onChange={(v) => updateEngine({ op_delay_max_sec: v })}
            />
          </div>
        </div>
      </SettingGroup>
    </div>
  );
}
