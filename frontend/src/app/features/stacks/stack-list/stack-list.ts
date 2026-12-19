import { afterNextRender, Component, computed, DestroyRef, effect, ElementRef, inject, Injector, linkedSignal, signal, viewChild } from '@angular/core';
import { HttpErrorResponse } from '@angular/common/http';
import { MatButton } from '@angular/material/button';
import { Title } from '@angular/platform-browser';
import { Router, RouterLink } from '@angular/router';
import { reloadEvery, stacksResource, updatesResource } from '../../../core/api/resources';
import { availableUpdates } from '../../../core/api/updates';
import { isStackName, StackList as StackListData, StackServiceStatus, StackSummary } from '../../../core/api/stack';
import { AuthService } from '../../../core/auth/auth.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { ContainerStatus } from '../../../shared/container-status/container-status';
import { SecretFolders } from '../secret-folders/secret-folders';

/** Stack-Liste alle 5 s, nur bei sichtbarem Tab (wie die Container-Liste). */
export const STACKS_REFRESH_MS = 5000;

const UPDATES_REFRESH_MS = 30000;

const EMPTY: StackListData = { stacks: [], unmanagedProjects: [] };

/**
 * Stack-Übersicht `/stacks` (stack-ui.md §3): Stacks mit Zustand und Diensten, Hinweise zu Entwurf,
 * Drift, Ergebnis und verwaisten Diensten sowie „Nicht von Dockpit verwaltet“. Ohne Verwaltungszugriff
 * sichtbar; enthält nur E7-Daten (keine Geheimnisse).
 */
@Component({
  imports: [ContainerStatus, MatButton, RouterLink, SecretFolders],
  templateUrl: './stack-list.html',
  styleUrl: './stack-list.scss',
})
export class StackList {
  protected readonly locale = inject(LocaleService);
  private readonly list = stacksResource();
  private readonly updates = updatesResource();
  /** Stacks mit mindestens einem verfügbaren Update (container-update.md §10). */
  protected readonly stacksWithUpdate = computed(() => new Set(
    availableUpdates(this.updates.hasValue() ? this.updates.value() : undefined).map((c) => c.stack).filter(Boolean),
  ));
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);
  private readonly injector = inject(Injector);
  private readonly destroyRef = inject(DestroyRef);
  protected readonly canElevate = inject(AuthService).canElevate;
  protected readonly importing = signal(false);
  protected readonly imported = signal('');
  protected readonly importError = signal('');
  protected readonly discarded = signal('');
  private readonly secretFolders = viewChild.required(SecretFolders);

  /** Letzte erfolgreich geladene Liste – bleibt bei Lade- und Refresh-Fehlern stehen (kein Flackern). */
  protected readonly data = linkedSignal<StackListData | undefined, StackListData>({
    source: () => (this.list.hasValue() ? this.list.value() : undefined),
    computation: (value, prev) => value ?? prev?.value ?? EMPTY,
  });
  protected readonly loaded = linkedSignal<boolean, boolean>({
    source: () => this.list.hasValue(),
    computation: (has, prev) => has || (prev?.value ?? false),
  });
  /** Fehlercode der letzten Abfrage; bleibt während eines Refreshs stehen (keine erneute Ansage). */
  private readonly errorState = linkedSignal<{ status: string; error: unknown }, { code: string; text: string } | null>({
    source: () => ({ status: this.list.status(), error: this.list.error() }),
    computation: ({ status, error }, prev) => {
      if (status === 'error') return { code: errorCode(error), text: this.locale.errorText(error) };
      if (status === 'resolved' || status === 'local') return null;
      return prev?.value ?? null;
    },
  });
  protected readonly unavailable = computed(() => this.errorState()?.code === 'stack_unavailable');
  protected readonly loadError = computed(() => {
    const state = this.errorState();
    if (!state) return '';
    return state.code === 'stack_unavailable' ? this.locale.t('errors.stack_unavailable') : `${this.locale.t('stacks.list.error')} ${state.text}`;
  });
  protected readonly initialLoading = computed(() => !this.loaded() && !this.errorState());
  protected readonly dockerUnavailable = computed(() => this.data().dockerUnavailable === true);

  constructor() {
    reloadEvery(STACKS_REFRESH_MS, this.list);
    reloadEvery(UPDATES_REFRESH_MS, this.updates);
    const state = inject(Router).currentNavigation()?.extras.state;
    if (state?.['secretFolders'] === true) {
      // Erst mit geladener Liste (oder Ladefehler): sonst schiebt der Inhalt darüber den Abschnitt weg.
      const waiting = effect(() => {
        if (!this.loaded() && !this.errorState()) return;
        waiting.destroy();
        afterNextRender(() => this.secretFolders().focusTitle(), { injector: this.injector });
      });
    }
    // Verschwindet der fokussierte „Erneut versuchen“ nach Erfolg, geht der Fokus auf die Überschrift.
    effect(() => {
      if (this.errorState()) return;
      const active = this.host.nativeElement.ownerDocument.activeElement;
      if (active?.matches('[data-action="retry-list"]')) {
        afterNextRender(() => this.focusTitle(), { injector: this.injector });
      }
    });
    const discarded: unknown = state?.['discarded'];
    if (isStackName(discarded)) {
      afterNextRender(() => {
        this.discarded.set(discarded);
        this.focusTitle();
      });
    }
    const title = inject(Title);
    const previous = title.getTitle();
    effect(() => title.setTitle(this.locale.format('stacks.docTitle', { title: this.locale.t('stacks.title') })));
    this.destroyRef.onDestroy(() => title.setTitle(previous));
  }

  protected retry() {
    this.list.reload();
  }

  protected importable(project: string): boolean {
    return isStackName(project) && project !== 'new';
  }

  protected async openImport(project: string) {
    if (this.importing() || !this.canElevate() || this.unavailable() || this.dockerUnavailable()
      || !this.importable(project) || !this.data().unmanagedProjects.includes(project)) return;
    this.importing.set(true);
    this.importError.set('');
    this.imported.set('');
    try {
      const { openStackImport } = await import('../stack-import-dialog/stack-import-dialog');
      if (this.destroyRef.destroyed) return;
      const result = await openStackImport(this.injector, project);
      if (result === 'folders' && !this.destroyRef.destroyed) {
        afterNextRender(() => this.secretFolders().focusTitle(), { injector: this.injector });
      } else if (result && !this.destroyRef.destroyed) {
        this.imported.set(project);
        this.list.reload();
        this.focusTitle();
      }
    } catch (error) {
      if (!this.destroyRef.destroyed) this.importError.set(this.locale.errorText(error));
    } finally {
      if (!this.destroyRef.destroyed) this.importing.set(false);
    }
  }

  private focusTitle() {
    this.host.nativeElement.querySelector<HTMLElement>('#stacks-title')?.focus();
  }

  protected stateLabel(s: StackServiceStatus): string {
    return this.locale.t(`stacks.state.${s.state}`);
  }

  protected healthLabel(s: StackServiceStatus): string {
    return s.health === 'none' ? '' : this.locale.t(`stacks.health.${s.health}`);
  }

  protected plural(base: string, n: number): string {
    return this.locale.format(`${base}.${n === 1 ? 'one' : 'other'}`, { n });
  }

  /** Hinweis zum letzten Ergebnis; `applied` ist der Normalfall und erscheint nicht. */
  protected outcomeText(stack: StackSummary): string {
    if (!stack.lastOutcome || stack.lastOutcome === 'applied') return '';
    return this.locale.format('stacks.list.lastOutcome', { outcome: this.locale.t(`stacks.outcome.${stack.lastOutcome}`) });
  }
}

function errorCode(error: unknown): string {
  if (!(error instanceof HttpErrorResponse)) return '';
  const body: unknown = error.error;
  return typeof body === 'object' && body !== null && typeof (body as { error?: unknown }).error === 'string'
    ? (body as { error: string }).error : '';
}
