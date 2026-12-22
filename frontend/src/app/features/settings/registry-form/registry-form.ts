import {
  Component, DestroyRef, ElementRef, afterNextRender, computed, inject, input, linkedSignal, output, signal, untracked,
  viewChild,
} from '@angular/core';
import { FormField, form, validate } from '@angular/forms/signals';
import { MatButton } from '@angular/material/button';
import { RegistryEntry, RegistrySaved, isRegistryToken, registryIssue, usernameIssue } from '../../../core/api/registry';
import { RegistryService } from '../../../core/api/registry.service';
import { createCountdown, retryAfterSeconds } from '../../../core/api/retry-after';
import { LocaleService } from '../../../core/i18n/locale.service';
import { FieldErrors, showFieldErrors } from '../../../shared/field-errors/field-errors';
import { SafeText } from '../../../shared/safe-text/safe-text';

const SUGGESTIONS = ['ghcr.io', 'docker.io', 'lscr.io', 'quay.io'];

/**
 * Anmeldung anlegen (`replace` fehlt) bzw. Token ersetzen. Das Token steht nur im DOM-Feld: kein
 * `[formField]`, kein Signal. Beim Absenden wird es gelesen und sofort geleert (S-17).
 */
@Component({
  selector: 'app-registry-form',
  imports: [FieldErrors, FormField, MatButton, SafeText],
  styleUrl: './registry-form.scss',
  templateUrl: './registry-form.html',
})
export class RegistryForm {
  protected readonly locale = inject(LocaleService);
  private readonly api = inject(RegistryService);
  private readonly destroyRef = inject(DestroyRef);

  /** Eintrag, dessen Token ersetzt wird; `null` legt neu an. */
  readonly replace = input<RegistryEntry | null>(null);
  /** Schon gespeicherte Registries (beim Anlegen nicht erneut erlaubt). */
  readonly existing = input<readonly string[]>([]);
  readonly saved = output<RegistrySaved>();
  readonly cancelled = output<void>();

  protected readonly suggestions = SUGGESTIONS;
  /** Ids bleiben eindeutig, wenn Anlegen und Ersetzen gleichzeitig offen sind. */
  protected readonly prefix = computed(() => (this.replace() ? 'registry-replace' : 'registry-new'));
  private readonly replaced = computed(() => this.replace()?.registry ?? '');
  private readonly model = linkedSignal({
    // Nur der Name zählt: neu geladene Listen verwerfen keine Eingabe.
    source: this.replaced,
    computation: (registry) => ({ registry, username: untracked(this.replace)?.username ?? '' }),
  });
  protected readonly f = form(this.model, (p) => {
    validate(p.registry, ({ value }) => {
      if (this.replaced()) return undefined;
      const name = value();
      const issue = name ? registryIssue(name) : '';
      if (!name) return { kind: 'required', message: 'form.required' };
      if (issue === 'hub') return { kind: issue, message: 'settings.registries.error.registry.hub' };
      if (issue) return { kind: issue, message: 'settings.registries.error.registry.format' };
      return this.existing().includes(name)
        ? { kind: 'exists', message: 'settings.registries.error.registry.exists' } : undefined;
    });
    validate(p.username, ({ value }) => {
      if (!value()) return { kind: 'required', message: 'form.required' };
      const issue = usernameIssue(value());
      if (issue === 'token') return { kind: issue, message: 'settings.registries.error.username.token' };
      return issue ? { kind: issue, message: 'settings.registries.error.username.format' } : undefined;
    });
  });
  protected readonly registryName = computed(() => this.model().registry);
  protected readonly showErrors = showFieldErrors;
  /** i18n-Schlüssel zum Token-Feld; nie der Wert. */
  protected readonly tokenError = signal('');
  protected readonly error = signal('');
  protected readonly busy = signal(false);
  protected readonly retry = createCountdown();
  private readonly token = viewChild.required<ElementRef<HTMLInputElement>>('token');

  constructor() {
    afterNextRender(() => {
      if (this.replace()) this.token().nativeElement.focus();
    });
  }

  protected async submit(event: Event) {
    event.preventDefault();
    if (this.busy() || this.retry.seconds() > 0) return;
    const input = this.token().nativeElement;
    const token = input.value;
    input.value = '';
    this.error.set('');
    this.f.registry().markAsTouched();
    this.f.username().markAsTouched();
    const { registry, username } = this.model();
    this.tokenError.set(isRegistryToken(token) ? '' : 'settings.registries.error.token.format');
    if (this.f().invalid() || this.tokenError()) return;
    if (username === token) {
      this.error.set(this.locale.t('settings.registries.error.username.token'));
      return;
    }
    this.busy.set(true);
    try {
      const result = await this.api.set(registry, username, token);
      if (this.destroyRef.destroyed) return;
      if (!this.replace()) this.f().reset({ registry: '', username: '' });
      this.saved.emit(result);
    } catch (error) {
      if (this.destroyRef.destroyed) return;
      this.error.set(this.locale.errorText(error));
      const seconds = retryAfterSeconds(error);
      if (seconds !== null) this.retry.start(seconds);
    } finally {
      this.busy.set(false);
    }
  }
}
