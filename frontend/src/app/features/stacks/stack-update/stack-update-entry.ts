import { Component, computed, inject, input, output } from '@angular/core';
import { stackUpdateTargets } from '../../../core/api/stack-update';
import { AuthService } from '../../../core/auth/auth.service';
import { LocaleService } from '../../../core/i18n/locale.service';
import { injectUpdates } from '../../containers/update/update-state';
import { StackUpdateButton } from './stack-update-button';
import type { StackUpdateStarted } from './stack-update-dialog';
import { StackUpdateNotices } from './stack-update-notices';

/** Stack-Seite: Update-Status des bereitgestellten Stacks, Knopf und Hinweis. */
@Component({
  selector: 'app-stack-update-entry',
  imports: [StackUpdateButton, StackUpdateNotices],
  styles: `:host { display: block; }`,
  template: `
    <app-stack-update-notices [name]="name()" />
    @if (targets().length) {
      <p class="warn" data-update-available><span aria-hidden="true">↑ </span>{{ locale.t('updates.status.update_available') }}</p>
      @if (canElevate()) {
        <app-stack-update-button [name]="name()" [targets]="targets()" [draftDiffers]="draftDiffers()"
          [disabled]="disabled()" (started)="started.emit($event)" />
      }
    }
  `,
})
export class StackUpdateEntry {
  protected readonly locale = inject(LocaleService);
  protected readonly canElevate = inject(AuthService).canElevate;
  private readonly updates = injectUpdates();

  readonly name = input.required<string>();
  readonly draftDiffers = input(false);
  readonly disabled = input(false);
  readonly started = output<StackUpdateStarted>();

  protected readonly targets = computed(() => stackUpdateTargets(this.updates.data(), this.name()));
}
