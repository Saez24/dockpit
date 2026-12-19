import { Component, inject, Injector, input, output, signal } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { StackUpdateTarget } from '../../../core/api/stack-update';
import { LocaleService } from '../../../core/i18n/locale.service';
import type { StackUpdateStarted } from './stack-update-dialog';

/** „Aktualisieren …“ eines Stacks; der Aufrufer zeigt ihn nur mit verfügbarem Update. */
@Component({
  selector: 'app-stack-update-button',
  imports: [MatButton],
  styles: `:host { display: inline-block; } button { min-block-size: 44px; border-radius: 12px; }
    @media (pointer: fine) and (not (any-pointer: coarse)) { button { min-block-size: 32px; } }`,
  template: `
    <button matButton="outlined" type="button" data-action="stack-update" [disabled]="disabled() || opening()"
      [attr.aria-label]="locale.format('updates.updateFor', { name: name() })" (click)="open()">{{ locale.t('updates.update') }}</button>
    <div role="alert">@if (error()) { <p class="err">{{ error() }}</p> }</div>
  `,
})
export class StackUpdateButton {
  protected readonly locale = inject(LocaleService);
  private readonly injector = inject(Injector);

  readonly name = input.required<string>();
  readonly targets = input.required<StackUpdateTarget[]>();
  readonly draftDiffers = input(false);
  readonly disabled = input(false);
  readonly started = output<StackUpdateStarted>();

  protected readonly opening = signal(false);
  protected readonly error = signal('');

  protected async open() {
    if (this.opening()) return;
    this.opening.set(true);
    this.error.set('');
    try {
      const { openStackUpdateDialog } = await import('./stack-update-dialog');
      const result = await openStackUpdateDialog(this.injector,
        { name: this.name(), targets: this.targets(), draftDiffers: this.draftDiffers() });
      if (result) this.started.emit(result);
    } catch (error) {
      this.error.set(this.locale.errorText(error));
    } finally {
      this.opening.set(false);
    }
  }
}
