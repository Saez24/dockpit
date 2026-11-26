import { Component, ElementRef, effect, inject, signal, viewChild } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { AuthService } from '../../core/auth/auth.service';
import { LocaleService } from '../../core/i18n/locale.service';

/** Inaktivitätsfrist des Verwaltungszugriffs laut docs/API.md (jede Aktion verlängert um 15 min). */
const ELEVATION_IDLE_MINUTES = 15;

@Component({
  selector: 'app-elevate-dialog',
  imports: [FormsModule],
  styles: `
    .backdrop { position: fixed; inset: 0; background: rgba(0,0,0,.6); display: grid; place-items: center; z-index: 10; }
    .box { width: min(420px, 92vw); } input { width: 100%; margin: .5rem 0 1rem; padding: .6rem; background: var(--bg); color: var(--text); border: 1px solid var(--border); border-radius: 6px; }
    .row { display: flex; gap: .5rem; justify-content: flex-end; }`,
  template: `
    @if (auth.dialogOpen()) {
      <div class="backdrop" (click)="cancel()">
        <form class="box card" role="dialog" aria-modal="true" aria-labelledby="el-t" (click)="$event.stopPropagation()" (ngSubmit)="submit()" (keydown.escape)="cancel()">
          <h2 id="el-t">{{ locale.t('elevate.title') }}</h2>
          <p class="muted">{{ locale.format('elevate.body', { name: auth.user() ?? '' }) }}
            {{ locale.format('elevate.expiry', { minutes: idleMinutes }) }}</p>
          <input #pw name="pw" type="password" [(ngModel)]="password" autocomplete="current-password"
            [placeholder]="locale.t('elevate.password')" [attr.aria-label]="locale.t('elevate.password')" required />
          @if (error()) { <p class="err">{{ error() }}</p> }
          <div class="row">
            <button type="button" (click)="cancel()">{{ locale.t('common.cancel') }}</button>
            <button type="submit" [disabled]="busy()">{{ locale.t('elevate.submit') }}</button>
          </div>
        </form>
      </div>
    }`,
})
export class ElevateDialog {
  protected auth = inject(AuthService);
  protected readonly locale = inject(LocaleService);
  protected readonly idleMinutes = ELEVATION_IDLE_MINUTES;
  protected password = '';
  protected busy = signal(false);
  protected error = signal('');
  private pw = viewChild<ElementRef<HTMLInputElement>>('pw');

  constructor() {
    effect(() => {
      if (this.auth.dialogOpen()) {
        this.password = ''; this.error.set('');
        setTimeout(() => this.pw()?.nativeElement.focus());
      }
    });
  }

  protected async submit() {
    this.busy.set(true); this.error.set('');
    try {
      await this.auth.elevate(this.password);
      this.password = '';
    } catch (e) {
      this.error.set(this.locale.errorText(e));
    } finally { this.busy.set(false); }
  }

  protected cancel() { this.auth.closeDialog(false); }
}
