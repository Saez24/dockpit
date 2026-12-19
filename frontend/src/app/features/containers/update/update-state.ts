import { computed, effect, linkedSignal } from '@angular/core';
import { reloadEvery, updatesResource } from '../../../core/api/resources';
import { UpdateList } from '../../../core/api/updates';

/** Stand der Updates alle 30 s, während eines Laufs alle 2 s. */
export const UPDATES_REFRESH_MS = 30000;
export const UPDATES_RUNNING_MS = 2000;

/** Update-Status samt Nachladen (Injektionskontext nötig). Der letzte gute Stand bleibt bei Fehlern stehen. */
export function injectUpdates() {
  const list = updatesResource();
  const data = linkedSignal<UpdateList | undefined, UpdateList | undefined>({
    source: () => (list.hasValue() ? list.value() : undefined),
    computation: (value, prev) => value ?? prev?.value,
  });
  // Während eines Nachladens bleibt der Fehler stehen (keine neue Ansage alle 30 s).
  const failed = linkedSignal<string, boolean>({
    source: () => list.status(),
    computation: (status, prev) => (status === 'loading' || status === 'reloading' ? prev?.value ?? false : status === 'error'),
  });
  reloadEvery(UPDATES_REFRESH_MS, list);
  effect((onCleanup) => {
    if (!data()?.running || list.isLoading()) return;
    const timer = setTimeout(() => list.reload(), UPDATES_RUNNING_MS);
    onCleanup(() => clearTimeout(timer));
  });
  return {
    data: data.asReadonly(),
    failed: failed.asReadonly(),
    byId: computed(() => new Map((data()?.containers ?? []).map((c) => [c.id, c]))),
    reload: () => void list.reload(),
    /** Nach `202`: gilt sofort als laufend und verwirft eine ältere, noch offene Antwort. */
    markRunning: () => {
      const value = data();
      if (value) list.set({ ...value, running: true });
    },
  };
}
