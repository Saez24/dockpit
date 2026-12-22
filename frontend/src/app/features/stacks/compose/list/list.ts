import { Component, DestroyRef, computed, effect, inject, linkedSignal } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { Title } from '@angular/platform-browser';
import { RouterLink } from '@angular/router';
import { ComposeList, ComposeProject, isComposeName } from '../../../../core/api/compose';
import { composeListResource, reloadEvery } from '../../../../core/api/resources';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { SafeText } from '../../../../shared/safe-text/safe-text';
import { composeErrorText } from '../shared/compose-texts';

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
  imports: [MatButton, RouterLink, SafeText],
  styleUrl: './list.scss',
  templateUrl: './list.html',
})
export class ComposeStackList {
  protected readonly locale = inject(LocaleService);
  private readonly list = composeListResource();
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
