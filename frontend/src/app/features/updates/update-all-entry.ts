import { Component, computed, effect, inject, input, signal, untracked } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { Router, RouterLink } from '@angular/router';
import { updateUnitCount } from '../../core/api/update-all';
import { UpdateAllService } from '../../core/api/update-all.service';
import { UpdateList } from '../../core/api/updates';
import { AuthService } from '../../core/auth/auth.service';
import { LocaleService } from '../../core/i18n/locale.service';

/**
 * Einstieg in „Alle aktualisieren“ (Container- und Stack-Liste): Knopf bei verfügbaren Updates und
 * der Weg zurück zu einem Lauf, der auch ohne die Seite weiterläuft.
 */
@Component({
  selector: 'app-update-all-entry',
  imports: [MatButton, RouterLink],
  styles: `
    :host { display: flex; flex-wrap: wrap; align-items: center; justify-content: flex-end; gap: var(--space-3); }
    p { margin: 0; }
    a { display: inline-flex; align-items: center; min-block-size: 44px; color: var(--accent); }
    button { min-block-size: 44px; border-radius: var(--r-md); }
    @media (pointer: fine) and (not (any-pointer: coarse)) { a, button { min-block-size: 32px; } }
  `,
  template: `
    @if (canElevate()) {
      <p role="status">@if (open()) { <span data-run-open>{{ locale.t('updateAll.runOpen') }}</span> }</p>
      <a routerLink="/updates" data-action="show-run">{{ locale.t('updateAll.showRun') }}</a>
      @if (count() > 0) {
        <button matButton="filled" type="button" data-action="update-all" aria-describedby="update-all-hint"
          [attr.aria-label]="locale.format(count() === 1 ? 'updateAll.buttonAria.one' : 'updateAll.buttonAria.other', { n: count() })"
          (click)="start()">{{ locale.format('updateAll.button', { n: count() }) }}</button>
        <span class="visually-hidden" id="update-all-hint">{{ locale.t('updateAll.buttonHint') }}</span>
      }
    }
  `,
})
export class UpdateAllEntry {
  private readonly api = inject(UpdateAllService);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  protected readonly locale = inject(LocaleService);
  protected readonly canElevate = this.auth.canElevate;

  readonly list = input<UpdateList | undefined>();
  protected readonly count = computed(() => updateUnitCount(this.list()));
  protected readonly open = signal(false);
  private checked = false;

  constructor() {
    // Einmal, und nur mit schon bestehendem Verwaltungszugriff.
    effect(() => {
      if (this.checked || !this.auth.elevated()) return;
      this.checked = true;
      untracked(() => void this.check());
    });
  }

  protected async start(): Promise<void> {
    if (!(await this.auth.requestElevation())) return;
    this.api.requestList();
    if (!(await this.router.navigate(['/updates']).catch(() => false))) this.api.requestList(false);
  }

  private async check(): Promise<void> {
    try {
      this.open.set((await this.api.status()).phase !== 'done');
    } catch {
      // Kein Lauf oder gerade nicht lesbar: kein Hinweis.
    }
  }
}
