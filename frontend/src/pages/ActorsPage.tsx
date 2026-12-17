import { lazy, Suspense, useState } from 'react';
import { Clapperboard } from 'lucide-react';
import { Button, PageHeader, Skeleton } from '../components/ui';
import type { NavPage } from '../types/api';
import '../styles/emby-library.css';
import '../styles/pro-media.css';

const ActorsManageView = lazy(() =>
  import('./library/ActorsManageView').then((module) => ({
    default: module.ActorsManageView,
  })),
);

export interface ActorsPageProps {
  onSelectActorForLibrary: (actorName: string) => void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

function ActorsSkeleton() {
  return (
    <div className="emby-actor-grid" data-testid="actors-loading">
      {Array.from({ length: 8 }, (_, i) => (
        <div key={i} className="emby-skeleton-actor">
          <Skeleton className="emby-skeleton-circle" />
          <Skeleton size="sm" width="70" />
          <Skeleton size="xs" width="55" />
        </div>
      ))}
    </div>
  );
}

export function ActorsPage({
  onSelectActorForLibrary,
  onNavigate,
}: ActorsPageProps) {
  const [countText, setCountText] = useState('');

  return (
    <div className="stack" data-testid="actors-page">
      <PageHeader
        title="演员管理"
        meta={
          <span className="tnum">
            NGi Pro 演员档案 · 重名合并 · 别名映射 · 缺失头像补齐 · Emby 同步
            {countText ? ` · ${countText}` : ''}
          </span>
        }
        actions={
          onNavigate ? (
            <Button
              size="sm"
              variant="ghost"
              onClick={() => onNavigate('library', 'pro')}
            >
              <Clapperboard size={14} aria-hidden="true" />
              Pro 媒体库
            </Button>
          ) : undefined
        }
      />

      <section className="panel emby-library-panel" aria-label="演员档案管理">
        <Suspense fallback={<ActorsSkeleton />}>
          <ActorsManageView
            onSelectActorForLibrary={onSelectActorForLibrary}
            onCountTextChange={setCountText}
          />
        </Suspense>
      </section>
    </div>
  );
}

export default ActorsPage;
