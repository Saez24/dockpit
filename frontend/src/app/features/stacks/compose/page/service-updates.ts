import { Component, computed, inject, input, output } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { isServiceName } from '../../../../core/api/compose';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { SafeText } from '../../../../shared/safe-text/safe-text';
import { injectUpdates } from '../../../containers/update/update-state';

/**
 * Dienste dieses Stacks mit verfügbarem Update, je mit „Aktualisieren“ (updates-registry-settings.md §9).
 * Ohne Update bleibt der Bereich weg. Der Aufrufer zeigt ihn nur, wenn er bereitstellen darf.
 */
@Component({
  selector: 'app-compose-service-updates',
  imports: [MatButton, SafeText],
  styles: `
    :host { display: block; }
    ul { margin: var(--space-2) 0 0; padding: 0; list-style: none; }
    li { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-1) var(--space-3); padding-block: var(--space-1); }
    li + li { border-top: 1px solid var(--border); }
    .name { font-family: var(--font-mono); min-inline-size: 10rem; overflow-wrap: anywhere; }
    .status { color: var(--warn); font-weight: 600; flex: 1; }
    button { min-block-size: 44px; border-radius: 12px; }
    @media (pointer: fine) and (not (any-pointer: coarse)) { button { min-block-size: 32px; } }
  `,
  template: `
    @if (services().length) {
      <ul data-service-updates [attr.aria-label]="locale.t('compose.services.listLabel')">
        @for (service of services(); track service) {
          <li>
            <app-safe-text class="name" [text]="service" [note]="false" />
            <span class="status"><span aria-hidden="true">↑ </span>{{ locale.t('updates.status.update_available') }}</span>
            <button matButton="outlined" type="button" data-action="service-update" disabledInteractive [disabled]="disabled()"
              [attr.aria-label]="locale.format('updates.updateService', { service: service, stack: name() })"
              (click)="request(service)">{{ locale.t('updates.update') }}</button>
          </li>
        }
      </ul>
    }
  `,
})
export class ComposeServiceUpdates {
  protected readonly locale = inject(LocaleService);
  private readonly updates = injectUpdates();

  readonly name = input.required<string>();
  readonly disabled = input(false);
  readonly update = output<string>();

  /** Je Dienst einmal (mehrere Replikate haben je einen Eintrag). */
  protected readonly services = computed(() => {
    const data = this.updates.data();
    const names = (data?.enabled ? data.containers : [])
      .filter((c) => c.compose && c.managed && c.stack === this.name() && c.status === 'update_available' && isServiceName(c.service))
      .map((c) => c.service);
    return [...new Set(names)].sort();
  });

  protected request(service: string) {
    // `disabledInteractive`: der Knopf bleibt klickbar.
    if (!this.disabled()) this.update.emit(service);
  }
}
