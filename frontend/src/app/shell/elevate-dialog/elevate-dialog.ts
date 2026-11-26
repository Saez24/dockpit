import { HttpErrorResponse } from '@angular/common/http';
import { Component, ElementRef, effect, inject, signal, untracked, viewChild } from '@angular/core';
import { FormField, form, required, submit } from '@angular/forms/signals';
import { isApiError } from '../../core/api/api-error';
import { createCountdown, retryAfterSeconds } from '../../core/api/retry-after';
import { AuthService } from '../../core/auth/auth.service';
import { LocaleService } from '../../core/i18n/locale.service';
import { FieldErrors, showFieldErrors } from '../../shared/field-errors/field-errors';

/** Inaktivitätsfrist des Verwaltungszugriffs laut docs/API.md (jede Aktion verlängert um 15 min). */
const ELEVATION_IDLE_MINUTES = 15;

/** 401 `invalid_credentials` beim Erhöhen: nur über den Code erkennen, nie über Texte. */
function isInvalidCredentials(e: unknown): boolean {
  return e instanceof HttpErrorResponse && e.status === 401 && isApiError(e.error) && e.error.error === 'invalid_credentials';
}

@Component({
  selector: 'app-elevate-dialog',
  imports: [FormField, FieldErrors],
  styles: `
    .backdrop { position: fixed; inset: 0; background: rgba(0,0,0,.6); display: grid; place-items: center; z-index: 10; }
    .box { width: min(420px, 92vw); } input { width: 100%; margin: .5rem 0 1rem; padding: .6rem; background: var(--bg); color: var(--text); border: 1px solid var(--border); border-radius: 6px; }
    input[aria-invalid=true] { border-color: var(--bad); }
    .row { display: flex; gap: .5rem; justify-content: flex-end; }`,
  template: `
    @if (auth.dialogOpen()) {
      <div class="backdrop" (click)="cancel()">
        <form class="box card" role="dialog" aria-modal="true" aria-labelledby="el-t" novalidate
          (click)="$event.stopPropagation()" (submit)="onSubmit($event)" (keydown.escape)="cancel()">
          <h2 id="el-t">{{ locale.t('elevate.title') }}</h2>
          <p class="muted">{{ locale.format('elevate.body', { name: auth.user() ?? '' }) }}
            {{ locale.format('elevate.expiry', { minutes: idleMinutes }) }}</p>
          <input #pw type="password" [formField]="f.password" autocomplete="current-password"
            [placeholder]="locale.t('elevate.password')" [attr.aria-label]="locale.t('elevate.password')"
            [attr.aria-invalid]="invalid(f.password) || !!error()"
            [attr.aria-describedby]="error() ? 'el-err' : invalid(f.password) ? 'el-pw-err' : null" />
          <app-field-errors [field]="f.password" errorId="el-pw-err" />
          <div role="alert">@if (error()) { <p class="err" id="el-err">{{ error() }}</p> }</div>
          @if (countdown.seconds() > 0) {
            <p class="muted" aria-live="off">{{ locale.format('common.retryIn', { seconds: countdown.seconds() }) }}</p>
          }
          <div class="row">
            <button type="button" (click)="cancel()">{{ locale.t('common.cancel') }}</button>
            <button type="submit" [disabled]="f().submitting() || countdown.seconds() > 0">{{ locale.t('elevate.submit') }}</button>
          </div>
        </form>
      </div>
    }`,
})
export class ElevateDialog {
  protected readonly auth = inject(AuthService);
  protected readonly locale = inject(LocaleService);
  protected readonly idleMinutes = ELEVATION_IDLE_MINUTES;

  private readonly model = signal({ password: '' });
  protected readonly f = form(this.model, (p) => {
    required(p.password, { message: 'form.required' });
  });
  protected readonly error = signal('');
  /** Läuft über Schließen/Öffnen weiter: die Sperre gilt serverseitig ohnehin. */
  protected readonly countdown = createCountdown();
  protected readonly invalid = showFieldErrors;
  private readonly pw = viewChild<ElementRef<HTMLInputElement>>('pw');

  constructor() {
    effect(() => {
      if (this.auth.dialogOpen()) {
        untracked(() => { this.clearPassword(); this.error.set(''); });
        setTimeout(() => this.pw()?.nativeElement.focus());
      }
    });
  }

  protected async onSubmit(event: Event) {
    event.preventDefault();
    if (this.countdown.seconds() > 0) return;
    await submit(this.f, async () => {
      this.error.set('');
      try {
        await this.auth.elevate(this.model().password);
        this.clearPassword();
      } catch (e) {
        this.clearPassword();
        const wait = retryAfterSeconds(e);
        if (wait !== null) this.countdown.start(wait);
        this.error.set(
          wait !== null ? this.locale.t('errors.rate_limited')
            : isInvalidCredentials(e) ? this.locale.t('elevate.invalidPassword')
              : this.locale.errorText(e),
        );
      }
    });
  }

  protected cancel() {
    this.clearPassword();
    this.error.set('');
    this.auth.closeDialog(false);
  }

  private clearPassword() {
    this.model.set({ password: '' });
    this.f.password().reset();
  }
}
