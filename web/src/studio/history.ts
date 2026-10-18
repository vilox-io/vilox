import {useCallback, useEffect, useRef, useState} from 'react';
import {call} from '../api';
import type {HistorySearch, WorkspaceCollection, WorkspaceSummaryRow} from './contracts';

export function useHistory(collection: WorkspaceCollection, projectId?: string) {
  const [query, setQuery] = useState(''),
    [items, setItems] = useState<WorkspaceSummaryRow[]>([]),
    [total, setTotal] = useState(0),
    [nextOffset, setNextOffset] = useState<number>(),
    [loading, setLoading] = useState(false),
    [error, setError] = useState('');
  const epoch = useRef(0),
    mounted = useRef(true);
  useEffect(
    () => () => {
      mounted.current = false;
      epoch.current++;
    },
    []
  );
  const load = useCallback(
    async (offset = 0) => {
      const generation = ++epoch.current;
      setLoading(true);
      setError('');
      if (offset === 0) setItems([]);
      try {
        const page = await call<HistorySearch>('workspace.search', {
          collection,
          query,
          projectId,
          offset,
          limit: 40
        });
        if (!mounted.current || generation !== epoch.current) return;
        setItems((current) =>
          offset === 0
            ? page.items
            : [...new Map([...current, ...page.items].map((item) => [item.id, item])).values()]
        );
        setTotal(page.total);
        setNextOffset(page.nextOffset);
      } catch (cause) {
        if (mounted.current && generation === epoch.current)
          setError(cause instanceof Error ? cause.message : String(cause));
      } finally {
        if (mounted.current && generation === epoch.current) setLoading(false);
      }
    },
    [collection, query, projectId]
  );
  useEffect(() => {
    mounted.current = true;
    void load();
  }, [load]);
  return {
    items,
    total,
    query,
    setQuery,
    loading,
    error,
    refresh: () => load(),
    loadMore: () => (nextOffset !== undefined ? load(nextOffset) : Promise.resolve()),
    hasMore: nextOffset !== undefined
  };
}
