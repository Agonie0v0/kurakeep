import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  Crop,
  Download,
  ExternalLink,
  Eye,
  FileCode2,
  FileText,
  FolderSync,
  Languages,
  Link2,
  Play,
  RefreshCw,
  Save,
  Search,
  Sparkles,
  Subtitles,
  Trash2,
  Upload,
} from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  Callout,
  Chip,
  Cluster,
  ConfirmDialog,
  InlineRow,
  Modal,
  Skeleton,
  Stack,
  TableWrap,
  type BadgeVariant,
} from '../../components/ui';
import {
  api,
  buildMediaArtworkUrl,
  type MediaReorganizeResultWithRoot,
  type NFODeliveryResult,
} from '../../lib/api';
import { formatBytes } from '../../lib/format';
import { usePrivacyMode } from '../../lib/theme';
import { safeExternalHref } from '../../lib/url';
import type {
  MediaAsset,
  MediaDetail,
  MediaProbeResult,
  MediaRescrapeResult,
  MediaRoot,
  NFODocumentView,
  ScraperProviderItem,
  SubtitleFileView,
  SubtitleOnlinePreview,
  SubtitleProviderInfo,
  SubtitleProvidersResponse,
  SubtitleSearchResult,
  SubtitleTranslateMode,
  WatermarkPosition,
  WatermarkStyle,
} from '../../types/api';
import '../../styles/subtitles.css';
import { PosterCropModal } from './PosterCropModal';
import { SubtitleEditorModal } from './SubtitleEditorModal';

/* ==================== NFO 编辑器标签页 ==================== */

export interface NfoTabPanelProps {
  loading: boolean;
  saving: boolean;
  error: string;
  docInfo: NFODocumentView['document'];
  xml: string;
  dirty: boolean;
  delivery: NFODeliveryResult | null;
  onXmlChange: (nextXml: string) => void;
  onReload: () => void;
  onSave: () => void;
}

export function NfoTabPanel({
  loading,
  saving,
  error,
  docInfo,
  xml,
  dirty,
  delivery,
  onXmlChange,
  onReload,
  onSave,
}: NfoTabPanelProps) {
  if (loading) {
    return (
      <div className="u-grid u-gap-2">
        <Skeleton size="row" />
        <Skeleton size="tall" />
      </div>
    );
  }

  const docNum = typeof docInfo?.Num === 'string' ? docInfo.Num : '';
  const docTitle = typeof docInfo?.Title === 'string' ? docInfo.Title : '';
  const docLockData = Boolean(docInfo?.LockData);
  const docExtraCount = Array.isArray(docInfo?.ExtraNodes) ? docInfo.ExtraNodes.length : 0;

  return (
    <div className="u-grid u-gap-3" data-testid="media-nfo-tab">
      {error ? (
        <Callout tone="danger" title="读取 NFO 失败">
          {error}
        </Callout>
      ) : null}

      {delivery && delivery.status !== 'synced' ? (
        <Callout
          tone={delivery.status === 'failed' ? 'danger' : 'warn'}
          icon={<AlertTriangle size={16} />}
          title={
            delivery.status === 'failed'
              ? 'NFO 已保存到数据库，但写入磁盘失败'
              : delivery.status === 'partial'
                ? 'NFO 已保存到数据库，部分目标写入存在警告'
                : 'NFO 仅保存在数据库缓存中（未写入磁盘）'
          }
          data-testid="media-nfo-delivery-callout"
          actions={
            <Button
              size="sm"
              variant="secondary"
              loading={saving}
              onClick={onSave}
              data-testid="media-nfo-retry-btn"
            >
              <RefreshCw size={13} aria-hidden="true" />
              重试写入磁盘
            </Button>
          }
        >
          <div className="u-grid u-gap-1 t-meta">
            <div>
              状态：<code className="mono">{delivery.status}</code>
              {delivery.written_targets && delivery.written_targets.length > 0
                ? ` · 已写入：${delivery.written_targets.join(', ')}`
                : ' · 已写入 0 个目标'}
            </div>
            {delivery.warnings && delivery.warnings.length > 0 ? (
              <ul className="u-m-0" style={{ paddingLeft: '1rem' }}>
                {delivery.warnings.map((w, idx) => (
                  <li key={idx}>{w}</li>
                ))}
              </ul>
            ) : null}
          </div>
        </Callout>
      ) : null}

      <InlineRow justify="between" wrap gap="2">
        <InlineRow gap="2" wrap>
          {docNum ? <span className="badge mono">{docNum}</span> : null}
          {docTitle ? <span className="badge">{docTitle}</span> : null}
          {docLockData ? <Badge variant="warn">LockData 已开启</Badge> : null}
          {docExtraCount > 0 ? (
            <span className="badge">保留 {docExtraCount} 个扩展节点</span>
          ) : null}
          {dirty ? <Badge variant="warn">未保存</Badge> : null}
        </InlineRow>
        <InlineRow gap="2">
          <Button size="sm" onClick={onReload} disabled={saving}>
            <RefreshCw size={13} aria-hidden="true" />
            重新加载
          </Button>
          <Button
            size="sm"
            variant="primary"
            loading={saving}
            onClick={onSave}
            data-testid="media-nfo-save-btn"
          >
            <Save size={13} aria-hidden="true" />
            保存 NFO
          </Button>
        </InlineRow>
      </InlineRow>

      <textarea
        className="media-nfo-editor"
        aria-label="movie.nfo XML 编辑器"
        data-testid="media-nfo-textarea"
        value={xml}
        onChange={(e) => onXmlChange(e.target.value)}
        spellCheck={false}
      />
    </div>
  );
}

/* ==================== 图片管理标签页（含裁切 / 水印 / 上传 / 预告片） ==================== */

const WATERMARK_BADGE_OPTIONS: ReadonlyArray<{ value: string; label: string }> = [
  { value: '4K', label: '4K' },
  { value: '8K', label: '8K' },
  { value: 'SUB', label: 'SUB · 中字' },
  { value: 'UC', label: 'UC · 无码' },
  { value: 'VR', label: 'VR' },
  { value: 'HDR', label: 'HDR' },
  { value: 'LTX', label: 'LTX · 破解模型' },
];
const WATERMARK_POSITIONS: ReadonlyArray<readonly [WatermarkPosition, string]> = [
  ['top_left', '左上角'],
  ['top_right', '右上角'],
  ['bottom_left', '左下角'],
  ['bottom_right', '右下角'],
];
const WATERMARK_STYLES: ReadonlyArray<readonly [WatermarkStyle, string]> = [
  ['pill', '胶囊标签'],
  ['ribbon', '斜角丝带'],
  ['minimal', '极简文字'],
];

export function ArtworkTabPanel({
  detail,
  artBust,
  onArtworkMutated,
  onPlayTrailer,
  onCropOpenChange,
}: {
  detail: MediaDetail;
  artBust: number;
  onArtworkMutated: () => void;
  onPlayTrailer?: () => void;
  onCropOpenChange?: (open: boolean) => void;
}) {
  const toast = useToast();
  const [privacyMode] = usePrivacyMode();
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const item = detail.item;

  const [cropOpen, setCropOpen] = useState(false);
  const [uploadKind, setUploadKind] = useState<string>('poster');
  const [remoteUrl, setRemoteUrl] = useState('');
  const [busy, setBusy] = useState<'upload' | 'url' | 'watermark' | null>(null);

  useEffect(() => {
    onCropOpenChange?.(cropOpen);
  }, [cropOpen, onCropOpenChange]);

  useEffect(() => {
    return () => {
      onCropOpenChange?.(false);
    };
  }, [onCropOpenChange]);

  const [customBadgeOptions, setCustomBadgeOptions] = useState<
    ReadonlyArray<{ value: string; label: string }>
  >([]);

  useEffect(() => {
    let active = true;
    void api
      .getConfig()
      .then((cfg) => {
        if (!active) return;
        const builtin = new Set(WATERMARK_BADGE_OPTIONS.map((b) => b.value));
        const extras: Array<{ value: string; label: string }> = [];
        for (const rule of cfg.artwork?.watermark_custom_rules ?? []) {
          const code = (rule.label || '').trim().toUpperCase();
          if (!code || builtin.has(code)) continue;
          builtin.add(code);
          extras.push({ value: code, label: `${code} · 自定义` });
        }
        setCustomBadgeOptions(extras);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, []);

  const allWatermarkOptions = [...WATERMARK_BADGE_OPTIONS, ...customBadgeOptions];

  const [wmBadges, setWmBadges] = useState<string[]>(() => {
    const out: string[] = [];
    if (item.quality_tier === '4K' || item.quality_tier === '8K') out.push(item.quality_tier);
    if (item.has_subtitle) out.push('SUB');
    if (item.is_uncensored) out.push('UC');
    if (item.is_vr) out.push('VR');
    if (item.is_hdr) out.push('HDR');
    const combined = `${item.target_dir} ${item.title} ${item.original_title} ${item.number}`;
    if (/(?:^|[^A-Za-z0-9])LTX(?:$|[^A-Za-z0-9])/i.test(combined)) {
      out.push('LTX');
    }
    return out.length > 0 ? out : ['4K'];
  });
  const [wmPos, setWmPos] = useState<WatermarkPosition>('top_left');
  const [wmStyle, setWmStyle] = useState<WatermarkStyle>('pill');

  const extrafanartAssets = detail.assets.filter(
    (a: MediaAsset) => a.kind === 'extrafanart' && a.status === 'present',
  );
  const hasPosterAsset = detail.assets.some((a) => a.kind === 'poster' && a.status === 'present');
  const hasFanartAsset = detail.assets.some((a) => a.kind === 'fanart' && a.status === 'present');
  const hasTrailerAsset = detail.assets.some((a) => a.kind === 'trailer' && a.status === 'present');

  const handleUploadFile = async (file: File | undefined) => {
    if (!file) return;
    setBusy('upload');
    try {
      await api.uploadMediaArtworkFile(item.id, uploadKind, file);
      toast.success(`已上传并更新 ${uploadKind}`);
      onArtworkMutated();
    } catch (err) {
      toast.error('上传图片失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBusy(null);
      if (fileInputRef.current) fileInputRef.current.value = '';
    }
  };

  const handleUploadUrl = async () => {
    const u = remoteUrl.trim();
    if (!u) {
      toast.warning('请输入 http/https 图片链接');
      return;
    }
    setBusy('url');
    try {
      await api.uploadMediaArtworkUrl(item.id, uploadKind, u);
      setRemoteUrl('');
      toast.success(`已通过链接更新 ${uploadKind}`);
      onArtworkMutated();
    } catch (err) {
      toast.error('拉取远程图片失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBusy(null);
    }
  };

  const handleApplyWatermark = async () => {
    setBusy('watermark');
    try {
      await api.watermarkMediaArtwork(item.id, {
        badges: wmBadges,
        position: wmPos,
        style: wmStyle,
      });
      toast.success('角标水印已重新应用');
      onArtworkMutated();
    } catch (err) {
      toast.error('应用水印失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBusy(null);
    }
  };

  const toggleBadge = (b: string) => {
    setWmBadges((prev) =>
      prev.includes(b) ? prev.filter((x) => x !== b) : [...prev, b],
    );
  };

  const standardKinds = [
    { kind: 'poster', label: '海报 (poster.jpg)', poster: true },
    { kind: 'thumb', label: '缩略图 (thumb.jpg)', poster: false },
    { kind: 'fanart', label: '剧照背景 (fanart.jpg)', poster: false },
  ] as const;

  return (
    <div className="u-grid u-gap-4" data-testid="media-artwork-tab">
      <div className="media-artwork-grid">
        {standardKinds.map(({ kind, label, poster }) => {
          const asset = detail.assets.find((a) => a.kind === kind);
          const url = buildMediaArtworkUrl(item.id, kind, artBust);
          return (
            <div className="media-artwork-card" key={kind}>
              <div className="u-flex u-between u-items-center u-gap-1">
                <span className="t-item">{label}</span>
                {asset?.status === 'present' ? (
                  <Badge variant="ok">已有</Badge>
                ) : (
                  <Badge variant="warn">{asset?.status || '待检查'}</Badge>
                )}
              </div>
              <div className={`media-artwork-preview${poster ? ' is-poster' : ''}`}>
                {privacyMode ? (
                  <span className="t-meta">隐私模式已隐藏</span>
                ) : (
                  <img
                    src={url}
                    alt={label}
                    loading="lazy"
                    onError={(e) => {
                      e.currentTarget.style.display = 'none';
                    }}
                  />
                )}
              </div>
              <div className="t-meta tnum">
                {asset?.width && asset?.height ? `${asset.width}×${asset.height}` : '—'}
                {asset?.size ? ` · ${formatBytes(asset.size)}` : ''}
              </div>
            </div>
          );
        })}
      </div>

      {/* 操作：裁切 & 预告片 */}
      <InlineRow gap="2" wrap>
        <Button
          size="sm"
          variant="primary"
          disabled={!hasPosterAsset && !hasFanartAsset}
          onClick={() => setCropOpen(true)}
          data-testid="media-open-crop-btn"
        >
          <Crop size={14} aria-hidden="true" />
          手动裁切海报 (2:3)
        </Button>
        {hasTrailerAsset && onPlayTrailer ? (
          <Button size="sm" onClick={onPlayTrailer}>
            <Play size={14} aria-hidden="true" />
            播放预告片
          </Button>
        ) : null}
      </InlineRow>

      {/* 重新应用水印 */}
      <div className="media-surface-box">
        <div className="u-flex u-between u-items-center u-wrap u-gap-2">
          <strong className="t-item">重新应用角标水印</strong>
          <Button
            size="sm"
            variant="primary"
            loading={busy === 'watermark'}
            disabled={busy !== null || wmBadges.length === 0}
            onClick={() => void handleApplyWatermark()}
            data-testid="media-apply-watermark-btn"
          >
            <Sparkles size={13} aria-hidden="true" />
            应用水印到 Poster / Thumb
          </Button>
        </div>
        <div className="media-check-grid">
          {allWatermarkOptions.map((b) => (
            <label className="media-check-label" key={b.value}>
              <input
                type="checkbox"
                checked={wmBadges.includes(b.value)}
                onChange={() => toggleBadge(b.value)}
              />
              {b.label}
            </label>
          ))}
        </div>
        <InlineRow gap="2" wrap>
          <select
            className="input is-sm"
            aria-label="水印位置"
            value={wmPos}
            onChange={(e) => setWmPos(e.target.value as WatermarkPosition)}
          >
            {WATERMARK_POSITIONS.map(([val, lbl]) => (
              <option key={val} value={val}>
                位置：{lbl}
              </option>
            ))}
          </select>
          <select
            className="input is-sm"
            aria-label="水印样式"
            value={wmStyle}
            onChange={(e) => setWmStyle(e.target.value as WatermarkStyle)}
          >
            {WATERMARK_STYLES.map(([val, lbl]) => (
              <option key={val} value={val}>
                样式：{lbl}
              </option>
            ))}
          </select>
        </InlineRow>
      </div>

      {/* 上传 / URL 替换 */}
      <div className="media-surface-box">
        <strong className="t-item">上传本地图片或远程 URL 替换</strong>
        <InlineRow gap="2" wrap>
          <select
            className="input is-sm"
            aria-label="替换图片类型"
            value={uploadKind}
            onChange={(e) => setUploadKind(e.target.value)}
          >
            <option value="poster">Poster 海报</option>
            <option value="thumb">Thumb 缩略图</option>
            <option value="fanart">Fanart 剧照</option>
            <option value="extrafanart">ExtraFanart 额外剧照</option>
            <option value="trailer">Trailer 预告片</option>
          </select>
          <input
            ref={fileInputRef}
            type="file"
            accept={uploadKind === 'trailer' ? 'video/*' : 'image/*'}
            hidden
            onChange={(e) => void handleUploadFile(e.target.files?.[0])}
          />
          <Button
            size="sm"
            loading={busy === 'upload'}
            disabled={busy !== null}
            onClick={() => fileInputRef.current?.click()}
          >
            <Upload size={13} aria-hidden="true" />
            选择本地文件
          </Button>
        </InlineRow>
        <InlineRow gap="2">
          <input
            type="url"
            className="input is-sm mono u-flex-1"
            placeholder="https://... 输入远程图片链接"
            aria-label="远程图片链接"
            value={remoteUrl}
            onChange={(e) => setRemoteUrl(e.target.value)}
          />
          <Button
            size="sm"
            loading={busy === 'url'}
            disabled={busy !== null || !remoteUrl.trim()}
            onClick={() => void handleUploadUrl()}
          >
            <Link2 size={13} aria-hidden="true" />
            URL 拉取替换
          </Button>
        </InlineRow>
      </div>

      {/* Extrafanart 画廊 */}
      {extrafanartAssets.length > 0 ? (
        <div className="u-grid u-gap-2">
          <span className="t-label">额外剧照 ExtraFanart ({extrafanartAssets.length})</span>
          <div className="media-artwork-grid">
            {extrafanartAssets.map((ex) => (
              <div className="media-artwork-card" key={ex.id}>
                <div className="media-artwork-preview">
                  {privacyMode ? (
                    <span className="t-meta">隐私模式</span>
                  ) : (
                    <img
                      src={buildMediaArtworkUrl(item.id, `extrafanart/${ex.asset_key}`, artBust)}
                      alt={ex.asset_key}
                      loading="lazy"
                    />
                  )}
                </div>
                <span className="t-meta mono trunc" title={ex.asset_key}>
                  {ex.asset_key}
                </span>
              </div>
            ))}
          </div>
        </div>
      ) : null}

      <PosterCropModal
        open={cropOpen}
        itemId={item.id}
        title={item.title || item.number}
        hasPoster={hasPosterAsset || Boolean(item.history_id)}
        hasFanart={hasFanartAsset}
        bust={artBust}
        onClose={() => setCropOpen(false)}
        onCropped={() => onArtworkMutated()}
      />
    </div>
  );
}

/* ==================== 字幕管理标签页（列表 / 编辑 / 在线搜索与下载） ==================== */

function isChineseSubLang(lang?: string): boolean {
  const clean = (lang || '').trim().toLowerCase();
  return (
    clean === 'zh' ||
    clean.startsWith('zh-') ||
    clean.startsWith('zh_') ||
    clean === 'chs' ||
    clean === 'cht' ||
    clean === 'cn' ||
    clean === 'zho' ||
    clean === 'chi'
  );
}

function formatSubLangBadge(lang?: string): { label: string; variant: BadgeVariant } {
  const raw = (lang || '').trim();
  const low = raw.toLowerCase();
  if (!raw) return { label: '未知', variant: 'neutral' };
  if (low === 'zh-hans' || low === 'zh_cn' || low === 'zh-cn' || low === 'chs' || low === 'sc') {
    return { label: '简中', variant: 'ok' };
  }
  if (low === 'zh-hant' || low === 'zh_tw' || low === 'zh-tw' || low === 'cht' || low === 'tc') {
    return { label: '繁中', variant: 'ok' };
  }
  if (low === 'zh' || low === 'zho' || low === 'chi' || low === 'cn') {
    return { label: '中文', variant: 'ok' };
  }
  if (low === 'ja' || low === 'jp' || low === 'jpn') {
    return { label: '日语', variant: 'brand' };
  }
  if (low === 'en' || low === 'eng') {
    return { label: '英语', variant: 'neutral' };
  }
  if (low === 'ko' || low === 'kor') {
    return { label: '韩语', variant: 'neutral' };
  }
  return { label: raw, variant: 'neutral' };
}

function subProviderCategoryVariant(category?: string): BadgeVariant {
  switch ((category || '').trim().toLowerCase()) {
    case 'jp_primary':
      return 'coral';
    case 'archive':
      return 'ok';
    case 'custom':
      return 'warn';
    default:
      return 'neutral';
  }
}

function fallbackSubProviderName(id: string): string {
  switch ((id || '').trim().toLowerCase()) {
    case 'subtitlecat':
      return 'SubtitleCat';
    case 'xunlei':
      return '迅雷云字幕';
    case 'github':
      return 'GitHub 字幕仓';
    case 'local_dir':
      return '本地字幕库';
    default:
      return id;
  }
}

function inferSubFormat(result: SubtitleSearchResult): string {
  const explicit = (result.Format || '').trim().replace(/^\./, '').toUpperCase();
  if (explicit) return explicit;
  const name = (result.Filename || '').trim();
  const dotIdx = name.lastIndexOf('.');
  if (dotIdx > 0 && dotIdx < name.length - 1) {
    const ext = name.slice(dotIdx + 1).toUpperCase();
    if (ext.length <= 5 && /^[A-Z0-9]+$/.test(ext)) return ext;
  }
  return '';
}

function subTranslateModeLabel(mode?: SubtitleTranslateMode | string): string {
  switch (mode) {
    case 'zh-Hans':
      return '简中';
    case 'zh-Hant':
      return '繁中';
    case 'bilingual':
      return '双语';
    default:
      return '原样';
  }
}

function isSubtitleTimingLine(line: string): boolean {
  const trimmed = line.trim();
  return (
    /^\d{2}:\d{2}:\d{2}[,.]\d{3}\s*-->\s*\d{2}:\d{2}:\d{2}[,.]\d{3}/.test(trimmed) ||
    /^Dialogue:\s/i.test(trimmed)
  );
}

export function SubtitlesTabPanel({
  detail,
  onDetailRefresh,
  onSubtitleEditorOpenChange,
}: {
  detail: MediaDetail;
  onDetailRefresh: () => void;
  onSubtitleEditorOpenChange?: (open: boolean) => void;
}) {
  const toast = useToast();
  const item = detail.item;

  const [subs, setSubs] = useState<SubtitleFileView[]>([]);
  const [loading, setLoading] = useState(true);
  const [editingSub, setEditingSub] = useState<SubtitleFileView | null>(null);

  // 数据源与翻译器状态
  const [providersInfo, setProvidersInfo] = useState<SubtitleProvidersResponse | null>(null);
  const [selectedProviders, setSelectedProviders] = useState<string[]>([]);

  // 搜索与分段/同步选项
  const [searchNum, setSearchNum] = useState(item.number || item.original_number || '');
  const [searchTitle, setSearchTitle] = useState(item.original_title || item.title || '');
  const [searchLangs, setSearchLangs] = useState('zh-Hans,zh-Hant,zh,ja');
  const [selectedPart, setSelectedPart] = useState<number>(0);
  const [syncStrm, setSyncStrm] = useState<boolean>(true);
  const [searching, setSearching] = useState(false);
  const [busyKey, setBusyKey] = useState<string>('');
  const [results, setResults] = useState<SubtitleSearchResult[]>([]);
  const [warnings, setWarnings] = useState<string[]>([]);

  // 在线预览模态框
  const [previewTarget, setPreviewTarget] = useState<SubtitleSearchResult | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState('');
  const [previewData, setPreviewData] = useState<SubtitleOnlinePreview | null>(null);
  const [previewTranslateMode, setPreviewTranslateMode] =
    useState<SubtitleTranslateMode>('');
  const previewSeqRef = useRef(0);

  useEffect(() => {
    onSubtitleEditorOpenChange?.(editingSub !== null || previewTarget !== null);
  }, [editingSub, previewTarget, onSubtitleEditorOpenChange]);

  useEffect(() => {
    return () => {
      onSubtitleEditorOpenChange?.(false);
    };
  }, [onSubtitleEditorOpenChange]);

  useEffect(() => {
    let active = true;
    void api
      .getSubtitleProviders()
      .then((res) => {
        if (active) setProvidersInfo(res);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, []);

  const providerMap = useMemo(() => {
    const map = new Map<string, SubtitleProviderInfo>();
    for (const p of providersInfo?.providers ?? []) {
      map.set(p.id.toLowerCase(), p);
    }
    return map;
  }, [providersInfo]);

  const multiPartVideos = useMemo(() => {
    const partMap = new Map<number, string>();
    for (const f of detail.files ?? []) {
      if ((f.kind === 'video' || f.kind === 'strm') && f.part > 0 && !partMap.has(f.part)) {
        partMap.set(f.part, f.file_name);
      }
    }
    return Array.from(partMap.entries())
      .sort((a, b) => a[0] - b[0])
      .map(([part, fileName]) => ({ part, fileName }));
  }, [detail.files]);

  const loadSubs = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.listMediaSubtitles(item.id);
      setSubs(res.items ?? []);
    } catch (err) {
      toast.error('读取字幕列表失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [item.id, toast]);

  useEffect(() => {
    previewSeqRef.current += 1;
    setSearchNum(item.number || item.original_number || '');
    setSearchTitle(item.original_title || item.title || '');
    setSelectedPart(0);
    setResults([]);
    setWarnings([]);
    setPreviewTarget(null);
    setPreviewData(null);
    setPreviewError('');
    setPreviewTranslateMode('');
    void loadSubs();
  }, [item.id, item.number, item.original_number, item.original_title, item.title, loadSubs]);

  const toggleProviderFilter = (id: string) => {
    setSelectedProviders((prev) =>
      prev.includes(id) ? prev.filter((p) => p !== id) : [...prev, id],
    );
  };

  const handleSearch = async () => {
    setSearching(true);
    setWarnings([]);
    try {
      const langs = searchLangs
        .split(/[,，\s]+/)
        .map((s) => s.trim())
        .filter(Boolean);
      const res = await api.searchMediaSubtitles(item.id, {
        number: searchNum.trim(),
        title: searchTitle.trim(),
        langs,
        ...(selectedProviders.length > 0 ? { providers: selectedProviders } : {}),
        ...(selectedPart > 0 ? { part: selectedPart } : {}),
        year: item.year || undefined,
      });
      setResults(res.items ?? []);
      setWarnings(res.warnings ?? []);
      if ((res.items ?? []).length === 0) {
        toast.info('未检索到匹配的在线字幕');
      }
    } catch (err) {
      toast.error('搜索在线字幕失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSearching(false);
    }
  };

  const openOnlinePreview = async (cand: SubtitleSearchResult) => {
    const seq = ++previewSeqRef.current;
    setPreviewTarget(cand);
    setPreviewData(null);
    setPreviewError('');
    setPreviewLoading(true);
    setPreviewTranslateMode('');
    try {
      const data = await api.previewOnlineSubtitle({ result: cand, max_lines: 80 });
      if (seq === previewSeqRef.current) {
        setPreviewData(data);
      }
    } catch (err) {
      if (seq === previewSeqRef.current) {
        const msg = err instanceof Error ? err.message : '无法加载在线字幕预览';
        setPreviewError(msg);
        toast.error('加载字幕预览失败', msg);
      }
    } finally {
      if (seq === previewSeqRef.current) {
        setPreviewLoading(false);
      }
    }
  };

  const handleDownloadLocal = async (
    cand: SubtitleSearchResult,
    translateMode: SubtitleTranslateMode = '',
  ) => {
    const key = `local:${cand.Provider}:${cand.ID || cand.Filename}:${translateMode}`;
    setBusyKey(key);
    try {
      const { filename } = await api.downloadSubtitleFile({
        result: cand,
        preferred_filename: item.number || cand.Filename,
        ...(translateMode ? { translate_mode: translateMode } : {}),
      });
      toast.success(
        translateMode
          ? `已译为${subTranslateModeLabel(translateMode)}并开始下载`
          : '字幕下载已开始',
        filename,
      );
    } catch (err) {
      toast.error('下载到本地失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyKey('');
    }
  };

  const handleApply = async (
    cand: SubtitleSearchResult,
    translateMode: SubtitleTranslateMode = '',
    opts?: { closePreview?: boolean },
  ) => {
    const key = `apply:${cand.Provider}:${cand.ID || cand.Filename}:${translateMode}`;
    setBusyKey(key);
    try {
      const saved = await api.downloadMediaSubtitle(item.id, {
        result: cand,
        ...(selectedPart > 0 ? { part: selectedPart } : {}),
        overwrite_policy: 'replace',
        ...(translateMode ? { translate_mode: translateMode } : {}),
        sync_strm: syncStrm,
      });
      const notes = [
        saved.file_name,
        saved.translated ? '已翻译' : '',
        saved.strm_synced ? '已同步 STRM' : '',
      ]
        .filter(Boolean)
        .join(' · ');
      const title =
        saved.translated && saved.strm_synced
          ? '字幕已翻译应用并同步 STRM'
          : saved.translated
            ? '字幕已翻译并应用到媒体目录'
            : saved.strm_synced
              ? '字幕已应用并同步 STRM'
              : '字幕已下载并应用到媒体目录';
      toast.success(title, notes || undefined);
      if (opts?.closePreview) {
        setPreviewTarget(null);
      }
      await loadSubs();
      onDetailRefresh();
    } catch (err) {
      toast.error('下载字幕失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyKey('');
    }
  };

  const translatorEnabled = Boolean(providersInfo?.translator_enabled);
  const availableProviders = providersInfo?.providers ?? [];

  return (
    <div className="u-grid u-gap-4" data-testid="media-subtitles-tab">
      <div className="u-grid u-gap-2">
        <InlineRow justify="between">
          <strong className="t-item">已关联本地字幕 ({subs.length})</strong>
          <Button size="sm" onClick={() => void loadSubs()} disabled={loading}>
            <RefreshCw size={13} aria-hidden="true" />
            刷新
          </Button>
        </InlineRow>

        {loading ? (
          <Skeleton size="row" />
        ) : subs.length === 0 ? (
          <div className="t-meta">当前目录暂未检测到本地字幕文件</div>
        ) : (
          <TableWrap>
            <table className="tbl">
              <thead>
                <tr>
                  <th>文件名</th>
                  <th>语言</th>
                  <th>格式</th>
                  <th>体积</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {subs.map((s) => (
                  <tr key={s.id}>
                    <td className="mono t-item" title={s.file_path}>
                      {s.file_name}
                    </td>
                    <td>{s.lang || '—'}</td>
                    <td className="mono">{s.format || '—'}</td>
                    <td className="tnum">{s.size ? formatBytes(s.size) : '—'}</td>
                    <td>
                      <Button
                        size="sm"
                        onClick={() => setEditingSub(s)}
                        data-testid={`media-edit-sub-${s.id}`}
                      >
                        <Subtitles size={13} aria-hidden="true" />
                        预览 / 编辑
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </TableWrap>
        )}
      </div>

      {/* 在线字幕检索与下载 */}
      <div className="media-surface-box">
        <InlineRow justify="between" wrap gap="2">
          <strong className="t-item">在线字幕检索与下载</strong>
          <InlineRow gap="2" wrap>
            {providersInfo ? (
              <Badge variant={translatorEnabled ? 'brand' : 'neutral'}>
                {translatorEnabled
                  ? `机翻就绪 · ${providersInfo.translator_provider || 'AI'}`
                  : '机翻未启用'}
              </Badge>
            ) : null}
            <label className="media-check-label">
              <input
                type="checkbox"
                checked={syncStrm}
                onChange={(e) => setSyncStrm(e.target.checked)}
              />
              同步更新 STRM
            </label>
          </InlineRow>
        </InlineRow>

        {providersInfo && !providersInfo.online_enabled ? (
          <Callout tone="warn" title="在线字幕搜索尚未启用">
            请先在「刮削中心 → 输出与水印」的字幕配置中启用在线字幕搜索。
          </Callout>
        ) : null}

        {availableProviders.length > 0 ? (
          <div className="u-grid u-gap-1">
            <span className="t-label">字幕源筛选</span>
            <div className="sub-chip-list">
              <Chip
                active={selectedProviders.length === 0}
                onClick={() => setSelectedProviders([])}
              >
                全部启用源
              </Chip>
              {availableProviders.map((p) => {
                const active = selectedProviders.includes(p.id);
                const ready = p.enabled && (!p.requires_key || p.configured);
                const dotClass = ready ? 'is-ready' : p.enabled ? 'is-warn' : 'is-off';
                return (
                  <Chip
                    key={p.id}
                    active={active}
                    className={!p.enabled ? 'is-dimmed' : undefined}
                    title={
                      ready
                        ? `${p.name}（已就绪）`
                        : p.enabled
                          ? `${p.name}（需配置凭据）`
                          : `${p.name}（未启用）`
                    }
                    onClick={() => toggleProviderFilter(p.id)}
                  >
                    <span className={`sub-provider-dot ${dotClass}`} aria-hidden="true" />
                    {p.name}
                  </Chip>
                );
              })}
            </div>
          </div>
        ) : null}

        <div className="media-field-grid">
          <div className="media-field-row">
            <label className="t-label" htmlFor="sub-search-num">
              番号
            </label>
            <input
              id="sub-search-num"
              className="input is-sm mono"
              value={searchNum}
              onChange={(e) => setSearchNum(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && !searching) {
                  e.preventDefault();
                  void handleSearch();
                }
              }}
            />
          </div>
          <div className="media-field-row">
            <label className="t-label" htmlFor="sub-search-langs">
              目标语言
            </label>
            <input
              id="sub-search-langs"
              className="input is-sm mono"
              value={searchLangs}
              onChange={(e) => setSearchLangs(e.target.value)}
              placeholder="zh-Hans,zh-Hant,zh,ja"
            />
          </div>
          {multiPartVideos.length > 0 ? (
            <div className="media-field-row is-span-2">
              <label className="t-label" htmlFor="sub-search-part">
                目标视频分段（CD1 / CD2…）
              </label>
              <select
                id="sub-search-part"
                className="input is-sm"
                value={selectedPart}
                onChange={(e) => setSelectedPart(Number(e.target.value))}
              >
                <option value={0}>主视频 / 自动匹配</option>
                {multiPartVideos.map((v) => (
                  <option key={v.part} value={v.part}>
                    CD{v.part} · {v.fileName}
                  </option>
                ))}
              </select>
            </div>
          ) : null}
          <div className="media-field-row is-span-2">
            <label className="t-label" htmlFor="sub-search-title">
              标题关键词
            </label>
            <InlineRow gap="2">
              <input
                id="sub-search-title"
                className="input is-sm u-flex-1"
                value={searchTitle}
                onChange={(e) => setSearchTitle(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && !searching) {
                    e.preventDefault();
                    void handleSearch();
                  }
                }}
              />
              <Button
                size="sm"
                variant="primary"
                loading={searching}
                onClick={() => void handleSearch()}
                data-testid="media-sub-search-btn"
              >
                <Search size={13} aria-hidden="true" />
                搜索字幕
              </Button>
            </InlineRow>
          </div>
        </div>

        {warnings.length > 0 ? (
          <Callout tone="warn" title="检索提示">
            {warnings.join('；')}
          </Callout>
        ) : null}

        {results.length > 0 ? (
          <TableWrap>
            <table className="tbl">
              <thead>
                <tr>
                  <th>来源</th>
                  <th>名称 / 文件名</th>
                  <th>语言 / 格式</th>
                  <th>评分 / 下载</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {results.map((r, idx) => {
                  const baseKey = `${r.Provider}:${r.ID || r.Filename}`;
                  const rowKey = `${baseKey}:${idx}`;
                  const pInfo = providerMap.get(r.Provider.toLowerCase());
                  const langMeta = formatSubLangBadge(r.Lang);
                  const fmt = inferSubFormat(r);
                  const isZh = isChineseSubLang(r.Lang);
                  const anyBusy = busyKey !== '';
                  const isDownloadingLocal = busyKey === `local:${baseKey}:`;
                  const isApplyingRaw = busyKey === `apply:${baseKey}:`;
                  const isApplyingZh = busyKey === `apply:${baseKey}:zh-Hans`;
                  const isApplyingBi = busyKey === `apply:${baseKey}:bilingual`;

                  return (
                    <tr key={rowKey}>
                      <td>
                        <Badge variant={subProviderCategoryVariant(pInfo?.category)}>
                          {pInfo?.name || fallbackSubProviderName(r.Provider)}
                        </Badge>
                      </td>
                      <td>
                        <div className="t-item mono u-break-all">
                          {r.Filename || r.Title}
                        </div>
                        {r.Title && r.Filename && r.Title !== r.Filename ? (
                          <div className="t-meta">{r.Title}</div>
                        ) : null}
                      </td>
                      <td>
                        <InlineRow gap="1" wrap>
                          <Badge variant={langMeta.variant}>{langMeta.label}</Badge>
                          {r.IsTranslated ? (
                            <span
                              title={
                                r.SourceLang
                                  ? `站点机翻（源语言：${r.SourceLang}）`
                                  : '站点机翻字幕'
                              }
                            >
                              <Badge variant="warn">站点机翻</Badge>
                            </span>
                          ) : null}
                          {fmt ? <span className="badge mono">{fmt}</span> : null}
                        </InlineRow>
                      </td>
                      <td className="tnum u-nowrap">
                        {r.Score ? r.Score.toFixed(1) : '—'} / {r.Downloads || 0}
                      </td>
                      <td>
                        <InlineRow gap="1" wrap>
                          <Button
                            size="xs"
                            variant="ghost"
                            disabled={anyBusy}
                            title="在线预览前 80 行字幕"
                            onClick={() => void openOnlinePreview(r)}
                          >
                            <Eye size={13} aria-hidden="true" />
                            预览
                          </Button>
                          <Button
                            size="xs"
                            variant="secondary"
                            loading={isDownloadingLocal}
                            disabled={anyBusy && !isDownloadingLocal}
                            title="下载字幕文件到本地浏览器"
                            onClick={() => void handleDownloadLocal(r)}
                          >
                            <Download size={13} aria-hidden="true" />
                            下载
                          </Button>
                          <Button
                            size="xs"
                            variant="primary"
                            loading={isApplyingRaw}
                            disabled={anyBusy && !isApplyingRaw}
                            title="直接下载并应用到当前作品目录"
                            onClick={() => void handleApply(r)}
                          >
                            应用
                          </Button>
                          {translatorEnabled && !isZh ? (
                            <>
                              <Button
                                size="xs"
                                variant="secondary"
                                loading={isApplyingZh}
                                disabled={anyBusy && !isApplyingZh}
                                title="使用翻译器转为简体中文并应用到作品"
                                onClick={() => void handleApply(r, 'zh-Hans')}
                              >
                                <Languages size={13} aria-hidden="true" />
                                译简中应用
                              </Button>
                              <Button
                                size="xs"
                                variant="secondary"
                                loading={isApplyingBi}
                                disabled={anyBusy && !isApplyingBi}
                                title="使用翻译器转为中外双语并应用到作品"
                                onClick={() => void handleApply(r, 'bilingual')}
                              >
                                译双语应用
                              </Button>
                            </>
                          ) : null}
                        </InlineRow>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </TableWrap>
        ) : null}
      </div>

      {/* 在线字幕轻量预览 Modal */}
      <Modal
        open={previewTarget !== null}
        title={`字幕预览 · ${previewTarget?.Filename || previewTarget?.Title || ''}`}
        className="sub-preview-modal"
        close={() => setPreviewTarget(null)}
        heading={
          <InlineRow gap="2" className="u-min-w-0">
            <FileText size={17} className="u-accent" aria-hidden="true" />
            <h2 className="trunc">
              {previewTarget?.Filename || previewTarget?.Title || '在线字幕预览'}
            </h2>
          </InlineRow>
        }
        footer={
          <div className="sub-preview-footer">
            <InlineRow gap="2" wrap>
              {translatorEnabled ? (
                <select
                  className="input is-sm"
                  aria-label="应用或下载时翻译模式"
                  value={previewTranslateMode}
                  onChange={(e) =>
                    setPreviewTranslateMode(e.target.value as SubtitleTranslateMode)
                  }
                >
                  <option value="">原样保存（不翻译）</option>
                  <option value="zh-Hans">译为简体中文</option>
                  <option value="zh-Hant">译为繁体中文</option>
                  <option value="bilingual">译为双语对照</option>
                </select>
              ) : null}
            </InlineRow>
            <InlineRow gap="2" wrap>
              <Button variant="secondary" onClick={() => setPreviewTarget(null)}>
                关闭
              </Button>
              {previewTarget ? (
                <Button
                  variant="secondary"
                  loading={busyKey.startsWith(
                    `local:${previewTarget.Provider}:${previewTarget.ID || previewTarget.Filename}:`,
                  )}
                  disabled={busyKey !== ''}
                  onClick={() =>
                    void handleDownloadLocal(previewTarget, previewTranslateMode)
                  }
                >
                  <Download size={14} aria-hidden="true" />
                  {previewTranslateMode
                    ? `译为${subTranslateModeLabel(previewTranslateMode)}下载`
                    : '下载到本地'}
                </Button>
              ) : null}
              {previewTarget ? (
                <Button
                  variant="primary"
                  loading={busyKey.startsWith(
                    `apply:${previewTarget.Provider}:${previewTarget.ID || previewTarget.Filename}:`,
                  )}
                  disabled={busyKey !== ''}
                  onClick={() =>
                    void handleApply(previewTarget, previewTranslateMode, {
                      closePreview: true,
                    })
                  }
                >
                  <Subtitles size={14} aria-hidden="true" />
                  {previewTranslateMode
                    ? `译为${subTranslateModeLabel(previewTranslateMode)}应用到作品`
                    : '直接应用到作品'}
                </Button>
              ) : null}
            </InlineRow>
          </div>
        }
      >
        {previewLoading ? (
          <Stack gap="2">
            <Skeleton size="row" />
            <Skeleton size="tall" />
          </Stack>
        ) : previewError ? (
          <Callout
            tone="danger"
            title="无法加载字幕预览"
            actions={
              previewTarget ? (
                <Button size="sm" onClick={() => void openOnlinePreview(previewTarget)}>
                  重试
                </Button>
              ) : undefined
            }
          >
            {previewError}
          </Callout>
        ) : previewData ? (
          <Stack gap="3">
            <div className="sub-preview-meta">
              {previewTarget ? (
                <Badge
                  variant={subProviderCategoryVariant(
                    providerMap.get(previewTarget.Provider.toLowerCase())?.category,
                  )}
                >
                  {providerMap.get(previewTarget.Provider.toLowerCase())?.name ||
                    fallbackSubProviderName(previewTarget.Provider)}
                </Badge>
              ) : null}
              {previewTarget ? (
                <Badge variant={formatSubLangBadge(previewTarget.Lang).variant}>
                  {formatSubLangBadge(previewTarget.Lang).label}
                </Badge>
              ) : null}
              {previewTarget?.IsTranslated ? (
                <Badge variant="warn">站点机翻</Badge>
              ) : null}
              <span className="badge mono">
                编码 {previewData.encoding || 'UTF-8'}
              </span>
              <span className="badge mono">
                格式 {(previewData.format || 'SRT').toUpperCase()}
              </span>
              <span className="badge tnum">{previewData.cues} 条时间轴</span>
              <span className="badge tnum">
                共 {previewData.total_lines} 行
                {previewData.truncated
                  ? `（预览前 ${previewData.lines.length} 行）`
                  : ''}
              </span>
              {previewData.size > 0 ? (
                <span className="badge tnum">{formatBytes(previewData.size)}</span>
              ) : null}
            </div>

            <div className="sub-preview-code" data-testid="media-sub-preview-lines">
              {(previewData.lines ?? []).length === 0 ? (
                <div className="u-p-4 t-meta u-center-text">字幕内容为空</div>
              ) : (
                previewData.lines.map((line, index) => (
                  <div
                    key={index}
                    className={`sub-preview-line${
                      isSubtitleTimingLine(line) ? ' is-timing' : ''
                    }`}
                  >
                    <span className="sub-preview-lineno">{index + 1}</span>
                    <span className="sub-preview-text">{line || ' '}</span>
                  </div>
                ))
              )}
            </div>
          </Stack>
        ) : null}
      </Modal>

      <SubtitleEditorModal
        open={editingSub !== null}
        itemId={item.id}
        subtitle={editingSub}
        onClose={() => setEditingSub(null)}
        onSaved={() => void loadSubs()}
      />
    </div>
  );
}

/* ==================== 重刮 / 整理 / 画质探测 / 文件列表标签页 ==================== */

const ORGANIZE_MODE_OPTIONS = [
  ['move', '移动 (move)'],
  ['copy', '复制 (copy)'],
  ['hardlink', '硬链接 (hardlink)'],
  ['symlink', '软链接 (symlink)'],
  ['inplace', '原地重命名 (inplace)'],
  ['reorganize', '重新整理 (reorganize)'],
] as const;

export function ActionsTabPanel({
  detail,
  onDetailUpdated,
  onItemDeleted,
  onConfirmDeleteOpenChange,
}: {
  detail: MediaDetail;
  onDetailUpdated: (
    detail: MediaDetail,
    opts?: { preserveDirtyMeta?: boolean },
  ) => void;
  onItemDeleted: (id: number) => void;
  onConfirmDeleteOpenChange?: (open: boolean) => void;
}) {
  const toast = useToast();
  const item = detail.item;

  const [providers, setProviders] = useState<ScraperProviderItem[]>([]);
  const [rescrapeNum, setRescrapeNum] = useState(item.number || item.original_number || '');
  const [rescrapeUrl, setRescrapeUrl] = useState('');
  const [selectedProviders, setSelectedProviders] = useState<string[]>([]);
  const [forceProviders, setForceProviders] = useState(false);
  const [overwritePolicy, setOverwritePolicy] = useState<'fill_missing' | 'overwrite'>('fill_missing');
  const [downloadArt, setDownloadArt] = useState(true);
  const [writeNfo, setWriteNfo] = useState(true);
  const [noCache, setNoCache] = useState(false);
  const [rescraping, setRescraping] = useState(false);
  const [rescrapeOut, setRescrapeOut] = useState<MediaRescrapeResult | null>(null);

  const [orgMode, setOrgMode] = useState<string>('reorganize');
  const [orgRootDir, setOrgRootDir] = useState('');
  const [orgDirTpl, setOrgDirTpl] = useState('');
  const [orgFileTpl, setOrgFileTpl] = useState('');
  const [reorganizing, setReorganizing] = useState(false);
  const [reorgResult, setReorgResult] = useState<MediaReorganizeResultWithRoot | null>(null);
  const [roots, setRoots] = useState<MediaRoot[]>([]);

  const [probing, setProbing] = useState(false);
  const [probeResult, setProbeResult] = useState<MediaProbeResult | null>(null);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [confirmPurge, setConfirmPurge] = useState(false);
  const [purging, setPurging] = useState(false);
  const [purgeDeleteLocalStrm, setPurgeDeleteLocalStrm] = useState(true);
  const [purgeNotifyEmby, setPurgeNotifyEmby] = useState(true);

  useEffect(() => {
    onConfirmDeleteOpenChange?.(confirmDelete || confirmPurge);
  }, [confirmDelete, confirmPurge, onConfirmDeleteOpenChange]);

  useEffect(() => {
    return () => {
      onConfirmDeleteOpenChange?.(false);
    };
  }, [onConfirmDeleteOpenChange]);

  useEffect(() => {
    setRescrapeNum(item.number || item.original_number || '');
    setRescrapeUrl('');
    setRescrapeOut(null);
    setReorgResult(null);
    setProbeResult(null);
    setConfirmDelete(false);
    setConfirmPurge(false);
  }, [item.id, item.number, item.original_number]);

  useEffect(() => {
    let cancelled = false;
    void api
      .listScraperProviders()
      .then((res) => {
        if (!cancelled) setProviders(res.providers ?? []);
      })
      .catch(() => {});
    void api
      .listMediaRoots()
      .then((res) => {
        if (!cancelled) setRoots(res.items ?? []);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, []);

  const toggleProvider = (id: string) => {
    setSelectedProviders((prev) =>
      prev.includes(id) ? prev.filter((p) => p !== id) : [...prev, id],
    );
  };

  const runRescrape = async (override?: { provider?: string; candidate_id?: string }) => {
    setRescraping(true);
    try {
      const res = await api.rescrapeMediaItem(item.id, {
        number: rescrapeNum.trim() || undefined,
        url: rescrapeUrl.trim() || undefined,
        provider: override?.provider,
        candidate_id: override?.candidate_id,
        providers: selectedProviders.length > 0 ? selectedProviders : undefined,
        force_providers: forceProviders,
        overwrite_policy: overwritePolicy,
        download_artwork: downloadArt,
        write_nfo: writeNfo,
        no_cache: noCache,
      });
      setRescrapeOut(res);
      if (res.item) onDetailUpdated(res.item);
      if (res.conflict) {
        toast.warning('存在多候选冲突', res.reason || '请在下方手动选择匹配条目');
      } else {
        toast.success('原地重刮完成');
      }
    } catch (err) {
      toast.error('原地重刮失败', err instanceof Error ? err.message : undefined);
    } finally {
      setRescraping(false);
    }
  };

  const runReorganize = async (dryRun: boolean) => {
    setReorganizing(true);
    try {
      const res = await api.reorganizeMediaItem(item.id, {
        mode: orgMode,
        target_root_dir: orgRootDir.trim() || undefined,
        dir_template: orgDirTpl.trim() || undefined,
        file_template: orgFileTpl.trim() || undefined,
        dry_run: dryRun,
      });
      setReorgResult(res);
      toast.success(dryRun ? '已生成整理预览' : '文件重新整理完成');
      if (!dryRun) {
        const fresh = await api.getMediaItem(item.id);
        onDetailUpdated(fresh, { preserveDirtyMeta: true });
        if (res.new_root_id && res.new_root_id !== item.root_id) {
          setOrgRootDir('');
        }
      }
    } catch (err) {
      toast.error('整理失败', err instanceof Error ? err.message : undefined);
    } finally {
      setReorganizing(false);
    }
  };

  const runProbe = async () => {
    setProbing(true);
    try {
      const res = await api.probeMediaItem(item.id);
      setProbeResult(res);
      if (res.probed) {
        toast.success(`画质探测完成：${res.quality_tier || '未知'} (LTX: ${res.ltx_quality_tier})`);
        const fresh = await api.getMediaItem(item.id);
        onDetailUpdated(fresh, { preserveDirtyMeta: true });
      } else {
        toast.warning('画质探测未获取有效流信息', res.error);
      }
    } catch (err) {
      toast.error('画质探测失败', err instanceof Error ? err.message : undefined);
    } finally {
      setProbing(false);
    }
  };

  const handleDeleteIndex = async () => {
    setDeleting(true);
    try {
      await api.deleteMediaItem(item.id);
      toast.success('已从媒体库索引移除');
      setConfirmDelete(false);
      onItemDeleted(item.id);
    } catch (err) {
      toast.error('移除索引失败', err instanceof Error ? err.message : undefined);
    } finally {
      setDeleting(false);
    }
  };

  const handleOpenPurge = () => {
    setPurgeDeleteLocalStrm(true);
    setPurgeNotifyEmby(true);
    setConfirmPurge(true);
  };

  const handlePurgeItem = async () => {
    setPurging(true);
    try {
      const res = await api.purgeMediaItem(item.id, {
        confirm: true,
        delete_local_strm: purgeDeleteLocalStrm,
        notify_emby: purgeNotifyEmby,
      });
      const summary = `已彻底删除：清理云盘 ${res.cloud_deleted_files} 个文件、本地 ${res.local_deleted_files} 个文件`;
      const warnText =
        res.warnings && res.warnings.length > 0
          ? res.warnings.join('；')
          : undefined;
      if (warnText) {
        toast.warning(summary, warnText);
      } else {
        toast.success(summary);
      }
      setConfirmPurge(false);
      onItemDeleted(item.id);
    } catch (err) {
      toast.error('彻底删除失败', err instanceof Error ? err.message : undefined);
    } finally {
      setPurging(false);
    }
  };

  const videoFileCount = detail.files.filter((f) => f.kind === 'video').length;
  const itemDisplayName = [item.number, item.translated_title || item.title]
    .filter(Boolean)
    .join(' · ') || `#${item.id}`;

  return (
    <div className="u-grid u-gap-4" data-testid="media-actions-tab">
      {/* 原地重刮 */}
      <div className="media-surface-box">
        <div className="u-flex u-between u-items-center u-wrap u-gap-2">
          <strong className="t-item">原地重刮 (Rescrape · 尊重已锁定字段)</strong>
          <Button
            size="sm"
            variant="primary"
            loading={rescraping}
            onClick={() => void runRescrape()}
            data-testid="media-rescrape-submit"
          >
            <RefreshCw size={13} aria-hidden="true" />
            执行原地重刮
          </Button>
        </div>

        <div className="media-field-grid">
          <div className="media-field-row">
            <label className="t-label" htmlFor="rescrape-num">
              自定义番号
            </label>
            <input
              id="rescrape-num"
              className="input is-sm mono"
              value={rescrapeNum}
              onChange={(e) => setRescrapeNum(e.target.value)}
            />
          </div>
          <div className="media-field-row">
            <label className="t-label" htmlFor="rescrape-policy">
              资产覆盖策略
            </label>
            <select
              id="rescrape-policy"
              className="input is-sm"
              value={overwritePolicy}
              onChange={(e) => setOverwritePolicy(e.target.value as 'fill_missing' | 'overwrite')}
            >
              <option value="fill_missing">仅补齐缺失资产 (fill_missing)</option>
              <option value="overwrite">覆盖已有资产 (overwrite)</option>
            </select>
          </div>
          <div className="media-field-row is-span-2">
            <label className="t-label" htmlFor="rescrape-url">
              指定详情页链接直刮（可选，填则优先按 URL 抓取）
            </label>
            <input
              id="rescrape-url"
              type="url"
              className="input is-sm mono"
              placeholder="https://..."
              value={rescrapeUrl}
              onChange={(e) => setRescrapeUrl(e.target.value)}
            />
          </div>
        </div>

        {providers.length > 0 ? (
          <div className="u-grid u-gap-1">
            <span className="t-label">限定刮削源（不选则使用全局配置）</span>
            <div className="media-check-grid">
              {providers.map((p) => (
                <label className="media-check-label" key={p.id}>
                  <input
                    type="checkbox"
                    checked={selectedProviders.includes(p.id)}
                    onChange={() => toggleProvider(p.id)}
                  />
                  <span className="mono">{p.id}</span>
                  {!p.enabled ? <span className="t-meta">(未启用)</span> : null}
                </label>
              ))}
            </div>
          </div>
        ) : null}

        <div className="media-check-grid">
          <label className="media-check-label">
            <input
              type="checkbox"
              checked={downloadArt}
              onChange={(e) => setDownloadArt(e.target.checked)}
            />
            下载并更新图片
          </label>
          <label className="media-check-label">
            <input
              type="checkbox"
              checked={writeNfo}
              onChange={(e) => setWriteNfo(e.target.checked)}
            />
            生成/更新 movie.nfo
          </label>
          <label className="media-check-label">
            <input
              type="checkbox"
              checked={forceProviders}
              onChange={(e) => setForceProviders(e.target.checked)}
            />
            强制包含未启用源
          </label>
          <label className="media-check-label">
            <input
              type="checkbox"
              checked={noCache}
              onChange={(e) => setNoCache(e.target.checked)}
            />
            跳过缓存 (no_cache)
          </label>
        </div>

        {rescrapeOut?.conflict && rescrapeOut.candidates && rescrapeOut.candidates.length > 0 ? (
          <div className="u-grid u-gap-2">
            <Callout tone="warn" icon={<AlertTriangle size={15} />} title="检测到多个候选结果">
              {rescrapeOut.reason || '请选择最匹配的候选条目前继续：'}
            </Callout>
            <div className="u-grid u-gap-2">
              {rescrapeOut.candidates.map((c) => (
                <div
                  key={`${c.provider}:${c.id}`}
                  className="u-flex u-between u-items-center u-gap-2"
                  style={{
                    padding: '0.5rem 0.75rem',
                    borderRadius: 'var(--r-ctl)',
                    border: '1px solid var(--line)',
                    background: 'var(--content-bg)',
                  }}
                >
                  <div className="u-min-w-0">
                    <div className="t-item trunc">
                      [{c.provider}] {c.number} · {c.title}
                    </div>
                    <div className="t-meta">
                      {c.release_date || '—'} · {(c.actors ?? []).join('、') || '未知演员'}
                    </div>
                  </div>
                  <Button
                    size="sm"
                    variant="primary"
                    loading={rescraping}
                    onClick={() => void runRescrape({ provider: c.provider, candidate_id: c.id })}
                  >
                    使用此候选
                  </Button>
                </div>
              ))}
            </div>
          </div>
        ) : rescrapeOut ? (
          <div className="u-grid u-gap-1">
            {rescrapeOut.delivered && rescrapeOut.delivered.length > 0 ? (
              <Cluster gap="1">
                <span className="t-meta">已投递：</span>
                {rescrapeOut.delivered.map((d) => (
                  <span key={d} className="badge b-ok mono">
                    {d}
                  </span>
                ))}
              </Cluster>
            ) : null}
            {rescrapeOut.warnings && rescrapeOut.warnings.length > 0 ? (
              <div className="t-meta">告警：{rescrapeOut.warnings.join('；')}</div>
            ) : null}
          </div>
        ) : null}
      </div>

      {/* 重新整理 */}
      <div className="media-surface-box">
        <div className="u-flex u-between u-items-center u-wrap u-gap-2">
          <strong className="t-item">重新整理文件与目录 (Reorganize)</strong>
          <InlineRow gap="2">
            <Button
              size="sm"
              loading={reorganizing}
              onClick={() => void runReorganize(true)}
            >
              预览计划 (Dry-Run)
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={reorganizing}
              onClick={() => void runReorganize(false)}
              data-testid="media-reorganize-submit"
            >
              <FolderSync size={13} aria-hidden="true" />
              执行整理
            </Button>
          </InlineRow>
        </div>

        <div className="media-field-grid">
          <div className="media-field-row">
            <label className="t-label" htmlFor="reorg-mode">
              整理模式
            </label>
            <select
              id="reorg-mode"
              className="input is-sm"
              value={orgMode}
              onChange={(e) => setOrgMode(e.target.value)}
            >
              {ORGANIZE_MODE_OPTIONS.map(([val, lbl]) => (
                <option key={val} value={val}>
                  {lbl}
                </option>
              ))}
            </select>
          </div>
          <div className="media-field-row">
            <label className="t-label" htmlFor="reorg-root">
              目标根目录（留空则沿用当前 Root）
            </label>
            <input
              id="reorg-root"
              list="reorg-roots-list"
              className="input is-sm mono"
              placeholder={item.target_dir}
              value={orgRootDir}
              onChange={(e) => setOrgRootDir(e.target.value)}
            />
            {roots.length > 0 ? (
              <datalist id="reorg-roots-list">
                {roots.map((r) => (
                  <option key={r.id} value={r.root_path}>
                    {r.name} (#{r.id})
                  </option>
                ))}
              </datalist>
            ) : null}
          </div>
          <div className="media-field-row">
            <label className="t-label" htmlFor="reorg-dir-tpl">
              目录模板覆盖（可选）
            </label>
            <input
              id="reorg-dir-tpl"
              className="input is-sm mono"
              placeholder="{actor}/{number} {title}"
              value={orgDirTpl}
              onChange={(e) => setOrgDirTpl(e.target.value)}
            />
          </div>
          <div className="media-field-row">
            <label className="t-label" htmlFor="reorg-file-tpl">
              文件模板覆盖（可选）
            </label>
            <input
              id="reorg-file-tpl"
              className="input is-sm mono"
              placeholder="{number}{suffix}"
              value={orgFileTpl}
              onChange={(e) => setOrgFileTpl(e.target.value)}
            />
          </div>
        </div>

        {reorgResult ? (
          <div className="media-trace-detail">
            <div>
              {reorgResult.dry_run ? '【预览】' : '【已执行】'}模式：{reorgResult.mode}
            </div>
            <div className="mono u-break-all">原目录：{reorgResult.old_dir}</div>
            <div className="mono u-break-all">
              新目录：{reorgResult.new_dir}
              {reorgResult.new_root_id ? ` (Root #${reorgResult.new_root_id})` : ''}
            </div>
            {reorgResult.operations && reorgResult.operations.length > 0 ? (
              <div className="u-grid u-gap-1">
                {reorgResult.operations.map((op, i) => (
                  <div key={i} className="mono">
                    • {op}
                  </div>
                ))}
              </div>
            ) : null}
            {reorgResult.warnings && reorgResult.warnings.length > 0 ? (
              <div className="t-meta">提示：{reorgResult.warnings.join('；')}</div>
            ) : null}
          </div>
        ) : null}
      </div>

      {/* 画质探测 */}
      <div className="media-surface-box">
        <div className="u-flex u-between u-items-center u-wrap u-gap-2">
          <strong className="t-item">FFprobe 媒体流画质探测 (LTX 分级)</strong>
          <Button
            size="sm"
            loading={probing}
            onClick={() => void runProbe()}
            data-testid="media-probe-btn"
          >
            <FileCode2 size={13} aria-hidden="true" />
            立即探测
          </Button>
        </div>
        {probeResult ? (
          <div className="media-trace-detail">
            <InlineRow gap="2" wrap>
              <span className="badge b-accent">画质 {probeResult.quality_tier || '—'}</span>
              <span className="badge b-ok">LTX {probeResult.ltx_quality_tier}</span>
              {probeResult.resolution ? <span className="badge mono">{probeResult.resolution}</span> : null}
              {probeResult.codec ? <span className="badge mono">{probeResult.codec}</span> : null}
            </InlineRow>
            {probeResult.evidence && probeResult.evidence.length > 0 ? (
              <div className="mono">证据：{probeResult.evidence.join(' | ')}</div>
            ) : null}
            {probeResult.error ? <div className="t-meta">错误：{probeResult.error}</div> : null}
          </div>
        ) : null}
      </div>

      {/* 版本与文件清单 */}
      {detail.versions.length > 0 ? (
        <div className="u-grid u-gap-2">
          <span className="t-label">版本记录 ({detail.versions.length})</span>
          <TableWrap>
            <table className="tbl">
              <thead>
                <tr>
                  <th>标签</th>
                  <th>画质 / 分辨率</th>
                  <th>编码</th>
                  <th>大小</th>
                </tr>
              </thead>
              <tbody>
                {detail.versions.map((v) => (
                  <tr key={v.id}>
                    <td>
                      <InlineRow gap="1">
                        <span>{v.label || v.version_key}</span>
                        {v.is_primary ? <Badge variant="brand">主版本</Badge> : null}
                      </InlineRow>
                    </td>
                    <td className="mono">
                      {[v.quality_tier, v.resolution].filter(Boolean).join(' · ') || '—'}
                    </td>
                    <td className="mono">{v.codec || '—'}</td>
                    <td className="tnum">{v.total_size ? formatBytes(v.total_size) : '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </TableWrap>
        </div>
      ) : null}

      {detail.files.length > 0 ? (
        <div className="u-grid u-gap-2">
          <span className="t-label">索引文件 ({detail.files.length})</span>
          <TableWrap>
            <table className="tbl">
              <thead>
                <tr>
                  <th>类型</th>
                  <th>文件名</th>
                  <th>大小</th>
                  <th>语言 / 分卷</th>
                </tr>
              </thead>
              <tbody>
                {detail.files.map((f) => (
                  <tr key={f.id}>
                    <td>
                      <span className="badge mono">{f.kind}</span>
                    </td>
                    <td className="mono trunc" style={{ maxWidth: '18rem' }} title={f.file_path}>
                      {f.file_name}
                    </td>
                    <td className="tnum">{f.size ? formatBytes(f.size) : '—'}</td>
                    <td className="t-meta">
                      {[f.lang, f.part > 0 ? `Part ${f.part}` : ''].filter(Boolean).join(' · ') || '—'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </TableWrap>
        </div>
      ) : null}

      {/* 安全移除索引 / 一键彻底删除 */}
      <InlineRow justify="between" wrap gap="2" className="u-pt-3">
        <span className="t-meta mono u-break-all">
          目录：{item.target_dir || '—'}
          {item.root_id > 0 ? (
            <>
              {' · '}
              {(() => {
                const curRoot = roots.find((r) => r.id === item.root_id);
                return curRoot ? `媒体库：${curRoot.name} (#${curRoot.id})` : `媒体库 #${item.root_id}`;
              })()}
            </>
          ) : null}
          {(() => {
            const safeHomepage = safeExternalHref(item.homepage);
            return safeHomepage ? (
              <>
                {' · '}
                <a href={safeHomepage} target="_blank" rel="noopener noreferrer">
                  源站主页 <ExternalLink size={11} style={{ display: 'inline' }} />
                </a>
              </>
            ) : null;
          })()}
        </span>
        <InlineRow gap="2" className="u-shrink-0">
          <Button
            size="sm"
            variant="secondary"
            onClick={() => setConfirmDelete(true)}
            data-testid="media-delete-item-btn"
          >
            <Trash2 size={13} aria-hidden="true" />
            移除索引
          </Button>
          <Button
            size="sm"
            variant="danger"
            onClick={handleOpenPurge}
            data-testid="media-purge-item-btn"
          >
            <Trash2 size={13} aria-hidden="true" />
            彻底删除
          </Button>
        </InlineRow>
      </InlineRow>

      <ConfirmDialog
        open={confirmDelete}
        title="仅从媒体库索引移除？"
        tone="warning"
        description={`将从媒体库索引中移除「${item.number || item.title}」，保留磁盘或云盘上的媒体文件。`}
        confirmLabel="确认移除索引"
        busy={deleting}
        onCancel={() => setConfirmDelete(false)}
        onConfirm={() => void handleDeleteIndex()}
      />

      <ConfirmDialog
        open={confirmPurge}
        title="彻底删除媒体文件？"
        tone="danger"
        description={`即将彻底删除「${itemDisplayName}」。将同时删除网盘/源存储原文件（115/CD2 移入回收站，本地存储不可恢复）与媒体库索引。`}
        detail={
          <Stack gap="2" data-testid="media-purge-dialog">
            <div className="media-trace-detail">
              <div className="mono u-break-all">目录：{item.target_dir || '—'}</div>
              <div className="tnum">
                视频文件：{videoFileCount} 个 · 总体积：
                {item.file_size ? formatBytes(item.file_size) : '—'}
              </div>
            </div>
            <label className="media-check-label">
              <input
                type="checkbox"
                checked={purgeDeleteLocalStrm}
                disabled={purging}
                data-testid="media-purge-local-strm"
                onChange={(e) => setPurgeDeleteLocalStrm(e.target.checked)}
              />
              同时删除本地 STRM、封面与 NFO 文件
            </label>
            <label className="media-check-label">
              <input
                type="checkbox"
                checked={purgeNotifyEmby}
                disabled={purging}
                data-testid="media-purge-notify-emby"
                onChange={(e) => setPurgeNotifyEmby(e.target.checked)}
              />
              通知 Emby 刷新移除该条目
            </label>
          </Stack>
        }
        confirmLabel="确认彻底删除"
        busyLabel="正在彻底删除…"
        busy={purging}
        onCancel={() => {
          if (!purging) setConfirmPurge(false);
        }}
        onConfirm={() => void handlePurgeItem()}
      />
    </div>
  );
}
