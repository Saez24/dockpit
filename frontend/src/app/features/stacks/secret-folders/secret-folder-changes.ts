import { Component, inject, input } from '@angular/core';
import { SecretFolderChange } from '../../../core/api/secret-folder';
import { LocaleService } from '../../../core/i18n/locale.service';
import { secretFolderPlace } from './secret-folder-place';

/** Änderungen alt → neu, für Vorschau, Bestätigung und Ergebnis. */
@Component({
  selector: 'app-secret-folder-changes',
  template: `
    <ul role="list">
      @for (change of changes(); track $index) {
        <li data-change>
          <span class="mono">{{ place(change.entry) }}</span>
          <span>{{ locale.format(changeKey(change.op), { from: change.from, to: change.to }) }}</span>
        </li>
      }
    </ul>
  `,
  styles: `
    ul { margin: 0 0 var(--space-2); padding: 0; list-style: none; }
    li { display: flex; flex-wrap: wrap; column-gap: var(--space-3); padding-block: 2px; }
    .mono { font-family: var(--font-mono); overflow-wrap: anywhere; min-inline-size: 0; }
  `,
})
export class SecretFolderChanges {
  protected readonly locale = inject(LocaleService);
  readonly changes = input.required<SecretFolderChange[]>();
  readonly home = input.required<string>();

  protected changeKey(op: SecretFolderChange['op']): string {
    return `secretFolders.change.${op}`;
  }

  protected place(entry: string): string {
    return secretFolderPlace(entry, this.home(), this.locale);
  }
}
