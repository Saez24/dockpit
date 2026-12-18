import { Component, inject, output } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { LocaleService } from '../../../core/i18n/locale.service';

/**
 * Verweis vom Befund `env_file_outside_project` auf den Bereich „Secrets-Ordner“ samt der Grenze aus
 * SF-1 (stack-folders.md §1, §12).
 */
@Component({
  selector: 'app-env-file-hint',
  imports: [MatButton],
  template: `
    <p>{{ locale.t('secretFolders.envFile.limit') }}</p>
    <pre>env_file:
  - path: ../secrets/app.env
    format: raw</pre>
    <p>{{ locale.t('secretFolders.envFile.other') }}</p>
    <button matButton="outlined" type="button" data-action="secret-folders" (click)="show.emit()">
      {{ locale.t('secretFolders.envFile.action') }}
    </button>
  `,
  styles: `
    :host { display: block; margin-block: var(--space-2); }
    p { margin-block: var(--space-1); }
    pre { margin: var(--space-1) 0; padding: var(--space-2); overflow-x: auto; border: 1px solid var(--border); border-radius: var(--r-sm); font-family: var(--font-mono); font-size: .8rem; }
  `,
})
export class EnvFileHint {
  protected readonly locale = inject(LocaleService);
  readonly show = output<void>();
}
