import { HttpErrorResponse } from '@angular/common/http';
import { Component, DestroyRef, computed, effect, inject, linkedSignal, signal } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { Title } from '@angular/platform-browser';
import { Router, RouterLink } from '@angular/router';
import { ComposeList, ComposeProject, Finding, isComposeName, parseFindings } from '../../../../core/api/compose';
import { ComposeService } from '../../../../core/api/compose.service';
import { composeListResource, reloadEvery } from '../../../../core/api/resources';
import { AuthService } from '../../../../core/auth/auth.service';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { SafeText } from '../../../../shared/safe-text/safe-text';
import { updateUnitCount } from '../../../../core/api/update-all';
import { injectUpdates } from '../../../containers/update/update-state';
import { UpdateAllEntry } from '../../../updates/update-all-entry';
import { composeErrorBody, composeErrorText } from '../shared/compose-texts';
import { ComposeFindings } from '../shared/findings';
import { canStart, canStop } from '../shared/lifecycle';
import { imperativeState } from '../shared/nav-state';

export const COMPOSE_REFRESH_MS = 5000;

const FAILED_OUTCOMES: ReadonlySet<string> = new Set(['failed', 'cancelled', 'interrupted', 'remove_partial']);

/** Text zur Verfügbarkeit (`availability.ok = false`), bei zu altem Compose mit gefundener Version. */
export function unavailableText(locale: LocaleService, a: ComposeList['availability']): string {
  if (a.reason === 'compose_outdated' && a.version) {
    return locale.format('compose.unavailable.reason.compose_outdated', { version: a.version });
  }
  const key = `compose.unavailable.reason.${a.reason === 'compose_outdated' ? 'compose_outdatedUnknown' : a.reason}`;
  return locale.has(key) ? locale.t(key) : locale.t('errors.compose_unavailable');
}

/** Liste der Compose-Stacks `/stacks` (stack-compose-ui.md §2). */
@Component({
  imports: [ComposeFindings, MatButton, RouterLink, SafeText, UpdateAllEntry],
  styleUrl: './list.scss',
  templateUrl: './list.html',
})
export class ComposeStackList {
  protected readonly locale = inject(LocaleService);
  private readonly list = composeListResource();
  private readonly api = inject(ComposeService);
  private readonly router = inject(Router);
  protected readonly canElevate = inject(AuthService).canElevate;
  protected readonly updates = injectUpdates();
  /** Hauptaktion ist „Alle aktualisieren“, sobald es sie gibt. */
  protected readonly createStyle = computed(() =>
    (this.canElevate() && updateUnitCount(this.updates.data()) > 0 ? 'outlined' : 'filled'));
  /** Name des Stacks, der gerade gestoppt bzw. gestartet wird. */
  protected readonly busy = signal('');
  protected readonly failed = signal<{ name: string; text: string; findings: Finding[] } | null>(null);
  protected readonly unregistered: string =
    (imperativeState(this.router)?.['composeUnregistered'] as string | undefined) ?? '';
  /** Letzte erfolgreiche Antwort bleibt bei Lade- und Refresh-Fehlern stehen. */
  protected readonly data = linkedSignal<ComposeList | undefined, ComposeList | null>({
    source: () => (this.list.hasValue() ? this.list.value() : undefined),
    computation: (value, prev) => value ?? prev?.value ?? null,
  });
  protected readonly error = linkedSignal<{ status: string; error: unknown }, string>({
    source: () => ({ status: this.list.status(), error: this.list.error() }),
    computation: ({ status, error }, prev) => {
      if (status === 'error') return composeErrorText(this.locale, error);
      if (status === 'resolved' || status === 'local') return '';
      return prev?.value ?? '';
    },
  });
  protected readonly unavailable = computed(() => this.data()?.availability.ok === false);
  protected readonly banner = computed(() => {
    const data = this.data();
    return data && !data.availability.ok ? unavailableText(this.locale, data.availability) : '';
  });
  protected readonly stacks = computed(() => this.data()?.projects.filter((p) => p.registered) ?? []);
  protected readonly foreign = computed(() => this.data()?.projects.filter((p) => !p.registered) ?? []);

  constructor() {
    reloadEvery(COMPOSE_REFRESH_MS, this.list);
    const title = inject(Title);
    const previous = title.getTitle();
    effect(() => title.setTitle(this.locale.format('stacks.docTitle', { title: this.locale.t('compose.list.title') })));
    inject(DestroyRef).onDestroy(() => title.setTitle(previous));
  }

  protected retry() {
    this.list.reload();
  }

  protected action(p: ComposeProject): 'stop' | 'start' | '' {
    if (!this.canElevate() || !isComposeName(p.name)) return '';
    return canStop(p.state) ? 'stop' : canStart(p.state) ? 'start' : '';
  }

  /** Ein Klick; Fortschritt und Ergebnis zeigt die Stack-Seite. */
  protected async control(name: string, action: 'stop' | 'start') {
    if (this.busy() || this.unavailable()) return;
    this.busy.set(name);
    this.failed.set(null);
    try {
      const jobId = await (action === 'stop' ? this.api.stop(name) : this.api.start(name));
      await this.router.navigate(['/stacks', name], { state: { composeJob: jobId } });
    } catch (error) {
      const body = composeErrorBody(error);
      const findings = error instanceof HttpErrorResponse && body.error === 'compose_invalid' ? parseFindings(body.findings) : [];
      this.failed.set({ name, text: composeErrorText(this.locale, error), findings });
    } finally {
      this.busy.set('');
    }
  }

  protected link(p: ComposeProject): string[] | null {
    return isComposeName(p.name) ? ['/stacks', p.name] : null;
  }

  protected containersText(p: ComposeProject): string {
    const { running, total } = p.containers;
    return this.locale.format(total === 1 ? 'compose.list.containers.one' : 'compose.list.containers.other', { running, total });
  }

  protected foreignText(n: number): string {
    return this.locale.format(n === 1 ? 'compose.list.foreignContainers.one' : 'compose.list.foreignContainers.other', { n });
  }

  protected outcomeText(p: ComposeProject): string {
    return FAILED_OUTCOMES.has(p.lastOutcome)
      ? this.locale.format('compose.list.lastOutcome', { outcome: this.locale.t(`compose.outcome.${p.lastOutcome}`) })
      : '';
  }
}
