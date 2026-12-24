import { useCallback, useEffect, useState } from 'react';
import { Ban, Plus, ShieldAlert, X } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button, Callout, Cluster, EmptyState, InlineRow, PageHeader, Panel, Skeleton } from '../../components/ui';
import { api } from '../../lib/api';
import { notifyConfigUpdated, onConfigUpdated } from '../../lib/configSync';
import type { BlockedSourcePolicy, PublicAppConfig } from '../../types/api';

export interface BlacklistViewProps {
  embedded?: boolean;
}

export function BlacklistView({ embedded = false }: BlacklistViewProps = {}) {
  const toast = useToast();
  const [loading, setLoading] = useState(true);
  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [input, setInput] = useState('');
  const [saving, setSaving] = useState(false);

  const loadConfig = useCallback(async () => {
    setLoading(true);
    try {
      setConfig(await api.getConfig());
    } catch (err) {
      toast.error('加载黑名单配置失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void loadConfig();
  }, [loadConfig]);

  useEffect(() => {
    return onConfigUpdated((source) => {
      if (source !== 'blacklist' && !saving) {
        void loadConfig();
      }
    });
  }, [loadConfig, saving]);

  const blockedSources = config?.words?.blocked_sources ?? [];
  const policy: BlockedSourcePolicy =
    config?.engine?.blocked_source_policy === 'skip' ? 'skip' : 'review';

  const saveBlockedSources = async (next: string[], successMsg: string) => {
    if (!config) return;
    setSaving(true);
    try {
      const updated = await api.updateConfig({
        words: {
          blocked_sources: next,
        },
      });
      setConfig(updated);
      notifyConfigUpdated('blacklist');
      toast.success(successMsg);
    } catch (err) {
      toast.error('保存来源黑名单失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  };

  const handleAdd = async () => {
    const tokens = input
      .split(/[\n,，]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    if (tokens.length === 0) {
      toast.warning('请输入域名、@前缀或发布组关键词');
      return;
    }
    const merged = Array.from(new Set([...blockedSources, ...tokens]));
    if (merged.length === blockedSources.length) {
      toast.info('规则已存在，无需重复添加');
      setInput('');
      return;
    }
    setInput('');
    await saveBlockedSources(merged, `已添加 ${merged.length - blockedSources.length} 条黑名单规则`);
  };

  const handleRemove = async (target: string) => {
    const next = blockedSources.filter((item) => item !== target);
    await saveBlockedSources(next, `已移除黑名单规则：${target}`);
  };

  const handlePolicyChange = async (nextPolicy: BlockedSourcePolicy) => {
    if (!config) return;
    setSaving(true);
    try {
      const updated = await api.updateConfig({
        engine: {
          blocked_source_policy: nextPolicy,
        },
      });
      setConfig(updated);
      notifyConfigUpdated('blacklist');
      toast.success(
        `命中策略已更新为：${nextPolicy === 'skip' ? '直接跳过不入库' : '转入待确认队列'}`,
      );
    } catch (err) {
      toast.error('更新拦截策略失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="stack" data-testid="blacklist-page">
      {!embedded ? (
        <PageHeader
          title="来源黑名单"
          meta={`${blockedSources.length} 条生效规则`}
        />
      ) : null}

      {loading ? (
        <Panel>
          <Skeleton size="md" />
          <Skeleton size="box" />
        </Panel>
      ) : !config ? (
        <Panel>
          <EmptyState
            compact
            icon={<ShieldAlert size={20} />}
            title="配置加载失败"
            actions={<Button size="sm" onClick={() => void loadConfig()}>重试</Button>}
          />
        </Panel>
      ) : (
        <Panel
          className="prism-glass-panel"
          title="拦截规则与命中策略"
          badge={
            embedded ? (
              <span className="badge tnum">{blockedSources.length} 条生效规则</span>
            ) : undefined
          }
          actions={
            <InlineRow gap="2">
              <span className="t-meta">命中策略</span>
              <select
                className="input"
                aria-label="来源黑名单命中策略"
                value={policy}
                disabled={saving}
                onChange={(e) => void handlePolicyChange(e.target.value as BlockedSourcePolicy)}
              >
                <option value="review">转入待确认（默认）</option>
                <option value="skip">直接跳过不入库</option>
              </select>
            </InlineRow>
          }
        >
          <Callout tone="info">
            <span>
              支持域名（如 <code>98tang.cc</code>）、<code>@前缀</code> 或发布组关键词，也可在待确认队列点击「忽略并屏蔽来源」。
            </span>
          </Callout>

          <InlineRow gap="2" wrap>
            <input
              type="text"
              className="input mono u-flex-wrap-item"
              value={input}
              disabled={saving}
              placeholder="输入域名、@前缀或发布组标签（支持逗号分隔多条）"
              aria-label="新增黑名单规则"
              onChange={(e) => setInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault();
                  void handleAdd();
                }
              }}
            />
            <Button
              variant="primary"
              loading={saving}
              onClick={() => void handleAdd()}
            >
              <Plus size={14} aria-hidden="true" />
              添加规则
            </Button>
          </InlineRow>

          {blockedSources.length === 0 ? (
            <EmptyState
              compact
              icon={<Ban size={20} />}
              title="暂无来源黑名单规则"
              description="添加常见推广站点域名或发布组标记后，后续命中的收件箱资源将按策略自动拦截。"
            />
          ) : (
            <Cluster gap="2">
              {blockedSources.map((source) => (
                <span
                  key={source}
                  className="badge badge-tag b-danger mono"
                >
                  <span>{source}</span>
                  <button
                    type="button"
                    className="badge-tag-close"
                    disabled={saving}
                    aria-label={`移除 ${source}`}
                    onClick={() => void handleRemove(source)}
                  >
                    <X size={13} aria-hidden="true" />
                  </button>
                </span>
              ))}
            </Cluster>
          )}
        </Panel>
      )}
    </div>
  );
}
