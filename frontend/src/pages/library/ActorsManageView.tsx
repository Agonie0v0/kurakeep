import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import {
  AlertTriangle,
  Check,
  Film,
  GitMerge,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  Trash2,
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
  ActorConflict,
  ActorDetail,
  ActorView,
  EmbySyncStatus,
  MergePreview,
} from '../../types/api';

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
      return <Badge variant="ok">Emby 已同步</Badge>;
    case 'not_found':
      return <Badge variant="warn">Emby 未匹配</Badge>;
    case 'failed':
      return <Badge variant="danger">同步失败</Badge>;
    default:
      return <Badge>待同步</Badge>;
  }
}

export interface ActorsManageViewProps {
  onSelectActorForLibrary?: (actorName: string) => void;
  onCountTextChange?: (text: string) => void;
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
  const [avatarBust, setAvatarBust] = useState(0);

  // 同步 & Emby 自动回填状态
  const [syncingLib, setSyncingLib] = useState(false);
  const [embyDrawerOpen, setEmbyDrawerOpen] = useState(false);
  const [embyStatus, setEmbyStatus] = useState<EmbySyncStatus | null>(null);
  const [embyOnlyMissing, setEmbyOnlyMissing] = useState(true);
  const [embyPush, setEmbyPush] = useState(false);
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
  const [formBio, setFormBio] = useState('');
  const [formPhotos, setFormPhotos] = useState('');
  const [savingActor, setSavingActor] = useState(false);
  const [deleteConfirmActor, setDeleteConfirmActor] = useState<ActorView | null>(null);
  const [deletingActor, setDeletingActor] = useState(false);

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

  useEffect(() => {
    setSelectedIds((prev) => (prev.size === 0 ? prev : new Set()));
  }, [appliedQuery, syncStatusFilter]);

  useEffect(() => {
    const visibleSet = new Set(actors.map((a) => a.id));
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
  }, [actors]);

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
    else onCountTextChange(`${actors.length} 位演员`);
  }, [loading, actors.length, onCountTextChange]);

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
          setAvatarBust(Date.now());
          void loadActors();
        }
      });
    }, 1200);
    return () => window.clearInterval(timer);
  }, [embyStatus?.running, pollEmbyStatus, loadActors]);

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
    setFormBio(actor.bio || '');
    setFormPhotos((actor.photos ?? []).join('\n'));
    setEditorOpen(true);
    try {
      const detail = await api.getActor(actor.id);
      if (seq !== editDetailSeqRef.current) return;
      setEditingDetail(detail);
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
      await api.deleteActor(deleteConfirmActor.id);
      toast.success(`已移除演员索引「${deleteConfirmActor.name}」`);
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
    () => actors.filter((a) => selectedIds.has(a.id)),
    [actors, selectedIds],
  );
  const embyPct =
    embyStatus && embyStatus.total > 0
      ? Math.round((embyStatus.done / embyStatus.total) * 100)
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
      ) : (
        <div className="media-actor-grid" data-testid="media-actor-grid">
          {actors.map((actor) => {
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

                <InlineRow gap="2" justify="between">
                  {onSelectActorForLibrary ? (
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() => onSelectActorForLibrary(actor.name)}
                    >
                      <Film size={13} aria-hidden="true" />
                      查看作品
                    </Button>
                  ) : (
                    <span />
                  )}
                  <Button
                    size="sm"
                    onClick={() => void openEditModal(actor)}
                    data-testid={`media-actor-edit-${actor.id}`}
                  >
                    <Pencil size={13} aria-hidden="true" />
                    编辑详情
                  </Button>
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
                  if (hit) setDeleteConfirmActor(hit);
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
        confirmLabel="确认删除"
        busy={deletingActor}
        onCancel={() => setDeleteConfirmActor(null)}
        onConfirm={() => void handleDeleteActor()}
      />
    </div>
  );
}
