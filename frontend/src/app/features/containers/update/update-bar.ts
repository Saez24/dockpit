import { DatePipe } from '@angular/common';
import { HttpErrorResponse } from '@angular/common/http';
import { Component, computed, inject, input, output, signal } from '@angular/core';
import { retryAfterSeconds } from '../../../core/api/retry-after';
import { UpdateService } from '../../../core/api/update.service';
import { availableUpdates, UpdateList } from '../../../core/api/updates';
import { AuthService } from '../../../core/auth/auth.service';
import { LocaleService } from '../../../core/i18n/locale.service';

/**
 * Leiste über der Container-Liste: Zusammenfassung, „Jetzt prüfen“ (O-4, nur mit
 * Verwaltungszugriff) und Zustimmung. Ist der Check aus, nur ein dezenter Hinweis.
 */
@Component({
  selector: 'app-update-bar',
  imports: [DatePipe],
  styles: `
    :host { display: block; }
    .row { display: flex; flex-wrap: wrap; align-items: center; gap: .5rem 1rem; margin-bottom: .75rem; }
    p { margin: 0; }
    button { min-block-size: 44px; border-radius: 12px; }
    button[aria-disabled='true'] { opacity: .5; cursor: default; }
    @media (pointer: fine) and (not (any-pointer: coarse)) { button { min-block-size: 32px; } }
  `,
  template: `
    <!-- Alter Stand bleibt stehen, der Ladefehler wird trotzdem genannt. -->
    <div role="status">@if (failed() && data()) { <p class="muted row" data-load-failed>{{ locale.t('updates.loadFailed') }}</p> }</div>
    @if (data(); as list) {
      @if (!list.enabled) {
        <p class="muted row" data-updates-off>{{ locale.t(offKey()) }}</p>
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
            @if (unconfirmed()) {
              <button type="button" data-action="allow-all" (click)="consent.emit()">{{ locale.t('updates.allow') }}</button>
            }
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
  readonly consent = output<void>();

  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly available = computed(() => availableUpdates(this.data()).length);
  protected readonly unconfirmed = computed(() => !!this.data()?.containers.some((c) => c.code === 'origin_unconfirmed' && c.ref));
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
      this.error.set(this.errorText(e));
    } finally {
      this.busy.set(false);
    }
  }

  private errorText(e: unknown): string {
    const seconds = retryAfterSeconds(e);
    if (seconds !== null && (e as HttpErrorResponse).error?.error === 'rate_limited') {
      return this.locale.format('updates.tooSoon', { minutes: Math.ceil(seconds / 60) });
    }
    return this.locale.errorText(e);
  }
}
