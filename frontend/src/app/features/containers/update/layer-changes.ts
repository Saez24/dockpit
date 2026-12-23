import { Component, inject, input } from '@angular/core';
import { LayerChanges } from '../../../core/api/container-update';
import { LocaleService } from '../../../core/i18n/locale.service';
import { SafeText } from '../../../shared/safe-text/safe-text';

/**
 * Dateiliste zur Warnung `writable_layer` (updates-registry-settings.md §6.2). Die Pfade bestimmt
 * der Container: nur als Text. Bei `complete: false` gibt es keine verlässliche Anzahl.
 */
@Component({
  selector: 'app-layer-changes',
  imports: [SafeText],
  styles: `
    :host { display: block; }
    p { margin: .3rem 0; }
    ul {
      margin: .3rem 0; padding: var(--space-2) var(--space-3); list-style: none; max-block-size: 10rem; overflow: auto;
      font-family: var(--font-mono); font-size: .85em; border: 1px solid var(--border); border-radius: var(--r-sm);
    }
  `,
  template: `
    @let c = changes();
    <p data-layer-summary>
      {{ c.complete ? locale.format('update.layer.total', { total: c.total }) : locale.t('update.layer.incomplete') }}
    </p>
    @if (c.paths.length) {
      <ul data-layer-paths tabindex="0" [attr.aria-label]="locale.t('update.layer.paths')">
        @for (path of c.paths; track $index) { <li><app-safe-text [text]="path" [note]="false" /></li> }
      </ul>
      @if (c.complete && c.total > c.paths.length) {
        <p class="muted" data-layer-shown>{{ locale.format('update.layer.shown', { shown: c.paths.length }) }}</p>
      }
    }
  `,
})
export class LayerChangesList {
  protected readonly locale = inject(LocaleService);
  readonly changes = input.required<LayerChanges>();
}
