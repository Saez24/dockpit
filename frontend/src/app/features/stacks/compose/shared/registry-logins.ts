import { Component, computed, inject, input } from '@angular/core';
import { RouterLink } from '@angular/router';
import { RegistryLogins } from '../../../../core/api/compose';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { SafeText } from '../../../../shared/safe-text/safe-text';

/** Ob es etwas anzuzeigen gibt. Ohne Eintrag bleibt es still: „keine Anmeldung nötig“ wäre nicht belegt. */
export const hasRegistryLogins = (l: RegistryLogins): boolean =>
  l.used.length > 0 || l.skipped.length > 0 || l.storeUnreadable;

const REASONS: ReadonlySet<string> = new Set(['mirror', 'insecure', 'paused', 'unavailable']);

/** `check.registryLogins`: benutzte und weggelassene Anmeldungen (nur Anzeige, Spec §4). */
@Component({
  selector: 'app-compose-registry-logins',
  imports: [RouterLink, SafeText],
  styles: `
    h3 { margin: var(--space-3) 0 var(--space-1); font-size: var(--ed-h3, 1rem); }
    ul { margin: 0; padding: 0; list-style: none; }
    p { margin: var(--space-1) 0; }
    .warn { color: var(--warn); }
    a { display: inline-flex; align-items: center; min-block-size: var(--ed-ctl, 44px); color: var(--accent); }
  `,
  template: `
    @if (visible()) {
      <section data-registry-logins [attr.aria-label]="locale.t('compose.registryLogins.title')">
        <h3>{{ locale.t('compose.registryLogins.title') }}</h3>
        <ul>
          @if (logins().used.length) {
            <li data-used><span aria-hidden="true">✓ </span><app-safe-text [note]="false"
              [text]="locale.format('compose.registryLogins.used', { names: logins().used.join(', ') })" /></li>
          }
          @for (s of logins().skipped; track s.registry) {
            <li class="warn" data-skipped><span aria-hidden="true">▲ </span><app-safe-text [note]="false"
              [text]="locale.format('compose.registryLogins.skipped', { registry: s.registry })" /> {{ reason(s.reason) }}</li>
          }
        </ul>
        @if (logins().storeUnreadable) {
          <p class="warn" data-unreadable><span aria-hidden="true">▲ </span>{{ locale.t('compose.registryLogins.storeUnreadable') }}</p>
        }
        @if (link()) { <a routerLink="/settings">{{ locale.t('compose.registryLogins.openSettings') }}</a> }
      </section>
    }`,
})
export class ComposeRegistryLogins {
  protected readonly locale = inject(LocaleService);
  readonly logins = input.required<RegistryLogins>();
  /** Im Dialog kein Link: er würde die Bestätigung verlassen. */
  readonly showLink = input(true);
  protected readonly visible = computed(() => hasRegistryLogins(this.logins()));
  protected readonly link = computed(() => this.showLink()
    && (this.logins().storeUnreadable || this.logins().skipped.some((s) => s.reason === 'paused')));

  protected reason(reason: string): string {
    return this.locale.t(`compose.registryLogins.reason.${REASONS.has(reason) ? reason : 'unknown'}`);
  }
}
