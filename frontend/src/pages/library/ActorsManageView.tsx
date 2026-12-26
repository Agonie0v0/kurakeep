import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import {
  AlertTriangle,
  Check,
  Film,
  GitMerge,
  Image as ImageIcon,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  Trash2,
  Upload,
  Users,
  X,
} from 'lucide-react';
import { OpticVeil } from '../../components/OpticVeil';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  Callout,
  Cluster,
  ConfirmDialog,
  EmptyState,
  InlineRow,
  Modal,
  ProgressBar,
  SearchInput,
  Skeleton,
  artIndexFor,
} from '../../components/ui';
import { api, buildActorAvatarUrl } from '../../lib/api';
import type {
  ActorAvatarProvider,
  ActorAvatarScrapeStatus,
  ActorConflict,
  ActorDetail,
  ActorView,
  EmbySyncStatus,
  MergePreview,
} from '../../types/api';

const AVATAR_SCRAPE_PROVIDERS: ReadonlyArray<{
  id: ActorAvatarProvider;
  label: string;
}> = [
  { id: 'gfriends', label: 'Gfriends（推荐·女优图库）' },
  { id: 'javbus', label: 'JAVBUS（仅女优）' },
  { id: 'avbase', label: 'AVBASE（可选·部分网络可能 403）' },
];

type ActorAvatarFilter =
  | ''
  | 'missing_avatar'
  | 'has_avatar'
  | 'male_candidate'
  | 'zero_media';

function EditorAvatarPreview({
  actorId,
  name,
  avatarUrl,
  savedAvatarUrl,
  avatarCache,
  bust,
}: {
  actorId: number;
  name: string;
  avatarUrl: string;
  savedAvatarUrl: string;
  avatarCache: string;
  bust: number;
}) {
  const trimmedUrl = avatarUrl.trim();
  const useDirectPreview = Boolean(trimmedUrl && trimmedUrl !== savedAvatarUrl.trim());
  const [step, setStep] = useState<'local' | 'remote' | 'none'>(
    useDirectPreview ? 'remote' : 'local',
  );
  const [loaded, setLoaded] = useState(false);

  useEffect(() => {
    setStep(useDirectPreview ? 'remote' : 'local');
    setLoaded(false);
  }, [actorId, trimmedUrl, savedAvatarUrl, avatarCache, bust, useDirectPreview]);

  const src =
    step === 'none'
      ? null
      : step === 'local'
        ? buildActorAvatarUrl(actorId, bust)
        : trimmedUrl || null;

  const displayName = name.trim() || '?';

  return (
    <div className={`media-actor-avatar-sm art-${artIndexFor(displayName)}`}>
      {src ? (
        <OpticVeil mini className="prism-avatar-veil">
          <img
            src={src}
            alt={displayName}
            referrerPolicy="no-referrer"
            onLoad={() => setLoaded(true)}
            onError={() => {
              setLoaded(false);
              if (step === 'local' && trimmedUrl) {
                setStep('remote');
              } else {
                setStep('none');
              }
            }}
          />
        </OpticVeil>
      ) : null}
      {!loaded ? <span aria-hidden="true">{displayName.slice(0, 1)}</span> : null}
    </div>
  );
}

function ActorAvatar({
  actor,
  bust,
}: {
  actor: ActorView;
  bust?: number;
}) {
  const [step, setStep] = useState<'local' | 'remote' | 'none'>('local');
  const [loaded, setLoaded] = useState(false);

  useEffect(() => {
    setStep('local');
    setLoaded(false);
  }, [actor.id, actor.avatar_url, actor.avatar_cache, bust]);

  const src =
    step === 'none'
      ? null
      : step === 'local'
        ? buildActorAvatarUrl(actor.id, bust)
        : actor.avatar_url || null;

  return (
    <div className={`media-actor-avatar-sm art-${artIndexFor(actor.name)}`}>
      {src ? (
        <OpticVeil mini className="prism-avatar-veil">
          <img
            src={src}
            alt={actor.name}
            loading="lazy"
            referrerPolicy="no-referrer"
            onLoad={() => setLoaded(true)}
            onError={() => {
              setLoaded(false);
              if (step === 'local' && actor.avatar_url) {
                setStep('remote');
              } else {
                setStep('none');
              }
            }}
          />
        </OpticVeil>
      ) : null}
      {!loaded ? <span aria-hidden="true">{actor.name.slice(0, 1)}</span> : null}
    </div>
  );
}

function embySyncBadge(status?: string) {
  switch (status) {
    case 'synced':
      return (
        <Badge variant="ok">
          <span title="已与 Emby 同步头像与简介">Emby 已同步</span>
        </Badge>
      );
    case 'not_found':
      return (
        <Badge variant="warn">
          <span title="Emby 中暂未查到该演员（Emby 仅会在扫入其参演影片且 NFO 包含该演员后创建人物条目）；可在 Emby 扫库后点击「推送 Emby」重试">
            Emby 未匹配
          </span>
        </Badge>
      );
    case 'failed':
      return (
        <Badge variant="danger">
          <span title="上次同步至 Emby 失败，可点击「推送 Emby」重试">同步失败</span>
        </Badge>
      );
    default:
      return (
        <Badge>
          <span title="尚未推送至 Emby，可点击卡片上的「推送 Emby」立即同步">待同步</span>
        </Badge>
      );
  }
}

export interface ActorsManageViewProps {
  onSelectActorForLibrary?: (actorName: string) => void;
  onCountTextChange?: (text: string) => void;
}

function ActorDeleteOptions({
  busy,
  removeFromMedia,
  addToBlacklist,
  onRemoveFromMediaChange,
  onAddToBlacklistChange,
}: {
  busy: boolean;
  removeFromMedia: boolean;
  addToBlacklist: boolean;
  onRemoveFromMediaChange: (checked: boolean) => void;
  onAddToBlacklistChange: (checked: boolean) => void;
}) {
  return (
    <div className="u-grid u-gap-2">
      <label className="media-check-label">
        <input
          type="checkbox"
          checked={removeFromMedia}
          disabled={busy}
          onChange={(e) => onRemoveFromMediaChange(e.target.checked)}
        />
        同时从关联影片的演员列表与 movie.nfo 中移除（避免重新同步时复活）
      </label>
      <label className="media-check-label">
        <input
          type="checkbox"
          checked={addToBlacklist}
          disabled={busy}
          onChange={(e) => onAddToBlacklistChange(e.target.checked)}
        />
        同时加入演员黑名单（以后刮削与同步永久忽略）
      </label>
    </div>
  );
}

export function ActorsManageView({
  onSelectActorForLibrary,
  onCountTextChange,
}: ActorsManageViewProps) {
  const toast = useToast();

  const [actors, setActors] = useState<ActorView[]>([]);
  const [loading, setLoading] = useState(true);
  const [queryInput, setQueryInput] = useState('');
  const [appliedQuery, setAppliedQuery] = useState('');
  const [syncStatusFilter, setSyncStatusFilter] = useState('');
  const [avatarFilter, setAvatarFilter] = useState<ActorAvatarFilter>('');
  const [avatarBust, setAvatarBust] = useState(0);

  // 同步 & 在线刮削头像 & Emby 自动回填状态
  const [syncingLib, setSyncingLib] = useState(false);
  const [avatarScrapeDrawerOpen, setAvatarScrapeDrawerOpen] = useState(false);
  const [avatarScrapeStatus, setAvatarScrapeStatus] = useState<ActorAvatarScrapeStatus | null>(
    null,
  );
  const [avatarScrapeProviders, setAvatarScrapeProviders] = useState<ActorAvatarProvider[]>([
    'gfriends',
    'javbus',
  ]);
  const [avatarScrapeOnlyMissing, setAvatarScrapeOnlyMissing] = useState(true);
  const [avatarScrapePushToEmby, setAvatarScrapePushToEmby] = useState(true);
  const [startingAvatarScrape, setStartingAvatarScrape] = useState(false);
  const [embyDrawerOpen, setEmbyDrawerOpen] = useState(false);
  const [embyStatus, setEmbyStatus] = useState<EmbySyncStatus | null>(null);
  const [embyOnlyMissing, setEmbyOnlyMissing] = useState(true);
  const [embyPush, setEmbyPush] = useState(true);
  const [startingEmby, setStartingEmby] = useState(false);

  // 冲突与多选合并
  const [conflicts, setConflicts] = useState<ActorConflict[]>([]);
  const [showConflicts, setShowConflicts] = useState(false);
  const [scanningConflicts, setScanningConflicts] = useState(false);
  const [selectedIds, setSelectedIds] = useState<Set<number>>(() => new Set());
  const [conflictTargets, setConflictTargets] = useState<Record<string, number>>({});
  const [mergeCandidates, setMergeCandidates] = useState<ActorView[]>([]);
  const [mergePreviewLoading, setMergePreviewLoading] = useState(false);
  const [mergePreview, setMergePreview] = useState<MergePreview | null>(null);
  const [merging, setMerging] = useState(false);

  // 新增 / 编辑演员弹窗
  const [editorOpen, setEditorOpen] = useState(false);
  const [editingDetail, setEditingDetail] = useState<ActorDetail | null>(null);
  const [editingId, setEditingId] = useState<number | null>(null);
  const [formName, setFormName] = useState('');
  const [formAliases, setFormAliases] = useState('');
  const [formTmdbId, setFormTmdbId] = useState('');
  const [formAvatarUrl, setFormAvatarUrl] = useState('');
  const [editingSavedAvatarUrl, setEditingSavedAvatarUrl] = useState('');
  const [editingAvatarCache, setEditingAvatarCache] = useState('');
  const [scrapingSingleAvatar, setScrapingSingleAvatar] = useState(false);
  const [syncingActorEmbyId, setSyncingActorEmbyId] = useState<number | null>(null);
  const [formBio, setFormBio] = useState('');
  const [formPhotos, setFormPhotos] = useState('');
  const [savingActor, setSavingActor] = useState(false);
  const [deleteConfirmActor, setDeleteConfirmActor] = useState<ActorView | null>(null);
  const [deleteSingleRemoveFromMedia, setDeleteSingleRemoveFromMedia] = useState(true);
  const [deleteSingleAddToBlacklist, setDeleteSingleAddToBlacklist] = useState(true);
  const [deletingActor, setDeletingActor] = useState(false);
  const [batchDeleteOpen, setBatchDeleteOpen] = useState(false);
  const [batchDeleteRemoveFromMedia, setBatchDeleteRemoveFromMedia] = useState(true);
  const [batchDeleteAddToBlacklist, setBatchDeleteAddToBlacklist] = useState(true);
  const [batchDeleting, setBatchDeleting] = useState(false);

  const loadActorsSeqRef = useRef(0);
  const editDetailSeqRef = useRef(0);

  const loadActors = useCallback(async () => {
    const seq = ++loadActorsSeqRef.current;
    setLoading(true);
    try {
      const res = await api.listActors({
        q: appliedQuery || undefined,
        sync_status: syncStatusFilter || undefined,
        limit: 500,
      });
      if (seq !== loadActorsSeqRef.current) return;
      setActors(res.items ?? []);
    } catch (err) {
      if (seq !== loadActorsSeqRef.current) return;
      toast.error('读取演员列表失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (seq === loadActorsSeqRef.current) {
        setLoading(false);
      }
    }
  }, [appliedQuery, syncStatusFilter, toast]);

  const filteredActors = useMemo(() => {
    switch (avatarFilter) {
      case 'missing_avatar':
        return actors.filter((a) => !a.avatar_cache && !a.avatar_url);
      case 'has_avatar':
        return actors.filter((a) => Boolean(a.avatar_cache || a.avatar_url));
      case 'male_candidate':
        return actors.filter((a) => Boolean(a.is_male_candidate));
      case 'zero_media':
        return actors.filter((a) => (a.media_count ?? 0) === 0);
      default:
        return actors;
    }
  }, [actors, avatarFilter]);

  const maleCandidateActors = useMemo(
    () => actors.filter((a) => Boolean(a.is_male_candidate)),
    [actors],
  );

  useEffect(() => {
    setSelectedIds((prev) => (prev.size === 0 ? prev : new Set()));
  }, [appliedQuery, syncStatusFilter]);

  useEffect(() => {
    const visibleSet = new Set(filteredActors.map((a) => a.id));
    setSelectedIds((prev) => {
      if (prev.size === 0) return prev;
      let changed = false;
      const next = new Set<number>();
      for (const id of prev) {
        if (visibleSet.has(id)) next.add(id);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, [filteredActors]);

  useEffect(() => {
    void loadActors();
  }, [loadActors]);

  useEffect(() => {
    const t = window.setTimeout(() => setAppliedQuery(queryInput.trim()), 250);
    return () => window.clearTimeout(t);
  }, [queryInput]);

  useEffect(() => {
    if (!onCountTextChange) return;
    if (loading) onCountTextChange('读取中…');
    else if (avatarFilter) onCountTextChange(`${filteredActors.length} / ${actors.length} 位演员`);
    else onCountTextChange(`${actors.length} 位演员`);
  }, [loading, avatarFilter, filteredActors.length, actors.length, onCountTextChange]);

  const pollEmbyStatus = useCallback(async () => {
    try {
      const st = await api.getActorEmbySyncStatus();
      setEmbyStatus(st);
      return st;
    } catch {
      return null;
    }
  }, []);

  useEffect(() => {
    void pollEmbyStatus();
  }, [pollEmbyStatus]);

  useEffect(() => {
    if (!embyStatus?.running) return;
    const timer = window.setInterval(() => {
      void pollEmbyStatus().then((next) => {
        if (next && !next.running) {
          setAvatarBust((b) => b + 1);
          void loadActors();
        }
      });
    }, 1200);
    return () => window.clearInterval(timer);
  }, [embyStatus?.running, pollEmbyStatus, loadActors]);

  const pollAvatarScrapeStatus = useCallback(async () => {
    try {
      const st = await api.getActorAvatarScrapeStatus();
      setAvatarScrapeStatus(st);
      return st;
    } catch {
      return null;
    }
  }, []);

  useEffect(() => {
    void pollAvatarScrapeStatus();
  }, [pollAvatarScrapeStatus]);

  const finishAvatarScrape = useCallback((status: ActorAvatarScrapeStatus) => {
    const details = [`未匹配 ${status.not_found}`];
    if (status.failed > 0) details.push(`失败 ${status.failed}`);
    if ((status.emby_pushed ?? 0) > 0) details.push(`已推送 Emby ${status.emby_pushed}`);
    const summary = `成功 ${status.scraped} / ${status.total}`;
    if (status.failed > 0) {
      toast.warning(`演员头像刮削结束：${summary}`, details.join(' · '));
    } else {
      toast.success(`演员头像刮削完成：${summary}`, details.join(' · '));
    }
    setAvatarBust((b) => b + 1);
    void loadActors();
  }, [loadActors, toast]);

  useEffect(() => {
    if (!avatarScrapeStatus?.running) return;
    const timer = window.setInterval(() => {
      void pollAvatarScrapeStatus().then((next) => {
        if (next && !next.running) finishAvatarScrape(next);
      });
    }, 1500);
    return () => window.clearInterval(timer);
  }, [avatarScrapeStatus?.running, pollAvatarScrapeStatus, finishAvatarScrape]);

  const handleSyncFromLibrary = async () => {
    setSyncingLib(true);
    try {
      const res = await api.syncActors();
      toast.success(
        `同步完成：共 ${res.actors_total} 位演员`,
        `扫描 ${res.media_scanned} 部影片 · 更新 ${res.media_updated} 条关联`,
      );
      await loadActors();
    } catch (err) {
      toast.error('同步演员失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSyncingLib(false);
    }
  };

  const handleScanConflicts = async () => {
    setScanningConflicts(true);
    try {
      const res = await api.listActorConflicts();
      const items = res.items ?? [];
      setConflicts(items);
      setShowConflicts(true);
      const defaults: Record<string, number> = {};
      for (const c of items) {
        if (c.actors.length > 0) defaults[c.key] = c.actors[0]!.id;
      }
      setConflictTargets(defaults);
      if (items.length === 0) {
        toast.info('未检测到重名或别名冲突的演员记录');
      }
    } catch (err) {
      toast.error('扫描演员冲突失败', err instanceof Error ? err.message : undefined);
    } finally {
      setScanningConflicts(false);
    }
  };

  const handlePreviewMerge = async (
    targetId: number,
    candidateActors: ActorView[],
  ) => {
    const cleanSources = candidateActors
      .map((a) => a.id)
      .filter((id) => id !== targetId);
    if (cleanSources.length === 0) {
      toast.warning('至少需要 1 个待合并来源演员');
      return;
    }
    setMergeCandidates(candidateActors);
    setMergePreviewLoading(true);
    try {
      const prev = await api.previewActorMerge(targetId, cleanSources);
      setMergePreview(prev);
    } catch (err) {
      toast.error('生成合并预览失败', err instanceof Error ? err.message : undefined);
    } finally {
      setMergePreviewLoading(false);
    }
  };

  const closeMergeModal = () => {
    if (merging) return;
    setMergePreview(null);
    setMergeCandidates([]);
  };

  const handleConfirmMerge = async () => {
    if (!mergePreview) return;
    setMerging(true);
    try {
      await api.mergeActors(mergePreview.target_id, mergePreview.source_ids);
      toast.success(`已将 ${mergePreview.source_ids.length} 位演员合并入「${mergePreview.target_name}」`);
      setMergePreview(null);
      setMergeCandidates([]);
      setSelectedIds(new Set());
      setAvatarBust(Date.now());
      await loadActors();
      if (showConflicts) {
        const res = await api.listActorConflicts();
        setConflicts(res.items ?? []);
      }
    } catch (err) {
      toast.error('合并演员失败', err instanceof Error ? err.message : undefined);
    } finally {
      setMerging(false);
    }
  };

  const toggleAvatarScrapeProvider = (provider: ActorAvatarProvider) => {
    setAvatarScrapeProviders((prev) => {
      const nextSet = new Set(prev);
      if (nextSet.has(provider)) {
        nextSet.delete(provider);
      } else {
        nextSet.add(provider);
      }
      return AVATAR_SCRAPE_PROVIDERS.map((p) => p.id).filter((id) => nextSet.has(id));
    });
  };

  const handleStartAvatarScrape = async () => {
    if (avatarScrapeProviders.length === 0) {
      toast.warning('请至少选择 1 个头像刮削源');
      return;
    }
    setStartingAvatarScrape(true);
    try {
      const st = await api.startActorAvatarScrape({
        only_missing: avatarScrapeOnlyMissing,
        push_to_emby: avatarScrapePushToEmby,
        providers: avatarScrapeProviders,
      });
      setAvatarScrapeStatus(st);
      if (st.running) {
        toast.success('已启动演员头像在线刮削任务');
      } else if (st.total === 0) {
        toast.info('当前没有需要刮削头像的演员');
      } else {
        finishAvatarScrape(st);
      }
    } catch (err) {
      toast.error('启动演员头像刮削失败', err instanceof Error ? err.message : undefined);
    } finally {
      setStartingAvatarScrape(false);
    }
  };

  const handleCancelAvatarScrape = async () => {
    try {
      const res = await api.cancelActorAvatarScrape();
      setAvatarScrapeStatus(res.status);
      toast.info('已请求中止演员头像刮削任务');
    } catch (err) {
      toast.error('中止任务失败', err instanceof Error ? err.message : undefined);
    }
  };

  const handleScrapeSingleAvatar = async () => {
    if (!editingId || scrapingSingleAvatar) return;
    const targetId = editingId;
    const seq = editDetailSeqRef.current;
    setScrapingSingleAvatar(true);
    try {
      const res = await api.scrapeActorAvatar(targetId, { force: true, push_to_emby: true });
      if (seq !== editDetailSeqRef.current) return;
      if (res.matched) {
        const nextUrl = res.avatar_url ?? res.actor?.avatar_url ?? '';
        if (nextUrl) {
          setFormAvatarUrl(nextUrl);
          setEditingSavedAvatarUrl(nextUrl);
        }
        if (res.actor) {
          setEditingDetail(res.actor);
          setEditingAvatarCache(res.actor.avatar_cache || '');
        } else {
          setEditingAvatarCache((prev) => prev || 'cached');
        }
        setAvatarBust((b) => b + 1);
        const details = [];
        if (res.provider) details.push(`来源：${res.provider}`);
        if (res.emby_pushed) details.push('并已同步推送至 Emby');
        toast.success('已刮削并缓存演员头像', details.join(' · ') || undefined);
        void loadActors();
      } else {
        toast.info(
          '未匹配到演员头像',
          res.message || '可尝试补充日文原名/别名后重试',
        );
      }
    } catch (err) {
      if (seq !== editDetailSeqRef.current) return;
      toast.error('在线刮削演员头像失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (seq === editDetailSeqRef.current) {
        setScrapingSingleAvatar(false);
      }
    }
  };

  const handleSyncSingleActorEmby = async (actorId: number, actorName: string) => {
    if (syncingActorEmbyId !== null) return;
    setSyncingActorEmbyId(actorId);
    try {
      const res = await api.syncSingleActorEmby(actorId, true);
      if (res.actor) {
        setActors((prev) =>
          prev.map((a) =>
            a.id === actorId
              ? {
                  ...a,
                  emby_person_id: res.actor.emby_person_id,
                  emby_sync_status: res.actor.emby_sync_status,
                  emby_synced_at: res.actor.emby_synced_at,
                  avatar_cache: res.actor.avatar_cache || a.avatar_cache,
                  bio: res.actor.bio || a.bio,
                }
              : a,
          ),
        );
        setEditingDetail((prev) =>
          prev && prev.id === actorId
            ? {
                ...prev,
                emby_person_id: res.actor.emby_person_id,
                emby_sync_status: res.actor.emby_sync_status,
                emby_synced_at: res.actor.emby_synced_at,
                avatar_cache: res.actor.avatar_cache || prev.avatar_cache,
                bio: res.actor.bio || prev.bio,
              }
            : prev,
        );
      }
      if (res.status === 'synced') {
        setAvatarBust((b) => b + 1);
        toast.success(`已同步「${actorName}」至 Emby`, res.message || undefined);
      } else if (res.status === 'not_found') {
        toast.warning(`Emby 中未匹配到「${actorName}」`, res.message || undefined);
      } else {
        toast.error(`推送「${actorName}」至 Emby 失败`, res.message || undefined);
      }
    } catch (err) {
      toast.error(
        `推送「${actorName}」至 Emby 失败`,
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setSyncingActorEmbyId(null);
    }
  };

  const handleStartEmbySync = async () => {
    setStartingEmby(true);
    try {
      const st = await api.startActorEmbySync({
        only_missing: embyOnlyMissing,
        push_to_emby: embyPush,
      });
      setEmbyStatus(st);
      toast.success('已启动 Emby 演员自动回填队列');
    } catch (err) {
      toast.error('启动 Emby 演员回填失败', err instanceof Error ? err.message : undefined);
    } finally {
      setStartingEmby(false);
    }
  };

  const handleCancelEmbySync = async () => {
    try {
      const res = await api.cancelActorEmbySync();
      setEmbyStatus(res.status);
      toast.info('已请求停止 Emby 演员回填');
    } catch (err) {
      toast.error('取消失败', err instanceof Error ? err.message : undefined);
    }
  };

  const closeEditorModal = () => {
    editDetailSeqRef.current += 1;
    setScrapingSingleAvatar(false);
    setEditorOpen(false);
  };

  const openCreateModal = () => {
    editDetailSeqRef.current += 1;
    setEditingId(null);
    setEditingDetail(null);
    setFormName('');
    setFormAliases('');
    setFormTmdbId('');
    setFormAvatarUrl('');
    setEditingSavedAvatarUrl('');
    setEditingAvatarCache('');
    setScrapingSingleAvatar(false);
    setFormBio('');
    setFormPhotos('');
    setEditorOpen(true);
  };

  const openEditModal = async (actor: ActorView) => {
    const seq = ++editDetailSeqRef.current;
    setEditingId(actor.id);
    setEditingDetail(null);
    setFormName(actor.name);
    setFormAliases((actor.aliases ?? []).join(', '));
    setFormTmdbId(actor.tmdb_id || '');
    setFormAvatarUrl(actor.avatar_url || '');
    setEditingSavedAvatarUrl(actor.avatar_url || '');
    setEditingAvatarCache(actor.avatar_cache || '');
    setScrapingSingleAvatar(false);
    setFormBio(actor.bio || '');
    setFormPhotos((actor.photos ?? []).join('\n'));
    setEditorOpen(true);
    try {
      const detail = await api.getActor(actor.id);
      if (seq !== editDetailSeqRef.current) return;
      setEditingDetail(detail);
      setEditingSavedAvatarUrl(detail.avatar_url || '');
      setEditingAvatarCache(detail.avatar_cache || '');
    } catch {
      // keep optimistic summary values
    }
  };

  const handleSaveActor = async (e: FormEvent) => {
    e.preventDefault();
    const cleanName = formName.trim();
    if (!cleanName) {
      toast.warning('请输入演员名称');
      return;
    }
    const aliases = formAliases
      .split(/[,，\n]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    const photos = formPhotos
      .split(/\n+/)
      .map((s) => s.trim())
      .filter(Boolean);

    setSavingActor(true);
    try {
      if (editingId) {
        await api.patchActor(editingId, {
          name: cleanName,
          aliases,
          tmdb_id: formTmdbId.trim(),
          avatar_url: formAvatarUrl.trim(),
          bio: formBio.trim(),
          photos,
        });
        toast.success(`已更新演员「${cleanName}」`);
      } else {
        await api.upsertActor({
          name: cleanName,
          aliases,
          tmdb_id: formTmdbId.trim(),
          avatar_url: formAvatarUrl.trim(),
          bio: formBio.trim(),
          photos,
        });
        toast.success(`已保存演员「${cleanName}」`);
      }
      setEditorOpen(false);
      setAvatarBust(Date.now());
      await loadActors();
    } catch (err) {
      toast.error('保存演员信息失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSavingActor(false);
    }
  };

  const handleDeleteActor = async () => {
    if (!deleteConfirmActor) return;
    setDeletingActor(true);
    try {
      const res = await api.deleteActor(deleteConfirmActor.id, {
        removeFromMedia: deleteSingleRemoveFromMedia,
        addToBlacklist: deleteSingleAddToBlacklist,
      });
      toast.success(
        `已移除演员索引「${deleteConfirmActor.name}」`,
        (res.blacklisted ?? 0) > 0 ? `已加入演员黑名单 ${res.blacklisted} 条` : undefined,
      );
      setDeleteConfirmActor(null);
      setEditorOpen(false);
      await loadActors();
    } catch (err) {
      toast.error('删除演员失败', err instanceof Error ? err.message : undefined);
    } finally {
      setDeletingActor(false);
    }
  };

  const toggleSelectActor = (id: number) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const visibleSelectedActors = useMemo(
    () => filteredActors.filter((a) => selectedIds.has(a.id)),
    [filteredActors, selectedIds],
  );
  const allVisibleSelected =
    filteredActors.length > 0 && visibleSelectedActors.length === filteredActors.length;

  const handleSelectMaleCandidates = () => {
    if (maleCandidateActors.length === 0) return;
    if (avatarFilter !== '' && avatarFilter !== 'male_candidate') {
      setAvatarFilter('male_candidate');
    }
    setSelectedIds(new Set(maleCandidateActors.map((a) => a.id)));
    toast.info(
      `已选中 ${maleCandidateActors.length} 位识别出的日区男优，确认后可点击「删除选中」一键清理`,
    );
  };

  const handleOpenBatchDelete = () => {
    if (visibleSelectedActors.length === 0) return;
    setBatchDeleteRemoveFromMedia(true);
    setBatchDeleteAddToBlacklist(true);
    setBatchDeleteOpen(true);
  };

  const handleConfirmBatchDelete = async () => {
    const ids = visibleSelectedActors.map((a) => a.id);
    if (ids.length === 0) return;
    setBatchDeleting(true);
    try {
      const res = await api.batchDeleteActors(
        ids,
        batchDeleteRemoveFromMedia,
        batchDeleteAddToBlacklist,
      );
      let summary = `已删除 ${res.deleted} 位演员`;
      if (res.affected_movies > 0) summary += `，同步清理 ${res.affected_movies} 部关联影片`;
      if ((res.blacklisted ?? 0) > 0) summary += `，已加入演员黑名单 ${res.blacklisted} 条`;
      if (res.nfo_warnings && res.nfo_warnings.length > 0) {
        toast.warning(summary, `部分 NFO 写入有警告：${res.nfo_warnings.slice(0, 2).join('；')}`);
      } else if (res.nfo_synced && res.nfo_synced > 0) {
        toast.success(summary, `已同步更新 ${res.nfo_synced} 份 movie.nfo`);
      } else {
        toast.success(summary);
      }
      setBatchDeleteOpen(false);
      setSelectedIds(new Set());
      await loadActors();
    } catch (err) {
      toast.error('批量删除演员失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBatchDeleting(false);
    }
  };

  const batchDeletePreviewText = useMemo(() => {
    const names = visibleSelectedActors.slice(0, 8).map((a) => a.name);
    if (visibleSelectedActors.length > 8) {
      return `${names.join('、')} 等 ${visibleSelectedActors.length} 位`;
    }
    return names.join('、');
  }, [visibleSelectedActors]);
  const embyPct =
    embyStatus && embyStatus.total > 0
      ? Math.round((embyStatus.done / embyStatus.total) * 100)
      : 0;
  const avatarScrapePct =
    avatarScrapeStatus && avatarScrapeStatus.total > 0
      ? Math.round((avatarScrapeStatus.done / avatarScrapeStatus.total) * 100)
      : 0;

  return (
    <div data-testid="media-actors-view">
      {/* 顶部工具栏 */}
      <div className="emby-toolbar">
        <InlineRow gap="2" wrap>
          <Button
            size="sm"
            variant="primary"
            loading={syncingLib}
            onClick={() => void handleSyncFromLibrary()}
            data-testid="media-actors-sync-btn"
          >
            <RefreshCw size={13} aria-hidden="true" />
            从媒体库同步演员
          </Button>
          <Button
            size="sm"
            loading={scanningConflicts}
            onClick={() => void handleScanConflicts()}
            data-testid="media-actors-conflicts-btn"
          >
            <Search size={13} aria-hidden="true" />
            冲突与别名扫描
          </Button>
          <Button size="sm" onClick={openCreateModal} data-testid="media-actors-add-btn">
            <Plus size={13} aria-hidden="true" />
            新增演员
          </Button>
          <Button
            size="sm"
            variant={
              avatarScrapeDrawerOpen || avatarScrapeStatus?.running ? 'secondary' : 'ghost'
            }
            aria-expanded={avatarScrapeDrawerOpen || Boolean(avatarScrapeStatus?.running)}
            onClick={() => setAvatarScrapeDrawerOpen((v) => !v)}
            data-testid="media-actors-avatar-scrape-toggle"
          >
            <ImageIcon size={13} aria-hidden="true" />
            在线刮削头像
            {avatarScrapeStatus?.running ? (
              <Badge variant="brand">运行中</Badge>
            ) : null}
          </Button>
          <Button
            size="sm"
            variant={embyDrawerOpen || embyStatus?.running ? 'secondary' : 'ghost'}
            aria-expanded={embyDrawerOpen || Boolean(embyStatus?.running)}
            onClick={() => setEmbyDrawerOpen((v) => !v)}
            data-testid="media-actors-emby-drawer-toggle"
          >
            <Sparkles size={13} aria-hidden="true" />
            Emby 头像回填
            {embyStatus?.running ? (
              <Badge variant="brand">运行中</Badge>
            ) : null}
          </Button>
          {filteredActors.length > 0 ? (
            <Button
              size="sm"
              variant="ghost"
              onClick={() =>
                setSelectedIds(allVisibleSelected ? new Set() : new Set(filteredActors.map((a) => a.id)))
              }
              data-testid="media-actors-select-all-btn"
            >
              <Check size={13} aria-hidden="true" />
              {allVisibleSelected ? '取消全选' : `全选当前 (${filteredActors.length})`}
            </Button>
          ) : null}
          {maleCandidateActors.length > 0 ? (
            <Button
              size="sm"
              variant="ghost"
              onClick={handleSelectMaleCandidates}
              data-testid="media-actors-select-male-btn"
            >
              <Users size={13} aria-hidden="true" />
              选中男优 ({maleCandidateActors.length})
            </Button>
          ) : null}
          {visibleSelectedActors.length >= 1 ? (
            <Button
              size="sm"
              variant="danger"
              onClick={handleOpenBatchDelete}
              data-testid="media-actors-delete-selected-btn"
            >
              <Trash2 size={13} aria-hidden="true" />
              删除选中 ({visibleSelectedActors.length})
            </Button>
          ) : null}
          {visibleSelectedActors.length >= 2 ? (
            <Button
              size="sm"
              variant="coral"
              onClick={() => {
                void handlePreviewMerge(
                  visibleSelectedActors[0]!.id,
                  visibleSelectedActors,
                );
              }}
              data-testid="media-actors-merge-selected-btn"
            >
              <GitMerge size={13} aria-hidden="true" />
              合并选中 ({visibleSelectedActors.length})
            </Button>
          ) : null}
        </InlineRow>

        <SearchInput
          placeholder="搜索演员姓名或别名"
          aria-label="搜索演员"
          data-testid="media-actors-search"
          value={queryInput}
          onChange={setQueryInput}
          onClear={() => {
            setQueryInput('');
            setAppliedQuery('');
          }}
        />

        <select
          className="input emby-filter-select"
          aria-label="按头像或类型筛选"
          data-testid="media-actors-avatar-filter"
          value={avatarFilter}
          onChange={(e) => setAvatarFilter(e.target.value as ActorAvatarFilter)}
        >
          <option value="">全部演员</option>
          <option value="missing_avatar">缺失头像</option>
          <option value="has_avatar">已有头像</option>
          <option value="zero_media">无关联影片 (0 部)</option>
          <option value="male_candidate">已知男优（可清理）</option>
        </select>

        <select
          className="input emby-filter-select"
          aria-label="按 Emby 同步状态筛选"
          value={syncStatusFilter}
          onChange={(e) => setSyncStatusFilter(e.target.value)}
        >
          <option value="">全部 Emby 状态</option>
          <option value="synced">Emby 已同步</option>
          <option value="not_found">Emby 未匹配</option>
          <option value="failed">同步失败</option>
        </select>
      </div>

      {/* 日区演员头像在线刮削折叠抽屉（默认收起，运行中自动展开） */}
      {avatarScrapeDrawerOpen || avatarScrapeStatus?.running ? (
        <div className="library-filters" data-testid="media-actors-avatar-scrape-drawer">
          <div className="u-grid u-gap-2">
            <div className="u-flex u-between u-items-center u-wrap u-gap-2">
              <strong className="t-item">在线刮削演员头像</strong>
              <InlineRow gap="2">
                {avatarScrapeStatus?.running ? (
                  <Button
                    size="sm"
                    variant="danger"
                    onClick={() => void handleCancelAvatarScrape()}
                    data-testid="media-actors-avatar-scrape-cancel"
                  >
                    <X size={13} aria-hidden="true" />
                    中止任务
                  </Button>
                ) : (
                  <Button
                    size="sm"
                    variant="primary"
                    loading={startingAvatarScrape}
                    disabled={avatarScrapeProviders.length === 0 || startingAvatarScrape}
                    onClick={() => void handleStartAvatarScrape()}
                    data-testid="media-actors-avatar-scrape-start"
                  >
                    <ImageIcon size={13} aria-hidden="true" />
                    开始刮削头像
                  </Button>
                )}
                {!avatarScrapeStatus?.running ? (
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => setAvatarScrapeDrawerOpen(false)}
                  >
                    收起
                  </Button>
                ) : null}
              </InlineRow>
            </div>

            <div className="t-meta">
              仅刮削日区女优头像，自动跳过已知男优。按所选刮削源顺序匹配头像并缓存到本地。影片入库与重刮时也会自动过滤男优并补齐缺失女优头像。
            </div>

            <InlineRow gap="3" wrap>
              <InlineRow gap="2" wrap>
                <span className="t-label">刮削源：</span>
                {AVATAR_SCRAPE_PROVIDERS.map((p) => (
                  <label key={p.id} className="media-check-label">
                    <input
                      type="checkbox"
                      checked={avatarScrapeProviders.includes(p.id)}
                      disabled={Boolean(avatarScrapeStatus?.running)}
                      onChange={() => toggleAvatarScrapeProvider(p.id)}
                    />
                    {p.label}
                  </label>
                ))}
              </InlineRow>

              <label className="media-check-label">
                <input
                  type="checkbox"
                  checked={avatarScrapeOnlyMissing}
                  disabled={Boolean(avatarScrapeStatus?.running)}
                  onChange={(e) => setAvatarScrapeOnlyMissing(e.target.checked)}
                />
                仅补齐缺失头像（不覆盖已有）
              </label>
              <label className="media-check-label">
                <input
                  type="checkbox"
                  checked={avatarScrapePushToEmby}
                  disabled={Boolean(avatarScrapeStatus?.running)}
                  onChange={(e) => setAvatarScrapePushToEmby(e.target.checked)}
                />
                刮削完成后自动推送至 Emby（已配置 Emby 时生效）
              </label>
            </InlineRow>

            {avatarScrapeProviders.length === 0 ? (
              <div className="t-meta">请至少勾选 1 个刮削源后再开始刮削。</div>
            ) : null}
          </div>

          {avatarScrapeStatus && (avatarScrapeStatus.running || avatarScrapeStatus.total > 0) ? (
            <div className="u-grid u-gap-2 u-mt-3" data-testid="media-actors-avatar-scrape-status">
              <ProgressBar
                value={avatarScrapePct}
                tone={avatarScrapeStatus.failed > 0 ? 'warn' : 'ok'}
                minVisible={avatarScrapeStatus.running}
              />
              <InlineRow gap="2" wrap className="t-meta tnum">
                <Badge variant={avatarScrapeStatus.running ? 'brand' : 'neutral'}>
                  {avatarScrapeStatus.running ? '刮削运行中' : '上次任务已结束'}
                </Badge>
                <span>
                  进度 {avatarScrapeStatus.done} / {avatarScrapeStatus.total}
                </span>
                <span>成功刮削 {avatarScrapeStatus.scraped}</span>
                {(avatarScrapeStatus.emby_pushed ?? 0) > 0 ? (
                  <span>已推送 Emby {avatarScrapeStatus.emby_pushed}</span>
                ) : null}
                <span>未匹配 {avatarScrapeStatus.not_found}</span>
                <span>失败 {avatarScrapeStatus.failed}</span>
                {avatarScrapeStatus.current ? (
                  <span>当前：{avatarScrapeStatus.current}</span>
                ) : null}
              </InlineRow>
              {avatarScrapeStatus.errors && avatarScrapeStatus.errors.length > 0 ? (
                <details className="t-meta">
                  <summary style={{ cursor: 'pointer' }}>
                    查看最近错误 ({avatarScrapeStatus.errors.length})
                  </summary>
                  <div className="u-grid u-gap-1 u-mt-1 mono">
                    {avatarScrapeStatus.errors.slice(0, 10).map((errLine, idx) => (
                      <div key={idx} className="u-break-all">
                        • {errLine}
                      </div>
                    ))}
                  </div>
                </details>
              ) : null}
            </div>
          ) : null}
        </div>
      ) : null}

      {/* Emby 演员自动回填队列折叠抽屉（默认收起，运行中自动展开） */}
      {embyDrawerOpen || embyStatus?.running ? (
        <div className="library-filters" data-testid="media-actors-emby-drawer">
          <div className="u-flex u-between u-items-center u-wrap u-gap-2">
            <InlineRow gap="3" wrap>
              <strong className="t-item">Emby 演员头像与简介自动回填</strong>
              <label className="media-check-label">
                <input
                  type="checkbox"
                  checked={embyOnlyMissing}
                  onChange={(e) => setEmbyOnlyMissing(e.target.checked)}
                />
                仅回填缺失项
              </label>
              <label className="media-check-label">
                <input
                  type="checkbox"
                  checked={embyPush}
                  onChange={(e) => setEmbyPush(e.target.checked)}
                />
                推送本地信息至 Emby
              </label>
            </InlineRow>

            <InlineRow gap="2">
              {embyStatus?.running ? (
                <Button
                  size="sm"
                  variant="danger"
                  onClick={() => void handleCancelEmbySync()}
                  data-testid="media-actors-emby-cancel"
                >
                  <X size={13} aria-hidden="true" />
                  取消队列
                </Button>
              ) : (
                <Button
                  size="sm"
                  variant="secondary"
                  loading={startingEmby}
                  onClick={() => void handleStartEmbySync()}
                  data-testid="media-actors-emby-sync-btn"
                >
                  <Sparkles size={13} aria-hidden="true" />
                  启动 Emby 自动回填
                </Button>
              )}
              {!embyStatus?.running ? (
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => setEmbyDrawerOpen(false)}
                >
                  收起
                </Button>
              ) : null}
            </InlineRow>
          </div>

          {embyStatus && (embyStatus.running || embyStatus.total > 0) ? (
            <div className="u-grid u-gap-2 u-mt-3" data-testid="media-actors-emby-status">
              <ProgressBar
                value={embyPct}
                tone={embyStatus.failed > 0 ? 'warn' : 'ok'}
                minVisible={embyStatus.running}
              />
              <InlineRow gap="2" wrap className="t-meta tnum">
                <Badge variant={embyStatus.running ? 'brand' : 'neutral'}>
                  {embyStatus.running ? '队列运行中' : '上次任务已结束'}
                </Badge>
                <span>
                  进度 {embyStatus.done} / {embyStatus.total}
                </span>
                <span>成功 {embyStatus.synced}</span>
                <span>未匹配 {embyStatus.not_found}</span>
                <span>失败 {embyStatus.failed}</span>
                {embyStatus.current ? <span>当前：{embyStatus.current}</span> : null}
              </InlineRow>
              {embyStatus.errors && embyStatus.errors.length > 0 ? (
                <div className="t-meta">最近错误：{embyStatus.errors.slice(0, 3).join('；')}</div>
              ) : null}
            </div>
          ) : null}
        </div>
      ) : null}

      {/* 冲突扫描结果 */}
      {showConflicts ? (
        <div className="library-filters" data-testid="media-actors-conflicts-panel">
          <div className="u-flex u-between u-items-center u-mb-2">
            <strong className="t-item">
              演员重名 / 别名冲突扫描 ({conflicts.length})
            </strong>
            <Button size="sm" variant="ghost" onClick={() => setShowConflicts(false)}>
              收起
            </Button>
          </div>
          {conflicts.length === 0 ? (
            <div className="t-meta">未发现可合并的重名或别名冲突演员。</div>
          ) : (
            <div className="u-grid u-gap-2">
              {conflicts.map((c) => {
                const selectedTargetId = conflictTargets[c.key];
                const targetId = c.actors.some((a) => a.id === selectedTargetId)
                  ? selectedTargetId!
                  : c.actors[0]?.id ?? 0;
                return (
                  <div className="media-surface-box" key={c.key}>
                    <div className="u-flex u-between u-items-center u-wrap u-gap-2">
                      <InlineRow gap="2" wrap>
                        <Badge variant="warn">
                          <AlertTriangle size={11} aria-hidden="true" />
                          冲突键：{c.key}
                        </Badge>
                        <span className="t-meta">{c.reason}</span>
                      </InlineRow>
                      <Button
                        size="sm"
                        variant="primary"
                        onClick={() =>
                          void handlePreviewMerge(targetId, c.actors)
                        }
                      >
                        <GitMerge size={13} aria-hidden="true" />
                        预览合并
                      </Button>
                    </div>
                    <InlineRow gap="2" wrap>
                      {c.actors.map((a) => (
                        <label
                          key={a.id}
                          className="media-check-label"
                          style={{
                            padding: '0.375rem 0.625rem',
                            borderRadius: 'var(--r-ctl)',
                            border: '1px solid var(--line)',
                            background: 'var(--content-bg)',
                          }}
                        >
                          <input
                            type="radio"
                            name={`conflict-target-${c.key}`}
                            checked={targetId === a.id}
                            onChange={() =>
                              setConflictTargets((prev) => ({ ...prev, [c.key]: a.id }))
                            }
                          />
                          <span className="t-item">{a.name}</span>
                          <span className="t-meta">({a.media_count ?? 0} 部)</span>
                        </label>
                      ))}
                    </InlineRow>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      ) : null}

      {/* 演员墙 */}
      {loading ? (
        <div className="media-actor-grid">
          {Array.from({ length: 8 }, (_, i) => (
            <div key={i} className="media-actor-card">
              <Skeleton size="row-lg" />
              <Skeleton size="xs" width="70" />
            </div>
          ))}
        </div>
      ) : actors.length === 0 ? (
        <div className="panel-body">
          <EmptyState
            icon={<Users size={20} />}
            title="暂无演员记录"
            description="点击上方「从媒体库同步演员」自动提取已索引影片中的演职员。"
            actions={
              <Button size="sm" variant="primary" onClick={() => void handleSyncFromLibrary()}>
                立即同步
              </Button>
            }
          />
        </div>
      ) : filteredActors.length === 0 ? (
        <div className="panel-body">
          <EmptyState
            icon={<Users size={20} />}
            title="当前筛选下无匹配演员"
            description="可切换筛选条件查看全部演员。"
            actions={
              <Button size="sm" variant="secondary" onClick={() => setAvatarFilter('')}>
                显示全部演员
              </Button>
            }
          />
        </div>
      ) : (
        <div className="media-actor-grid" data-testid="media-actor-grid">
          {filteredActors.map((actor) => {
            const checked = selectedIds.has(actor.id);
            return (
              <div
                key={actor.id}
                className={`media-actor-card poster-card${checked ? ' is-selected' : ''}`}
                data-testid={`media-actor-card-${actor.id}`}
              >
                <div className="u-flex u-between u-items-start u-gap-2">
                  <div className="media-actor-card-top">
                    <ActorAvatar actor={actor} bust={avatarBust} />
                    <div className="u-min-w-0">
                      <div className="t-item trunc" title={actor.name}>
                        {actor.name}
                      </div>
                      <div className="u-flex u-items-center u-gap-1 u-mt-1 u-wrap">
                        <span className="badge b-accent tnum">
                          {actor.media_count ?? 0} 部
                        </span>
                        {actor.is_male_candidate ? <Badge variant="warn">男优</Badge> : null}
                        {embySyncBadge(actor.emby_sync_status)}
                      </div>
                    </div>
                  </div>
                  <input
                    type="checkbox"
                    checked={checked}
                    aria-label={`选择演员 ${actor.name}`}
                    onChange={() => toggleSelectActor(actor.id)}
                  />
                </div>

                {(actor.tmdb_id || (actor.aliases ?? []).length > 0) ? (
                  <Cluster gap="1">
                    {actor.tmdb_id ? (
                      <span className="badge mono">TMDB {actor.tmdb_id}</span>
                    ) : null}
                    {(actor.aliases ?? []).slice(0, 3).map((al) => (
                      <span key={al} className="badge">
                        {al}
                      </span>
                    ))}
                    {(actor.aliases ?? []).length > 3 ? (
                      <span className="badge">+{(actor.aliases ?? []).length - 3}</span>
                    ) : null}
                  </Cluster>
                ) : null}

                {actor.bio ? (
                  <p
                    className="t-meta"
                    style={{
                      margin: 0,
                      display: '-webkit-box',
                      WebkitLineClamp: 2,
                      WebkitBoxOrient: 'vertical',
                      overflow: 'hidden',
                    }}
                  >
                    {actor.bio}
                  </p>
                ) : null}

                <InlineRow gap="1" justify="between" wrap>
                  {onSelectActorForLibrary ? (
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() => onSelectActorForLibrary(actor.name)}
                    >
                      <Film size={13} aria-hidden="true" />
                      作品
                    </Button>
                  ) : (
                    <span />
                  )}
                  <InlineRow gap="1">
                    <Button
                      size="sm"
                      variant="ghost"
                      loading={syncingActorEmbyId === actor.id}
                      disabled={syncingActorEmbyId !== null}
                      title="将该演员头像与简介立即同步推送至 Emby"
                      onClick={() => void handleSyncSingleActorEmby(actor.id, actor.name)}
                      data-testid={`media-actor-push-emby-${actor.id}`}
                    >
                      <Upload size={13} aria-hidden="true" />
                      推送 Emby
                    </Button>
                    <Button
                      size="sm"
                      onClick={() => void openEditModal(actor)}
                      data-testid={`media-actor-edit-${actor.id}`}
                    >
                      <Pencil size={13} aria-hidden="true" />
                      编辑
                    </Button>
                  </InlineRow>
                </InlineRow>
              </div>
            );
          })}
        </div>
      )}

      {/* 新增 / 编辑演员档案弹窗 */}
      <Modal
        open={editorOpen}
        onClose={savingActor ? undefined : closeEditorModal}
        title={editingId ? `编辑演员 · ${formName}` : '新增演员'}
        className="media-modal-medium"
        footer={
          <>
            {editingId ? (
              <Button
                variant="danger"
                onClick={() => {
                  const hit = actors.find((a) => a.id === editingId);
                  if (!hit) return;
                  setDeleteSingleRemoveFromMedia(true);
                  setDeleteSingleAddToBlacklist(true);
                  setDeleteConfirmActor(hit);
                }}
              >
                <Trash2 size={13} aria-hidden="true" />
                删除索引
              </Button>
            ) : null}
            <Button variant="secondary" onClick={closeEditorModal} disabled={savingActor}>
              取消
            </Button>
            <Button
              variant="primary"
              loading={savingActor}
              onClick={(e) => void handleSaveActor(e)}
              data-testid="media-actor-save-btn"
            >
              <Check size={14} aria-hidden="true" />
              保存
            </Button>
          </>
        }
      >
        <form className="u-grid u-gap-3" onSubmit={(e) => void handleSaveActor(e)}>
          {editingId !== null ? (
            <div className="media-surface-box">
              <div className="u-flex u-between u-items-center u-wrap u-gap-3">
                <div className="media-actor-card-top">
                  <EditorAvatarPreview
                    actorId={editingId}
                    name={formName}
                    avatarUrl={formAvatarUrl}
                    savedAvatarUrl={editingSavedAvatarUrl}
                    avatarCache={editingAvatarCache}
                    bust={avatarBust}
                  />
                  <div className="u-min-w-0">
                    <div className="t-item trunc">{formName || '当前演员'}</div>
                    <div className="t-meta">
                      {editingAvatarCache
                        ? '已缓存本地高清头像'
                        : formAvatarUrl.trim()
                          ? '已配置远程头像链接'
                          : '暂未匹配头像，可点击右侧在线刮削'}
                    </div>
                  </div>
                </div>
                <InlineRow gap="2" wrap>
                  <Button
                    type="button"
                    size="sm"
                    variant="secondary"
                    loading={syncingActorEmbyId === editingId}
                    disabled={savingActor || syncingActorEmbyId !== null}
                    onClick={() =>
                      void handleSyncSingleActorEmby(editingId, formName.trim() || '当前演员')
                    }
                    data-testid="media-actor-modal-push-emby-btn"
                  >
                    <Upload size={13} aria-hidden="true" />
                    推送至 Emby
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="secondary"
                    loading={scrapingSingleAvatar}
                    disabled={savingActor || scrapingSingleAvatar}
                    onClick={() => void handleScrapeSingleAvatar()}
                    data-testid="media-actor-scrape-avatar-btn"
                  >
                    <ImageIcon size={13} aria-hidden="true" />
                    在线刮削头像
                  </Button>
                </InlineRow>
              </div>
            </div>
          ) : null}

          <div className="media-field-grid">
            <div className="media-field-row">
              <label className="t-label" htmlFor="actor-name">
                演员主名称 *
              </label>
              <input
                id="actor-name"
                className="input is-sm"
                required
                value={formName}
                onChange={(e) => setFormName(e.target.value)}
              />
            </div>
            <div className="media-field-row">
              <label className="t-label" htmlFor="actor-tmdb">
                TMDB Person ID
              </label>
              <input
                id="actor-tmdb"
                className="input is-sm mono"
                value={formTmdbId}
                onChange={(e) => setFormTmdbId(e.target.value)}
              />
            </div>
            <div className="media-field-row is-span-2">
              <label className="t-label" htmlFor="actor-aliases">
                别名列表（逗号或换行分隔）
              </label>
              <input
                id="actor-aliases"
                className="input is-sm"
                placeholder="例如：Yua Mikami, 鬼頭桃菜"
                value={formAliases}
                onChange={(e) => setFormAliases(e.target.value)}
              />
            </div>
            <div className="media-field-row is-span-2">
              <label className="t-label" htmlFor="actor-avatar-url">
                头像链接 (Avatar URL)
              </label>
              <input
                id="actor-avatar-url"
                type="url"
                className="input is-sm mono"
                value={formAvatarUrl}
                onChange={(e) => setFormAvatarUrl(e.target.value)}
              />
            </div>
            <div className="media-field-row is-span-2">
              <label className="t-label" htmlFor="actor-bio">
                个人简介 (Bio)
              </label>
              <textarea
                id="actor-bio"
                className="media-textarea"
                value={formBio}
                onChange={(e) => setFormBio(e.target.value)}
              />
            </div>
            <div className="media-field-row is-span-2">
              <label className="t-label" htmlFor="actor-photos">
                写真图片链接（每行一条）
              </label>
              <textarea
                id="actor-photos"
                className="media-textarea mono"
                value={formPhotos}
                onChange={(e) => setFormPhotos(e.target.value)}
              />
            </div>
          </div>

          {editingDetail && editingDetail.movies.length > 0 ? (
            <div className="media-surface-box">
              <span className="t-label">关联作品 ({editingDetail.movies.length})</span>
              <Cluster gap="1">
                {editingDetail.movies.map((m) => (
                  <span key={m.id} className="badge mono" title={m.title}>
                    {m.number || m.title}
                  </span>
                ))}
              </Cluster>
            </div>
          ) : null}
        </form>
      </Modal>

      {/* 合并差异预览确认弹窗 */}
      <Modal
        open={mergePreview !== null}
        onClose={merging ? undefined : closeMergeModal}
        title="确认合并演员记录"
        className="media-modal-medium"
        footer={
          <>
            <Button variant="secondary" onClick={closeMergeModal} disabled={merging}>
              取消
            </Button>
            <Button
              variant="primary"
              loading={merging}
              disabled={mergePreviewLoading}
              onClick={() => void handleConfirmMerge()}
              data-testid="media-actor-merge-confirm"
            >
              <GitMerge size={14} aria-hidden="true" />
              确认合并 ({mergePreview?.source_ids.length ?? 0} → 1)
            </Button>
          </>
        }
      >
        {mergePreview ? (
          <div className="u-grid u-gap-3">
            {mergeCandidates.length >= 2 ? (
              <div className="u-grid u-gap-2" data-testid="media-actor-merge-target-picker">
                <span className="t-label">选择保留为主演员的记录（其余将并入别名）：</span>
                <InlineRow gap="2" wrap>
                  {mergeCandidates.map((cand) => {
                    const selectedTarget = mergePreview.target_id === cand.id;
                    return (
                      <label
                        key={cand.id}
                        className="media-check-label"
                        style={{
                          padding: '0.375rem 0.625rem',
                          borderRadius: 'var(--r-ctl)',
                          border: selectedTarget
                            ? '1px solid var(--accent)'
                            : '1px solid var(--line)',
                          background: 'var(--content-bg)',
                        }}
                      >
                        <input
                          type="radio"
                          name="merge-modal-target"
                          checked={selectedTarget}
                          disabled={merging || mergePreviewLoading}
                          data-testid={`media-actor-merge-target-${cand.id}`}
                          onChange={() => void handlePreviewMerge(cand.id, mergeCandidates)}
                        />
                        <span className="t-item">{cand.name}</span>
                        <span className="t-meta tnum">({cand.media_count ?? 0} 部)</span>
                      </label>
                    );
                  })}
                </InlineRow>
              </div>
            ) : null}

            <Callout tone="info" title={`保留目标演员：${mergePreview.target_name}`}>
              将把 {mergePreview.source_ids.length} 条重复记录合并至目标演员，原记录名称自动归入别名，所有关联影片的演员链接同步迁移。
            </Callout>

            <div className="media-surface-box">
              <div>
                <span className="t-label">合并后别名：</span>
                <span className="t-item">
                  {mergePreview.merged_aliases.length > 0
                    ? mergePreview.merged_aliases.join('、')
                    : '无'}
                </span>
              </div>
              {mergePreview.tmdb_id ? (
                <div>
                  <span className="t-label">TMDB ID：</span>
                  <span className="mono">{mergePreview.tmdb_id}</span>
                </div>
              ) : null}
              {mergePreview.bio ? (
                <div>
                  <span className="t-label">保留简介：</span>
                  <span className="t-meta">{mergePreview.bio}</span>
                </div>
              ) : null}
              <div>
                <span className="t-label">受影响影片 ({mergePreview.affected_count})：</span>
                <Cluster gap="1" className="u-mt-1">
                  {mergePreview.affected_movies.slice(0, 20).map((m) => (
                    <span key={m.id} className="badge mono">
                      {m.number || m.title}
                    </span>
                  ))}
                  {mergePreview.affected_movies.length > 20 ? (
                    <span className="badge">+{mergePreview.affected_movies.length - 20}</span>
                  ) : null}
                </Cluster>
              </div>
            </div>
          </div>
        ) : null}
      </Modal>

      <ConfirmDialog
        open={deleteConfirmActor !== null}
        title="删除演员索引？"
        tone="danger"
        description={`确定从演员目录删除「${deleteConfirmActor?.name ?? ''}」吗？不会删除任何媒体文件。`}
        detail={
          <ActorDeleteOptions
            busy={deletingActor}
            removeFromMedia={deleteSingleRemoveFromMedia}
            addToBlacklist={deleteSingleAddToBlacklist}
            onRemoveFromMediaChange={setDeleteSingleRemoveFromMedia}
            onAddToBlacklistChange={setDeleteSingleAddToBlacklist}
          />
        }
        confirmLabel="确认删除"
        busy={deletingActor}
        onCancel={() => setDeleteConfirmActor(null)}
        onConfirm={() => void handleDeleteActor()}
      />

      <ConfirmDialog
        open={batchDeleteOpen}
        title={`批量删除选中的 ${visibleSelectedActors.length} 位演员？`}
        tone="danger"
        description={
          <div className="u-grid u-gap-2">
            <p style={{ margin: 0 }}>
              将永久移除以下演员索引（不会删除任何视频媒体文件）：
            </p>
            <div className="t-meta">{batchDeletePreviewText}</div>
          </div>
        }
        detail={
          <ActorDeleteOptions
            busy={batchDeleting}
            removeFromMedia={batchDeleteRemoveFromMedia}
            addToBlacklist={batchDeleteAddToBlacklist}
            onRemoveFromMediaChange={setBatchDeleteRemoveFromMedia}
            onAddToBlacklistChange={setBatchDeleteAddToBlacklist}
          />
        }
        confirmLabel="确认批量删除"
        busy={batchDeleting}
        onCancel={() => setBatchDeleteOpen(false)}
        onConfirm={() => void handleConfirmBatchDelete()}
      />
    </div>
  );
}
