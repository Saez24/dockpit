import { Component, computed, inject, input, signal } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { LocaleService } from '../../../core/i18n/locale.service';

/**
 * Ein Befehl zum Kopieren; Dockpit führt ihn nie aus. Die Warnung zu `sudo` bzw. `mv` folgt aus dem
 * Befehl selbst, nicht aus `warnings`: `secret_folder_blocked` liefert keine.
 */
@Component({
  selector: 'app-secret-folder-command',
  imports: [MatButton],
  template: `
    <div class="command">
      <code [id]="codeId">{{ command() }}</code>
      <button matButton="outlined" class="compact" type="button" data-action="copy" [attr.aria-describedby]="codeId"
        [attr.aria-label]="locale.format('secretFolders.command.copyFor', { entry: entry() })" (click)="copy()">
        {{ locale.t('secretFolders.command.copy') }}
      </button>
    </div>
    @if (warning(); as code) {
      <p class="warn" [attr.data-warning]="code"><span aria-hidden="true">⚠</span> {{ locale.t(warningKey(code)) }}</p>
    }
    <p role="status" class="muted">{{ copied() }}</p>
  `,
  styles: [`
    :host { display: block; }
    p { margin: 0 0 var(--space-1); }
    p:empty { margin: 0; }
    .command { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2); margin-block-end: var(--space-1); }
    code { flex: 1 1 16rem; min-inline-size: 0; font-family: var(--font-mono); overflow-wrap: anywhere; white-space: pre-wrap; user-select: all; }
    .warn { color: var(--warn); font-size: .85rem; }
  `, `@use './compact'; @include compact.buttons;`],
})
export class SecretFolderCommand {
  private static nextId = 0;
  /** Macht gleich benannte Kopierknöpfe über den Befehl unterscheidbar. */
  protected readonly codeId = `secret-command-${SecretFolderCommand.nextId++}`;
  protected readonly locale = inject(LocaleService);
  readonly command = input.required<string>();
  /** Wofür der Befehl ist, im Namen des Kopierknopfs. */
  readonly entry = input.required<string>();
  protected readonly warning = computed(() => {
    const command = this.command();
    if (command.startsWith('sudo ')) return 'sudo_chown';
    return command.startsWith('mv ') ? 'renamed_folder' : null;
  });
  protected readonly copied = signal('');

  protected warningKey(code: string): string {
    return `secretFolders.warning.${code}`;
  }

  protected async copy() {
    this.copied.set('');
    try {
      await navigator.clipboard.writeText(this.command());
      this.copied.set(this.locale.t('secretFolders.command.copied'));
    } catch {
      this.copied.set(this.locale.t('secretFolders.command.copyFailed'));
    }
  }
}
