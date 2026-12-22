import { Component, computed, inject, input, output } from '@angular/core';
import { ContainerUpdate } from '../../../core/api/updates';
import { LocaleService } from '../../../core/i18n/locale.service';

/**
 * Update-Status eines Containers (container-update.md §10). Immer als Text, nie nur per Farbe.
 * Nur bei eingeschaltetem Check verwenden.
 */
@Component({
  selector: 'app-update-status',
  styles: `
    :host { display: block; }
    p { margin: .2rem 0 0; }
    .available { color: var(--warn); font-weight: 600; }
    button { min-block-size: 44px; margin-top: .25rem; border-radius: 12px; }
    @media (pointer: fine) and (not (any-pointer: coarse)) { button { min-block-size: 32px; } }
  `,
  template: `
    <p [class.available]="status() === 'update_available'" [class.muted]="status() !== 'update_available'">
      @if (status() === 'update_available') { <span aria-hidden="true">↑ </span> }{{ locale.t(labelKey()) }}
    </p>
    @for (key of hintKeys(); track key) { <p class="muted">{{ locale.t(key) }}</p> }
    @if (canUpdate() && status() === 'update_available' && !update().stack && !update().compose) {
      <button type="button" data-action="update" [disabled]="busy()" (click)="updateRequested.emit()"
        [attr.aria-label]="locale.format('updates.updateFor', { name: update().name })">{{ locale.t('updates.update') }}</button>
    }
    @if (canAllow() && update().code === 'origin_unconfirmed' && update().ref) {
      <button type="button" data-action="allow" (click)="allow.emit()"
        [attr.aria-label]="locale.format('updates.allowFor', { name: update().name })">{{ locale.t('updates.allow') }}</button>
    }
  `,
})
export class UpdateStatusView {
  protected readonly locale = inject(LocaleService);
  readonly update = input.required<ContainerUpdate>();
  readonly canAllow = input(false);
  readonly allow = output<void>();
  /** „Aktualisieren“ anbieten (Verwaltungszugriff möglich, kein Compose-Container). */
  readonly canUpdate = input(false);
  readonly busy = input(false);
  readonly updateRequested = output<void>();

  protected readonly status = computed(() => this.update().status);
  protected readonly hintKeys = computed(() => this.update().hints.map((h) => `updates.hint.${h}`).filter((k) => this.locale.has(k)));

  /** `error` und `origin_unconfirmed` haben Texte je Code, alle anderen je Status. */
  protected readonly labelKey = computed(() => {
    const { status, code } = this.update();
    if (status === 'error' || (status === 'unknown' && code)) {
      const key = `updates.code.${code}`;
      return this.locale.has(key) ? key : 'updates.code.check_failed';
    }
    return `updates.status.${status}`;
  });
}
