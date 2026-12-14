import { ChevronLeft, ChevronRight } from 'lucide-react';
import { Button } from '../../components/ui';

export const LIBRARY_PAGE_SIZE = 24;

interface LibraryPagerProps {
  page: number;
  total: number;
  onChange: (page: number) => void;
}

export function LibraryPager({ page, total, onChange }: LibraryPagerProps) {
  const pages = Math.ceil(total / LIBRARY_PAGE_SIZE);
  if (pages <= 1) return null;

  function goTo(next: number, element: HTMLElement) {
    if (next === page || !Number.isInteger(next) || next < 1 || next > pages) return;
    const panel = element.closest<HTMLElement>('.emby-library-panel');
    panel?.focus({ preventScroll: true });
    panel?.scrollIntoView({ block: 'start' });
    onChange(next);
  }

  return (
    <nav className="library-pager" aria-label="媒体库分页" data-testid="library-pagination">
      <Button disabled={page <= 1} onClick={(event) => goTo(page - 1, event.currentTarget)}>
        <ChevronLeft aria-hidden="true" />上一页
      </Button>
      <form
        className="tnum"
        onSubmit={(event) => {
          event.preventDefault();
          goTo(Number(new FormData(event.currentTarget).get('page')), event.currentTarget);
        }}
      >
        <input
          key={page}
          name="page"
          type="number"
          min={1}
          max={pages}
          className="input"
          defaultValue={page}
          aria-label="输入页码后按回车跳转"
          enterKeyHint="go"
          onBlur={(event) => { event.currentTarget.value = String(page); }}
        />
        <span> / {pages} 页</span>
      </form>
      <Button disabled={page >= pages} onClick={(event) => goTo(page + 1, event.currentTarget)}>
        下一页<ChevronRight aria-hidden="true" />
      </Button>
    </nav>
  );
}
