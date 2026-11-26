import { Component, OnInit, inject, signal } from '@angular/core';
import { FormField, form, required, submit, validate } from '@angular/forms/signals';
import { Router } from '@angular/router';
import { createCountdown, retryAfterSeconds } from '../../core/api/retry-after';
import { SetupService } from '../../core/auth/setup.service';
import { LocaleService } from '../../core/i18n/locale.service';
import { FieldErrors, showFieldErrors } from '../../shared/field-errors/field-errors';

interface SetupModel {
  code: string;
  username: string;
  password: string;
  password2: string;
  sudo: boolean;
}

const EMPTY: SetupModel = { code: '', username: '', password: '', password2: '', sudo: true };

@Component({
  imports: [FormField, FieldErrors],
  styles: `.box { max-width: 460px; margin: 8vh auto; } label { display: block; } input:not([type=checkbox]) { width: 100%; margin: .25rem 0 1rem; padding: .6rem; background: var(--bg); color: var(--text); border: 1px solid var(--border); border-radius: 6px; } input[aria-invalid=true] { border-color: var(--bad); } button[type=submit] { width: 100%; padding: .6rem; } .chk { display: flex; gap: .6rem; align-items: flex-start; margin-bottom: 1rem; }`,
  template: `
    <form class="box card" [attr.aria-label]="locale.t('setup.ariaForm')" (submit)="onSubmit($event)" novalidate>
      <h2>{{ locale.t('setup.title') }}</h2>
      <p class="muted">{{ locale.t('setup.intro') }} {{ locale.t('setup.codeHint') }}
        <code>sudo dockpit-helper setup-info</code> {{ locale.t('setup.codeHintAlt') }}</p>
      <label for="setup-c">{{ locale.t('setup.code') }}</label>
      <input id="setup-c" [formField]="f.code" autocomplete="off" [placeholder]="locale.t('setup.codePlaceholder')"
        [attr.aria-invalid]="invalid(f.code)" [attr.aria-describedby]="invalid(f.code) ? 'setup-c-err' : null" />
      <app-field-errors [field]="f.code" errorId="setup-c-err" />
      <label for="setup-u">{{ locale.t('setup.username') }}</label>
      <input id="setup-u" [formField]="f.username" autocomplete="username"
        [attr.aria-invalid]="invalid(f.username)" [attr.aria-describedby]="invalid(f.username) ? 'setup-u-err' : null" />
      <app-field-errors [field]="f.username" errorId="setup-u-err" />
      <label for="setup-p">{{ locale.t('setup.password') }}</label>
      <input id="setup-p" type="password" [formField]="f.password" autocomplete="new-password"
        [attr.aria-invalid]="invalid(f.password)" [attr.aria-describedby]="invalid(f.password) ? 'setup-p-err' : null" />
      <app-field-errors [field]="f.password" errorId="setup-p-err" />
      <label for="setup-p2">{{ locale.t('setup.passwordRepeat') }}</label>
      <input id="setup-p2" type="password" [formField]="f.password2" autocomplete="new-password"
        [attr.aria-invalid]="invalid(f.password2)" [attr.aria-describedby]="invalid(f.password2) ? 'setup-p2-err' : null" />
      <app-field-errors [field]="f.password2" errorId="setup-p2-err" />
      <label class="chk"><input type="checkbox" [formField]="f.sudo" />
        <span>{{ locale.t('setup.sudoLabel') }}<br>
        <span class="muted">{{ locale.t('setup.sudoHelp') }} {{ locale.t('setup.sudoNote') }}</span></span></label>
      <div role="alert">@if (error()) { <p class="err">{{ error() }}</p> }</div>
      @if (countdown.seconds() > 0) {
        <p class="muted" aria-live="off">{{ locale.format('common.retryIn', { seconds: countdown.seconds() }) }}</p>
      }
      <button type="submit" [disabled]="f().submitting() || countdown.seconds() > 0">
        {{ locale.t(f().submitting() ? 'setup.submitBusy' : 'setup.submit') }}
      </button>
    </form>`,
})
export class Setup implements OnInit {
  protected readonly locale = inject(LocaleService);
  private readonly setup = inject(SetupService);
  private readonly router = inject(Router);

  private readonly model = signal<SetupModel>({ ...EMPTY });
  protected readonly f = form(this.model, (p) => {
    required(p.code, { message: 'form.required' });
    required(p.username, { message: 'form.required' });
    required(p.password, { message: 'form.required' });
    required(p.password2, { message: 'form.required' });
    validate(p.password2, ({ value, valueOf }) =>
      value() && value() !== valueOf(p.password)
        ? { kind: 'passwordsMismatch', message: 'setup.passwordsMismatch' }
        : null,
    );
  });
  protected readonly error = signal('');
  protected readonly countdown = createCountdown();
  protected readonly invalid = showFieldErrors;

  async ngOnInit() {
    try {
      if (!(await this.setup.needed())) void this.router.navigate(['/login']);
    } catch (e) { this.error.set(this.locale.errorText(e)); }
  }

  protected async onSubmit(event: Event) {
    event.preventDefault();
    if (this.countdown.seconds() > 0) return;
    await submit(this.f, async () => {
      this.error.set('');
      const { code, username, password, sudo } = this.model();
      try {
        await this.setup.create({ code, username, password, sudo });
        this.model.set({ ...EMPTY });
        this.f().reset();
        void this.router.navigate(['/login'], { queryParams: { setup: 'ok' } });
      } catch (e) {
        const wait = retryAfterSeconds(e);
        if (wait !== null) this.countdown.start(wait);
        this.error.set(wait !== null ? this.locale.t('errors.rate_limited') : this.locale.errorText(e));
      }
    });
  }
}
