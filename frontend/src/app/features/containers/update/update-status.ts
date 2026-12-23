import { Component, computed, inject, input, output } from '@angular/core';
import { RouterLink } from '@angular/router';
import { isComposeName, isServiceName } from '../../../core/api/compose';
import { ContainerUpdate } from '../../../core/api/updates';
import { LocaleService } from '../../../core/i18n/locale.service';
import { needsLogin } from './update-errors';

/**
 * Update-Status eines Containers (container-update.md §10). Immer als Text, nie nur per Farbe.
 * Nur bei eingeschaltetem Check verwenden.
 */
@Component({
  selector: 'app-update-status',
  imports: [RouterLink],
  styles: `
    :host { display: block; }
    p { margin: .2rem 0 0; }
    a { display: inline-flex; align-items: center; min-block-size: 44px; color: var(--accent); }
    @media (pointer: fine) and (not (any-pointer: coarse)) { a { min-block-size: 24px; } }
    .available { color: var(--warn); font-weight: 600; }
    button { min-block-size: 44px; margin-top: .25rem; border-radius: 12px; }
    @media (pointer: fine) and (not (any-pointer: coarse)) { button { min-block-size: 32px; } }
  `,
  template: `
    <p [class.available]="status() === 'update_available'" [class.muted]="status() !== 'update_available'">
      @if (status() === 'update_available') { <span aria-hidden="true">↑ </span> }{{ locale.t(labelKey()) }}
    </p>
    @if (loginHelps()) { <a routerLink="/settings">{{ locale.t('common.openSettings') }}</a> }
    @if (!update().managed && status() !== 'unmanaged_compose') {
      <p class="muted" data-unmanaged>{{ locale.t('updates.unmanaged') }}</p>
    }
    @for (key of hintKeys(); track key) { <p class="muted">{{ locale.t(key) }}</p> }
    @if (canUpdate() && updatable()) {
      <button type="button" data-action="update" [disabled]="busy()" (click)="updateRequested.emit()"
        [attr.aria-label]="buttonLabel()">{{ locale.t('updates.update') }}</button>
    }
  `,
})
export class UpdateStatusView {
  protected readonly locale = inject(LocaleService);
  readonly update = input.required<ContainerUpdate>();
  /** „Aktualisieren“ anbieten (Verwaltungszugriff möglich, kein fremdes Compose-Projekt). */
  readonly canUpdate = input(false);
  readonly busy = input(false);
  readonly updateRequested = output<void>();

  protected readonly status = computed(() => this.update().status);
  /**
   * Wege mit Knopf (updates-registry-settings.md §6.1): Einzelcontainer und Dienst eines registrierten
   * Compose-Stacks. Alte Dockpit-Stacks haben in dieser Oberfläche keine Stack-Seite, also keinen Knopf.
   */
  protected readonly updatable = computed(() => {
    const u = this.update();
    if (u.status !== 'update_available' || !u.managed) return false;
    return u.compose ? isComposeName(u.stack) && isServiceName(u.service) : !u.stack;
  });
  protected readonly buttonLabel = computed(() => {
    const u = this.update();
    return u.compose
      ? this.locale.format('updates.updateService', { service: u.service, stack: u.stack })
      : this.locale.format('updates.updateFor', { name: u.name });
  });
  protected readonly loginHelps = computed(() => this.status() === 'error' && needsLogin(this.update().code));
  protected readonly hintKeys = computed(() => this.update().hints.map((h) => `updates.hint.${h}`).filter((k) => this.locale.has(k)));

  /** `error` hat Texte je Code, alle anderen Status je Status. */
  protected readonly labelKey = computed(() => {
    const { status, code } = this.update();
    if (status === 'error') {
      const key = `updates.code.${code}`;
      return this.locale.has(key) ? key : 'updates.code.check_failed';
    }
    return `updates.status.${status}`;
  });
}
