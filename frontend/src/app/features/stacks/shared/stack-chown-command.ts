import { Component, inject, input } from '@angular/core';
import type { StackPreviewFolder } from '../../../core/api/stack';
import { LocaleService } from '../../../core/i18n/locale.service';
import { SecretFolderCommand } from '../secret-folders/secret-folder-command';

/** Besitzerwechsel eines neuen Ordners: Warnung zu Host-Konto/-Gruppe und Befehl zum Kopieren. */
@Component({
  selector: 'app-stack-chown-command',
  imports: [SecretFolderCommand],
  template: `
    @let f = folder();
    @if (f.chownAccount) {
      <p class="warn" data-chown-account><span aria-hidden="true">! </span>{{ locale.format('stacks.chown.account', { account: f.chownAccount }) }}</p>
    }
    @if (f.chownGroup) {
      <p class="warn" data-chown-group><span aria-hidden="true">! </span>{{ locale.format('stacks.chown.group', { group: f.chownGroup }) }}</p>
    }
    <app-secret-folder-command [command]="f.chownCommand ?? ''" [entry]="f.path" />
  `,
  styles: `
    :host { display: block; overflow-wrap: anywhere; }
    p { margin: 0 0 var(--space-1); }
    .warn { color: var(--warn); }
  `,
})
export class StackChownCommand {
  protected readonly locale = inject(LocaleService);
  readonly folder = input.required<StackPreviewFolder>();
}
