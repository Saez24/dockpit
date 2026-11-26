import { HttpErrorResponse } from '@angular/common/http';
import { Component, DestroyRef, Injector, inject, signal } from '@angular/core';
import { FormField, form, required, submit } from '@angular/forms/signals';
import { MatDialog, MatDialogActions, MatDialogContent, MatDialogTitle } from '@angular/material/dialog';
import { isApiError } from '../../core/api/api-error';
import { retryAfterSeconds } from '../../core/api/retry-after';
import { AuthService } from '../../core/auth/auth.service';
import { ElevateDialogHandle } from '../../core/auth/elevate-dialog-loader';
import { LocaleService } from '../../core/i18n/locale.service';
import { FieldErrors, showFieldErrors } from '../../shared/field-errors/field-errors';

/** Inaktivitätsfrist des Verwaltungszugriffs laut docs/API.md (jede Aktion verlängert um 15 min). */
const ELEVATION_IDLE_MINUTES = 15;

/** 401 `invalid_credentials` beim Erhöhen: nur über den Code erkennen, nie über Texte. */
function isInvalidCredentials(e: unknown): boolean {
  return e instanceof HttpErrorResponse && e.status === 401 && isApiError(e.error) && e.error.error === 'invalid_credentials';
}

/**
 * Öffnet den Passwort-Dialog. Wird nur über den lazy Chunk (`ELEVATE_DIALOG_LOADER`) aus
 * AuthService aufgerufen – AuthService bleibt alleiniger Besitzer des Ergebnis-Promise.
 */
export function openElevateDialog(injector: Injector): ElevateDialogHandle {
  return injector.get(MatDialog).open<ElevateDialog, void, boolean>(ElevateDialog, {
    ariaDescribedBy: 'el-desc',
    autoFocus: 'input[type=password]',
    restoreFocus: true,
    width: 'min(420px, 92vw)',
    panelClass: 'app-dialog',
  });
}

@Component({
  selector: 'app-elevate-dialog',
  imports: [FormField, FieldErrors, MatDialogTitle, MatDialogContent, MatDialogActions],
  styles: `
    input { width: 100%; margin: .5rem 0 1rem; padding: .6rem; background: var(--bg); color: var(--text); border: 1px solid var(--border); border-radius: 6px; }
    input[aria-invalid=true] { border-color: var(--bad); }`,
  template: `
    <h2 mat-dialog-title>{{ locale.t('elevate.title') }}</h2>
    <form novalidate (submit)="onSubmit($event)">
      <mat-dialog-content>
        <p class="muted" id="el-desc">{{ locale.format('elevate.body', { name: auth.user() ?? '' }) }}
          {{ locale.format('elevate.expiry', { minutes: idleMinutes }) }}</p>
        <input type="password" [formField]="f.password" autocomplete="current-password"
          [placeholder]="locale.t('elevate.password')" [attr.aria-label]="locale.t('elevate.password')"
          [attr.aria-invalid]="invalid(f.password) || !!error()"
          [attr.aria-describedby]="error() ? 'el-err' : invalid(f.password) ? 'el-pw-err' : null" />
        <app-field-errors [field]="f.password" errorId="el-pw-err" />
        <div role="alert">@if (error()) { <p class="err" id="el-err">{{ error() }}</p> }</div>
        @if (lock.seconds() > 0) {
          <p class="muted" aria-live="off">{{ locale.format('common.retryIn', { seconds: lock.seconds() }) }}</p>
        }
      </mat-dialog-content>
      <mat-dialog-actions align="end">
        <button type="button" (click)="cancel()">{{ locale.t('common.cancel') }}</button>
        <button type="submit" [disabled]="f().submitting() || lock.seconds() > 0">{{ locale.t('elevate.submit') }}</button>
      </mat-dialog-actions>
    </form>`,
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
  /** Sperre liegt in AuthService und überdauert Schließen/Öffnen (gilt serverseitig ohnehin). */
  protected readonly lock = this.auth.elevateLock;
  protected readonly invalid = showFieldErrors;

  constructor() {
    // Passwort nie über das Schließen hinaus im Speicher halten (auch bei Escape/Hintergrund).
    inject(DestroyRef).onDestroy(() => this.clearPassword());
  }

  protected async onSubmit(event: Event) {
    event.preventDefault();
    if (this.lock.seconds() > 0) return;
    await submit(this.f, async () => {
      this.error.set('');
      try {
        await this.auth.elevate(this.model().password); // schließt den Dialog über AuthService
        this.clearPassword();
      } catch (e) {
        this.clearPassword();
        const wait = retryAfterSeconds(e);
        if (wait !== null) this.lock.start(wait);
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
    this.auth.closeDialog(false); // Escape/Hintergrund: MatDialog meldet `undefined` → AuthService wertet false
  }

  private clearPassword() {
    this.model.set({ password: '' });
    this.f.password().reset();
  }
}
