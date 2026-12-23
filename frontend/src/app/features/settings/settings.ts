import { DatePipe } from '@angular/common';
import { HttpErrorResponse } from '@angular/common/http';
import {
  Component, DestroyRef, ElementRef, Injector, afterNextRender, computed, effect, inject, signal, untracked, viewChild,
} from '@angular/core';
import { MatButton } from '@angular/material/button';
import { Title } from '@angular/platform-browser';
import { RegistryEntry, RegistrySaved } from '../../core/api/registry';
import { RegistryService } from '../../core/api/registry.service';
import { registriesResource } from '../../core/api/resources';
import { AuthService } from '../../core/auth/auth.service';
import { LocaleService } from '../../core/i18n/locale.service';
import { SafeText } from '../../shared/safe-text/safe-text';
import { RegistryForm } from './registry-form/registry-form';
import { UpdateSettings } from './update-settings/update-settings';

type Phase = 'locked' | 'loading' | 'ready' | 'unavailable' | 'loadError';

/** `httpResource` verpackt Fehlerantworten nicht immer direkt. */
function errorOf(error: unknown): unknown {
  return error instanceof HttpErrorResponse ? error : (error as { cause?: unknown } | undefined)?.cause;
}

/** Einstellungen `/settings`: Registry-Anmeldungen und Update-Prüfung (updates-registry-settings.md §9). */
@Component({
  imports: [DatePipe, MatButton, RegistryForm, SafeText, UpdateSettings],
  styleUrl: './settings.scss',
  templateUrl: './settings.html',
})
export class Settings {
  protected readonly locale = inject(LocaleService);
  protected readonly auth = inject(AuthService);
  private readonly api = inject(RegistryService);
  private readonly injector = inject(Injector);
  private readonly destroyRef = inject(DestroyRef);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);
  private readonly heading = viewChild<ElementRef<HTMLElement>>('heading');

  private readonly list = registriesResource(() => (this.auth.elevated() ? this.auth.user() : null));
  protected readonly entries = computed(() => (this.list.hasValue() ? this.list.value()! : null));
  protected readonly names = computed(() => this.entries()?.map((e) => e.registry) ?? []);
  private readonly loadCode = computed(() => {
    const error = errorOf(this.list.error());
    return error instanceof HttpErrorResponse ? String((error.error as { error?: unknown } | null)?.error ?? '') : '';
  });
  protected readonly loadError = computed(() => this.locale.errorText(errorOf(this.list.error())));
  protected readonly phase = computed<Phase>(() => {
    if (!this.auth.elevated() || this.loadCode() === 'elevation_required') return 'locked';
    if (this.entries()) return 'ready';
    if (!this.list.error()) return 'loading';
    return this.loadCode() === 'credentials_unavailable' ? 'unavailable' : 'loadError';
  });

  /** Registry, deren Token gerade ersetzt wird (höchstens eine). */
  protected readonly replacing = signal('');
  protected readonly removing = signal('');
  protected readonly notice = signal<(RegistrySaved | { registry: string; result: 'removed' }) | null>(null);
  protected readonly error = signal('');

  constructor() {
    // Am Dienst statt am Formular: Ein nach neuer Freigabe wiederholter PUT kommt auch dann an,
    // wenn das Formular inzwischen zerstört ist.
    effect(() => {
      this.api.saves();
      untracked(() => this.list.reload());
    });
    // Läuft der Verwaltungszugriff ab, bleibt nichts davon stehen.
    effect(() => {
      if (this.auth.elevated()) return;
      untracked(() => {
        this.replacing.set('');
        this.notice.set(null);
        this.error.set('');
      });
    });
    const title = inject(Title);
    const previous = title.getTitle();
    effect(() => title.setTitle(this.locale.format('settings.docTitle', { title: this.locale.t('settings.title') })));
    this.destroyRef.onDestroy(() => title.setTitle(previous));
  }

  protected async requestElevation() {
    if (await this.auth.requestElevation()) this.list.reload();
  }

  protected retry() {
    this.list.reload();
  }

  protected startReplace(registry: string) {
    this.notice.set(null);
    this.error.set('');
    this.replacing.set(registry);
  }

  protected cancelReplace() {
    const registry = this.replacing();
    this.replacing.set('');
    this.focusReplace(registry);
  }

  protected onSaved(result: RegistrySaved, replace: boolean) {
    this.error.set('');
    this.notice.set(result);
    if (replace) this.cancelReplace();
  }

  protected async remove(entry: RegistryEntry) {
    if (this.removing()) return;
    const registry = entry.registry;
    this.notice.set(null);
    this.error.set('');
    // Vor dem Nachladen setzen, sonst öffnet ein Doppelklick zwei Dialoge.
    this.removing.set(registry);
    const { openConfirmName } = await import('../../shared/confirm-name-dialog/confirm-name-dialog');
    const confirmed = await openConfirmName(this.injector, {
      title: this.locale.format('settings.registries.delete.title', { registry }),
      intro: this.removeIntro(entry),
      items: entry.usedBy.names,
      name: registry,
      submitLabel: this.locale.t('settings.registries.delete.submit'),
    });
    if (!confirmed || this.destroyRef.destroyed) {
      this.removing.set('');
      return;
    }
    try {
      await this.api.remove(registry);
      if (this.replacing() === registry) this.replacing.set('');
      this.notice.set({ registry, result: 'removed' });
      afterNextRender(() => this.heading()?.nativeElement.focus(), { injector: this.injector });
    } catch (error) {
      this.error.set(this.locale.errorText(error));
    } finally {
      this.removing.set('');
      this.list.reload();
    }
  }

  private removeIntro({ registry, usedBy }: RegistryEntry): string {
    const { count, names, complete } = usedBy;
    const t = (key: string, params: Record<string, string | number> = {}) =>
      this.locale.format(`settings.registries.${key}`, params);
    return [
      t('delete.body'),
      count ? this.locale.format(
        count === 1 ? 'settings.registries.delete.usedBy.one' : 'settings.registries.delete.usedBy.other', { n: count })
        : complete ? t('delete.usedByNone') : '',
      count > names.length ? t('usedBy.more', { n: count - names.length }) : '',
      complete ? '' : t('usedBy.incomplete'),
      count || !complete ? t('delete.nextPull') : '',
      t('delete.locked', { registry }),
      t('delete.revoke'),
    ].filter(Boolean).join(' ');
  }

  protected noticeText({ registry, result }: { registry: string; result: string }): string {
    const key = result === 'removed' ? 'settings.registries.removed'
      : result === 'replaced' ? 'settings.registries.replaced' : 'settings.registries.saved';
    return this.locale.format(key, { registry });
  }

  protected containersText(count: number): string {
    return this.locale.format(
      count === 1 ? 'settings.registries.containers.one' : 'settings.registries.containers.other', { n: count });
  }

  private focusReplace(registry: string) {
    afterNextRender(() => this.host.nativeElement
      .querySelector<HTMLElement>(`[data-registry="${CSS.escape(registry)}"] [data-action="replace"]`)?.focus(),
    { injector: this.injector });
  }
}
