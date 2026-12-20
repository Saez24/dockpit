import { Component, inject, input } from '@angular/core';
import type { StackPreview } from '../../../core/api/stack';
import { LocaleService } from '../../../core/i18n/locale.service';

/**
 * Was eine Vorschau auf dem Server liest und wohin relative Pfade zeigen (stack-env-folders.md §3.3,
 * §4). Nur Pfade, nie Inhalte; alle Werte als Text gebunden.
 */
@Component({
  selector: 'app-stack-preview-sources',
  template: `
    @let p = preview();
    @if (p.projectDirectory || p.envFiles?.length || p.relativeBinds?.length) {
      <h3>{{ locale.t('stacks.preview.sourcesHeading') }}</h3>
      @if (p.projectDirectory) {
        <p data-project-directory>{{ locale.format('stacks.preview.projectDirectory', { path: p.projectDirectory }) }}</p>
      }
      @if (p.envFiles?.length) {
        <h4>{{ locale.t('stacks.preview.envFiles') }}</h4>
        <ul data-env-files>
          @for (f of p.envFiles; track $index) {
            <li>
              <span class="mono">{{ f.service }}</span> · <span class="mono">{{ f.image }}</span><br />
              @let sourceKey = 'stacks.preview.envSource.' + f.source;
              <code>{{ f.path }}</code> ({{ locale.t(sourceKey) }})
            </li>
          }
        </ul>
        <p data-env-visible>{{ locale.t('stacks.preview.envVisible') }}</p>
      }
      @if (p.relativeBinds?.length) {
        <h4>{{ locale.t('stacks.preview.relativeBinds') }}</h4>
        <ul data-binds>
          @for (b of p.relativeBinds; track $index) {
            <li><span class="mono">{{ b.service }}</span>: <code>{{ b.path }}</code> → <code>{{ b.target }}</code></li>
          }
        </ul>
      }
    }
  `,
  styles: `
    :host { display: block; overflow-wrap: anywhere; }
    h3 { margin: var(--space-4) 0 var(--space-1); font-size: var(--ed-h3, 1rem); }
    h4 { margin: var(--space-2) 0 var(--space-1); font-size: var(--ed-h3, .95rem); font-weight: 600; }
    p { margin: 0 0 var(--space-2); }
    ul { margin: 0 0 var(--space-2); padding-inline-start: 1.1rem; }
    .mono, code { font-family: var(--font-mono); }
  `,
})
export class StackPreviewSources {
  protected readonly locale = inject(LocaleService);
  readonly preview = input.required<StackPreview>();
}
