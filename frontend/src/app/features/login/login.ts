import { Component, OnInit, inject, signal } from '@angular/core';
import { FormField, form, required, submit } from '@angular/forms/signals';
import { ActivatedRoute, Router } from '@angular/router';
import { createCountdown, retryAfterSeconds } from '../../core/api/retry-after';
import { AuthService } from '../../core/auth/auth.service';
import { SetupService } from '../../core/auth/setup.service';
import { LocaleService } from '../../core/i18n/locale.service';
import { FieldErrors, showFieldErrors } from '../../shared/field-errors/field-errors';

interface LoginModel {
  username: string;
  password: string;
}

@Component({
  imports: [FormField, FieldErrors],
  styles: `.box { max-width: 340px; margin: 12vh auto; } label { display: block; } input { width: 100%; margin: .25rem 0 1rem; padding: .6rem; background: var(--bg); color: var(--text); border: 1px solid var(--border); border-radius: 6px; } input[aria-invalid=true] { border-color: var(--bad); } button { width: 100%; padding: .6rem; }`,
  template: `
    <form class="box card" [attr.aria-label]="locale.t('login.ariaForm')" (submit)="onSubmit($event)" novalidate>
      <h2>{{ locale.t('login.title') }}</h2>
      <p class="muted">{{ locale.t('login.subtitle') }}</p>
      @if (created) { <p class="ok">{{ locale.t('login.setupDone') }}</p> }
      <label for="login-u">{{ locale.t('login.username') }}</label>
      <input id="login-u" [formField]="f.username" autocomplete="username" autofocus
        [attr.aria-invalid]="invalid(f.username)" [attr.aria-describedby]="invalid(f.username) ? 'login-u-err' : null" />
      <app-field-errors [field]="f.username" errorId="login-u-err" />
      <label for="login-p">{{ locale.t('login.password') }}</label>
      <input id="login-p" type="password" [formField]="f.password" autocomplete="current-password"
        [attr.aria-invalid]="invalid(f.password)" [attr.aria-describedby]="invalid(f.password) ? 'login-p-err' : null" />
      <app-field-errors [field]="f.password" errorId="login-p-err" />
      <div role="alert">@if (error()) { <p class="err">{{ error() }}</p> }</div>
      @if (countdown.seconds() > 0) {
        <p class="muted" aria-live="off">{{ locale.format('common.retryIn', { seconds: countdown.seconds() }) }}</p>
      }
      <button type="submit" [disabled]="f().submitting() || countdown.seconds() > 0">
        {{ locale.t(f().submitting() ? 'login.submitBusy' : 'login.submit') }}
      </button>
    </form>`,
})
export class Login implements OnInit {
  protected readonly locale = inject(LocaleService);
  private readonly auth = inject(AuthService);
  private readonly setup = inject(SetupService);
  private readonly router = inject(Router);
  protected readonly created = inject(ActivatedRoute).snapshot.queryParamMap.get('setup') === 'ok';

  private readonly model = signal<LoginModel>({ username: '', password: '' });
  protected readonly f = form(this.model, (p) => {
    required(p.username, { message: 'form.required' });
    required(p.password, { message: 'form.required' });
  });
  protected readonly error = signal('');
  protected readonly countdown = createCountdown();
  protected readonly invalid = showFieldErrors;

  async ngOnInit() {
    try { // Noch kein Administrator? Dann zur Ersteinrichtung.
      if (await this.setup.needed()) void this.router.navigate(['/setup']);
    } catch { /* Login trotzdem anzeigen */ }
  }

  protected async onSubmit(event: Event) {
    event.preventDefault();
    if (this.countdown.seconds() > 0) return;
    await submit(this.f, async () => {
      this.error.set('');
      const { username, password } = this.model();
      try {
        await this.auth.login(username, password);
        this.clearPassword();
        void this.router.navigateByUrl('/dashboard');
      } catch (e) {
        this.clearPassword();
        const wait = retryAfterSeconds(e);
        if (wait !== null) this.countdown.start(wait);
        this.error.set(wait !== null ? this.locale.t('errors.rate_limited') : this.locale.errorText(e));
      }
    });
  }

  private clearPassword() {
    this.model.update((m) => ({ ...m, password: '' }));
    this.f.password().reset();
  }
}
