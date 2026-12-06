import { useState } from 'react';
import {
  ArrowRight,
  FlaskConical,
  Play,
  Sparkles,
  Wand2,
} from 'lucide-react';
import { useToast } from '../components/Toast';
import { Badge, Button, Card, EmptyState, ToggleSwitch } from '../components/ui';
import { api } from '../lib/api';
import type { RouteMode, SandboxResultItem } from '../types/api';

const SAMPLE_INPUTS = [
  'hhd800.com@SSIS-816-C.mp4',
  '[ThZu.Cc]IPZZ-123-UC_CD1.mkv',
  'FC2-PPV-3456789 无码流出 1080p.mp4',
  '200GANA-2890 中文字幕.mp4',
  '[91porn.com][最新地址 收藏不迷路] 2025-02-14 深圳约拍实录 1080p x265.mp4',
  '【威尼斯人 永久发布页】探花精选 2024-11-20 酒店日常 4K.mkv',
  'HEYZO-3120-A.mp4',
  'HEYZO-3120-B.mp4',
].join('\n');

export function SandboxPage() {
  const toast = useToast();
  const [rawInputs, setRawInputs] = useState(SAMPLE_INPUTS);
  const [routeMode, setRouteMode] = useState<RouteMode>('mixed');
  const [liveScrape, setLiveScrape] = useState(false);
  const [running, setRunning] = useState(false);
  const [results, setResults] = useState<SandboxResultItem[]>([]);

  const handleRun = async () => {
    const inputs = rawInputs
      .split(/\r?\n/)
      .map((s) => s.trim())
      .filter(Boolean);
    if (inputs.length === 0) {
      toast.warning('请先输入至少一行测试名称');
      return;
    }
    setRunning(true);
    try {
      const res = await api.testSandbox({
        inputs,
        route_mode: routeMode,
        live_scrape: liveScrape,
      });
      setResults(Array.isArray(res.results) ? res.results : []);
      toast.success(`沙盒测试完成`, `共解析 ${res.results?.length ?? 0} 条输入`);
    } catch (err) {
      toast.error('沙盒测试失败', err instanceof Error ? err.message : undefined);
    } finally {
      setRunning(false);
    }
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight text-[var(--text-primary)]">
            规则与刮削沙盒
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-secondary)]">
            离线或联机测试番号提取、国产洗名、后缀/分片识别及最终模板渲染路径（不读写网盘）
          </p>
        </div>

        <Button
          size="sm"
          variant="secondary"
          onClick={() => setRawInputs(SAMPLE_INPUTS)}
        >
          <Wand2 className="h-3.5 w-3.5 text-[var(--brand)]" />
          填入典型测试样本
        </Button>
      </div>

      <div className="grid gap-5 lg:grid-cols-12">
        <Card
          title="测试输入与参数"
          subtitle="每行输入一个待测文件名或文件夹名"
          className="lg:col-span-5"
        >
          <div className="space-y-4">
            <div>
              <label
                htmlFor="sandbox-inputs"
                className="mb-1.5 block text-xs font-medium text-[var(--text-secondary)]"
              >
                待测试列表（按行分隔）
              </label>
              <textarea
                id="sandbox-inputs"
                rows={10}
                value={rawInputs}
                onChange={(e) => setRawInputs(e.target.value)}
                placeholder="输入文件名或目录名，每行一条..."
                className="kk-input w-full p-3 font-mono text-xs leading-relaxed"
              />
            </div>

            <div>
              <span className="mb-1.5 block text-xs font-medium text-[var(--text-secondary)]">
                路由模式
              </span>
              <div className="grid grid-cols-3 gap-2">
                {(
                  [
                    ['mixed', '混合自动分流'],
                    ['jav', '强制日区 JAV'],
                    ['cn', '强制国产洗名'],
                  ] as const
                ).map(([mode, label]) => (
                  <button
                    key={mode}
                    type="button"
                    onClick={() => setRouteMode(mode)}
                    className={`rounded-lg border px-2.5 py-2 text-xs font-medium transition-colors ${
                      routeMode === mode
                        ? 'border-[var(--brand-soft-border)] bg-[var(--brand-soft)] text-[var(--brand)]'
                        : 'border-[var(--border-subtle)] bg-[var(--bg-subtle)] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]'
                    }`}
                  >
                    {label}
                  </button>
                ))}
              </div>
            </div>

            <div className="kk-card-subtle p-3">
              <ToggleSwitch
                checked={liveScrape}
                onChange={setLiveScrape}
                label="实时联网请求 MetaTube"
                description="开启后将实际调用 MetaTube 获取演员、片名并按模板渲染最终目录"
              />
            </div>

            <Button
              variant="primary"
              loading={running}
              onClick={() => void handleRun()}
              className="w-full"
            >
              <Play className="h-4 w-4" />
              开始解析与预览
            </Button>
          </div>
        </Card>

        <Card
          title="解析与渲染结果"
          subtitle={`共 ${results.length} 条结果`}
          className="lg:col-span-7"
        >
          {results.length === 0 ? (
            <EmptyState
              icon={<FlaskConical className="h-5 w-5" />}
              title="等待运行沙盒测试"
              description="左侧已预置涵盖有码、无码、FC2、素人、分片、中字与国产广告词的混合样本，点击「开始解析与预览」即可查看每条命中的规则与渲染输出。"
            />
          ) : (
            <div className="space-y-3">
              {results.map((r, idx) => {
                const mediaType = (r.media_type || r.type || 'cn').toLowerCase();
                const isJav = mediaType === 'jav';
                const num = r.number || r.jav_number || '';
                const part = r.part || r.part_label || '';
                const scrapedTitle = r.scraped_title || r.movie?.title || '';
                const actors = r.actors ?? r.movie?.actors ?? [];
                const provider = r.provider || r.movie?.provider || '';
                const renderedTitle = r.clean_title || r.title || '';
                const finalPath =
                  r.target_path ||
                  [r.target_dir, r.target_file].filter(Boolean).join('/');

                return (
                  <div
                    key={`${r.input}-${idx}`}
                    className="kk-card-subtle space-y-2 p-3.5"
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Badge variant={isJav ? 'coral-solid' : 'brand-solid'}>
                          {isJav ? '日区 JAV' : '国产洗名'}
                        </Badge>
                        {num ? <Badge variant="coral">{num}</Badge> : null}
                        {r.suffix ? <Badge variant="ok-solid">{r.suffix}</Badge> : null}
                        {part ? <Badge variant="info">{part}</Badge> : null}
                        {r.confidence ? (
                          <Badge variant="neutral">置信度 {r.confidence}</Badge>
                        ) : null}
                        {provider ? <Badge variant="brand">{provider}</Badge> : null}
                      </div>
                    </div>

                    <p className="break-all font-mono text-xs text-[var(--text-muted)]">
                      输入：{r.input}
                    </p>

                    {scrapedTitle || renderedTitle ? (
                      <div className="space-y-0.5 text-xs">
                        {scrapedTitle ? (
                          <p className="font-medium text-[var(--text-primary)]">
                            刮削片名：{scrapedTitle}
                          </p>
                        ) : renderedTitle ? (
                          <p className="font-medium text-[var(--text-primary)]">
                            清洗标题：{renderedTitle}
                          </p>
                        ) : null}
                        {actors.length > 0 ? (
                          <p className="text-[var(--text-secondary)]">
                            演员：{actors.join('、')}
                          </p>
                        ) : null}
                      </div>
                    ) : null}

                    {finalPath ? (
                      <div className="flex items-start gap-1.5 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-2 font-mono text-xs text-[var(--brand)]">
                        <ArrowRight className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                        <span className="break-all">{finalPath}</span>
                      </div>
                    ) : null}

                    {r.scrape_error || r.error || r.message ? (
                      <p className="flex items-center gap-1.5 text-xs text-[var(--warn)]">
                        <Sparkles className="h-3.5 w-3.5 shrink-0" />
                        {r.scrape_error || r.error || r.message}
                      </p>
                    ) : null}
                  </div>
                );
              })}
            </div>
          )}
        </Card>
      </div>
    </div>
  );
}
