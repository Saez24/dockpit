import { DatePipe } from '@angular/common';
import { Component, computed, inject, input, output, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { UpdateService } from '../../../core/api/update.service';
import { availableUpdates, UpdateList } from '../../../core/api/updates';
import { AuthService } from '../../../core/auth/auth.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { checkErrorText } from './update-state';

/**
 * Leiste über der Container-Liste: Zusammenfassung, „Jetzt prüfen“ (O-4, nur mit
 * Verwaltungszugriff). Ist der Check aus, nur ein dezenter Hinweis.
 */
@Component({
  selector: 'app-update-bar',
  imports: [DatePipe, RouterLink],
  styles: `
    :host { display: block; }
    .row { display: flex; flex-wrap: wrap; align-items: center; gap: .5rem 1rem; margin-bottom: .75rem; }
    p { margin: 0; }
    a { display: inline-flex; align-items: center; min-block-size: 44px; color: var(--accent); }
    button { min-block-size: 44px; border-radius: 12px; }
    button[aria-disabled='true'] { opacity: .5; cursor: default; }
    @media (pointer: fine) and (not (any-pointer: coarse)) { button { min-block-size: 32px; } }
  `,
  template: `
    <!-- Alter Stand bleibt stehen, der Ladefehler wird trotzdem genannt. -->
    <div role="status">@if (failed() && data()) { <p class="muted row" data-load-failed>{{ locale.t('updates.loadFailed') }}</p> }</div>
    @if (data(); as list) {
      @if (!list.enabled) {
        <p class="muted row" data-updates-off>{{ locale.t(offKey()) }}
          @if (list.reason === 'registries_not_set') { <a routerLink="/settings">{{ locale.t('common.openSettings') }}</a> }
        </p>
      } @else {
        <div class="row">
          <p role="status" data-updates-summary>
            @if (list.running) { {{ locale.t('updates.running') }} }
            @else { {{ locale.format(available() === 1 ? 'updates.available.one' : 'updates.available.other', { n: available() }) }} }
          </p>
          @if (list.lastRunAt) {
            <p class="muted">{{ locale.format('updates.lastRun', { time: (list.lastRunAt | date: 'dd.MM.yyyy HH:mm') ?? '' }) }}</p>
          }
          @if (canElevate()) {
            <button type="button" data-action="check" [attr.aria-disabled]="list.running || busy()" (click)="check()">
              {{ locale.t('updates.checkNow') }}
            </button>
          }
        </div>
      }
    } @else if (failed()) {
      <p class="muted row">{{ locale.t('updates.loadFailed') }}</p>
    }
    <div role="alert">@if (error()) { <p class="err row">{{ error() }}</p> }</div>
  `,
})
export class UpdateBar {
  private readonly api = inject(UpdateService);
  protected readonly locale = inject(LocaleService);
  protected readonly canElevate = inject(AuthService).canElevate;

  readonly data = input<UpdateList | undefined>();
  readonly failed = input(false);
  /** Lauf angenommen (`202`). */
  readonly started = output<void>();

  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly available = computed(() => availableUpdates(this.data()).length);
  protected readonly offKey = computed(() => {
    const key = `updates.off.${this.data()?.reason}`;
    return this.locale.has(key) ? key : 'updates.off.unavailable';
  });

  protected async check() {
    // `aria-disabled` statt `disabled`: Der Fokus bleibt während des Laufs auf dem Knopf.
    if (this.busy() || this.data()?.running) return;
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.check();
      this.started.emit();
    } catch (e) {
      this.error.set(checkErrorText(this.locale, e));
    } finally {
      this.busy.set(false);
    }
  }

}
