import { DatePipe } from '@angular/common';
import { Component, computed, effect, inject, input, linkedSignal, signal, untracked } from '@angular/core';
import { FormField, form } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import { reloadEvery, settingsResource } from '../../../core/api/resources';
import { INTERVAL_CHOICES, Settings, SettingsRegistry } from '../../../core/api/settings';
import { UpdateService } from '../../../core/api/update.service';
import { AuthService } from '../../../core/auth/auth.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { SafeText } from '../../../shared/safe-text/safe-text';
import { checkErrorText, injectUpdates, UPDATES_REFRESH_MS } from '../../containers/update/update-state';

/**
 * Update-Prüfung auf `/settings` (updates-registry-settings.md §5.1, §9): Intervall, letzte und
 * nächste Prüfung, „Jetzt prüfen“, abgefragte Registries. Lesen mit Sitzung, Ändern nur mit
 * Verwaltungszugriff.
 */
@Component({
  selector: 'app-update-settings',
  imports: [DatePipe, FormField, MatButton, SafeText],
  styleUrl: './update-settings.scss',
  templateUrl: './update-settings.html',
})
export class UpdateSettings {
  protected readonly locale = inject(LocaleService);
  protected readonly elevated = inject(AuthService).elevated;
  private readonly api = inject(UpdateService);

  /** Ein Wechsel lädt neu: Anmeldungen ändern die abgefragten Registries. */
  readonly revision = input<unknown>();

  private readonly resource = settingsResource();
  /** Der letzte gute Stand bleibt bei Fehlern stehen. */
  protected readonly settings = linkedSignal<Settings | undefined, Settings | undefined>({
    source: () => (this.resource.hasValue() ? this.resource.value() : undefined),
    computation: (value, prev) => value ?? prev?.value,
  });
  protected readonly loadFailed = computed(() => this.resource.status() === 'error');
  private readonly updates = injectUpdates();
  protected readonly running = computed(() => !!this.updates.data()?.running);

  /** Nur die Zahl: Nachladen verwirft eine noch nicht gespeicherte Auswahl nicht. */
  private readonly current = computed(() => this.settings()?.updateIntervalHours ?? 0);
  protected readonly model = linkedSignal(() => ({ hours: String(this.current()) }));
  protected readonly f = form(this.model);
  /** Ein Wert aus der Richtlinie außerhalb der Auswahl steht mit in der Liste. */
  protected readonly choices = computed(() =>
    [...new Set<number>([...INTERVAL_CHOICES, this.current()])].filter((h) => h > 0).sort((a, b) => a - b));
  protected readonly changed = computed(() => Number(this.model().hours) !== this.current());

  protected readonly saving = signal(false);
  protected readonly checking = signal(false);
  protected readonly saved = signal(false);
  protected readonly error = signal('');

  constructor() {
    reloadEvery(UPDATES_REFRESH_MS, this.resource);
    effect(() => {
      this.revision();
      untracked(() => this.resource.reload());
    });
    // Nach dem Lauf stimmen „zuletzt“ und „nächste Prüfung“ erst nach dem Nachladen.
    let wasRunning = false;
    effect(() => {
      const running = this.running();
      if (wasRunning && !running) untracked(() => this.resource.reload());
      wasRunning = running;
    });
    // Läuft der Verwaltungszugriff ab, bleibt keine Auswahl oder Meldung stehen.
    effect(() => {
      if (this.elevated()) return;
      untracked(() => {
        this.model.set({ hours: String(this.current()) });
        this.saved.set(false);
        this.error.set('');
      });
    });
  }

  protected retry() {
    this.resource.reload();
  }

  protected async save(event: Event) {
    event.preventDefault();
    if (this.saving() || !this.changed() || !this.elevated()) return;
    this.saving.set(true);
    this.saved.set(false);
    this.error.set('');
    try {
      this.resource.set(await this.api.setInterval(Number(this.model().hours)));
      this.saved.set(true);
      // Den neuen Termin setzt der Dienst erst kurz nach der Antwort.
      this.resource.reload();
    } catch (error) {
      this.error.set(this.locale.errorText(error));
    } finally {
      this.saving.set(false);
    }
  }

  protected async check() {
    if (this.checking() || this.running()) return;
    this.checking.set(true);
    this.saved.set(false);
    this.error.set('');
    try {
      await this.api.check();
      this.updates.markRunning();
    } catch (error) {
      this.error.set(checkErrorText(this.locale, error));
    } finally {
      this.checking.set(false);
    }
  }

  protected hoursText(n: number): string {
    return this.locale.format('settings.updates.hours', { n });
  }

  protected sourceText(source: Settings['source']): string {
    return this.locale.t(`settings.updates.source.${source}`);
  }

  protected registrySourceText(source: SettingsRegistry['source']): string {
    return this.locale.t(`settings.updates.registries.source.${source}`);
  }

  protected offText(reason: string): string {
    const key = `updates.off.${reason}`;
    return this.locale.t(this.locale.has(key) ? key : 'updates.off.unavailable');
  }
}
