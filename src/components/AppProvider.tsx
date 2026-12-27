'use client';

import { createContext, useContext, type ReactNode } from 'react';
import { usePathname } from 'next/navigation';
import { Button, EmptyState, Loader } from '@mantine/core';
import { useDidUpdate } from '@mantine/hooks';
import useSWRImmutable from 'swr/immutable';
import { CircleAlert } from 'lucide-react';
import { requestJson } from '@/client/api';
import { APP_NAME } from '@/client/theme';
import type { Catalog, ProgressData } from '@/shared';
import TopBar from './TopBar';

type AppData = { catalog: Catalog; progress: ProgressData; refreshProgress: () => void };
const AppContext = createContext<AppData | null>(null);
const options = { shouldRetryOnError: false };

export const useAppData = () => useContext(AppContext)!;

export default function AppProvider({ children }: { children: ReactNode }) {
  const pathname = usePathname();
  const catalog = useSWRImmutable<Catalog, Error>(
    '/api/catalog',
    (url) => requestJson(url, { failure: 'The problem catalog is unavailable. Please retry in a moment.' }),
    options,
  );
  const progress = useSWRImmutable<ProgressData, Error>(
    '/api/progress',
    (url) => requestJson(url, { failure: 'Your progress could not be loaded.' }),
    options,
  );
  const refreshProgress = progress.mutate;
  useDidUpdate(() => {
    void refreshProgress();
  }, [pathname, refreshProgress]);

  if (catalog.data && progress.data)
    return (
      <AppContext value={{ catalog: catalog.data, progress: progress.data, refreshProgress }}>{children}</AppContext>
    );

  const error = catalog.isLoading || progress.isLoading ? undefined : (catalog.error ?? progress.error)?.message;
  function retry() {
    void catalog.mutate();
    void refreshProgress();
  }
  return (
    <>
      <title>{APP_NAME}</title>
      <TopBar />
      <main>
        <EmptyState
          mt={120}
          role={error ? 'alert' : 'status'}
          icon={error ? <CircleAlert size={25} /> : <Loader size="sm" />}
          title={error ? 'Practice could not be loaded' : 'Loading your practice…'}
          description={error || undefined}
        >
          {error && <Button onClick={retry}>Retry</Button>}
        </EmptyState>
      </main>
    </>
  );
}
