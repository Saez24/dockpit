import { Component, computed, inject, input, output } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { Warning } from '../../../../core/api/compose';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { LayerChangesList } from '../../../containers/update/layer-changes';
import { SafeText } from '../../../../shared/safe-text/safe-text';
import { isTruncated, sortWarnings, warningList, warningText, warningValue } from './compose-texts';

/** Warnungen: hoch vor normal, neu vor alt; gekürzte Werte werden als gekürzt markiert (B2-5). */
@Component({
  selector: 'app-compose-warnings',
  imports: [LayerChangesList, MatButton, SafeText],
  styles: `
    :host { display: block; }
    ul { margin: 0; padding: 0; list-style: none; }
    li { padding-block: var(--space-2); }
    li + li { border-top: 1px solid var(--border); }
    .items { max-block-size: 10rem; overflow: auto; font-family: var(--font-mono); }
    .items li { padding-block: 0; border-top: 0; }
    p { margin: 0 0 var(--space-1); font-size: inherit; }
    .level { font-weight: 600; margin-inline-end: var(--space-2); }
    .high { color: var(--warn); }
    .where { font-family: var(--font-mono); color: var(--muted); }
    .mark { padding: 0 var(--space-2); border: 1px solid var(--field-outline); border-radius: var(--r-sm); margin-inline-start: var(--space-2); }
    pre {
      margin: 0; padding: var(--space-2) var(--space-3); background: var(--bg); border: 1px solid var(--border);
      border-radius: var(--r-sm); font-family: var(--font-mono); white-space: pre-wrap; overflow-wrap: anywhere;
      max-block-size: 12rem; overflow: auto;
    }
    .cut { border: 1px solid var(--warn); border-radius: var(--r-sm); padding: var(--space-1) var(--space-2); color: var(--warn); margin-top: var(--space-1); }
  `,
  template: `
    <ul>
      @for (w of rows(); track $index) {
        <li [attr.data-warning]="w.warning.code">
          <p>
            <span class="level" [class.high]="w.warning.level === 'high'">
              @if (w.warning.level === 'high') { <span aria-hidden="true">▲ </span> }{{ locale.t(w.warning.level === 'high' ? 'compose.warning.level.high' : 'compose.warning.level.normal') }}
            </span>
            <app-safe-text [text]="w.text" [note]="false" />
            @if (w.warning.new) { <span class="mark">{{ locale.t('compose.warning.new') }}</span> }
          </p>
          @if (w.where) { <p class="where"><app-safe-text [text]="w.where" /></p> }
          @if (w.warning.changes; as changes) {
            <app-layer-changes [changes]="changes" />
          } @else if (w.list; as list) {
            @if (list.items.length) {
              <ul class="items" data-items>
                @for (item of list.items; track $index) { <li><app-safe-text [text]="item" [note]="false" /></li> }
              </ul>
            }
            @for (note of list.notes; track $index) { <p data-note>{{ note }}</p> }
          } @else {
            <pre><app-safe-text [text]="w.value" /></pre>
          }
          @if (w.cut) {
            <p class="cut" data-truncated>
              {{ locale.t('compose.text.truncated') }}
              @if (w.warning.line && lineLinks()) {
                <button matButton type="button" data-action="goto" (click)="goto.emit(w.warning.line)">
                  {{ locale.format('compose.text.truncatedLine', { line: w.warning.line }) }}
                </button>
              }
            </p>
          }
        </li>
      }
    </ul>
  `,
})
export class ComposeWarnings {
  protected readonly locale = inject(LocaleService);
  readonly warnings = input.required<Warning[]>();
  readonly goto = output<number>();
  /** Sprungknopf zur Zeile; aus, wo es keinen Editor gibt. */
  readonly lineLinks = input(true);
  protected readonly rows = computed(() => sortWarnings(this.warnings()).map((warning) => ({
    warning,
    text: warningText(this.locale, warning),
    value: warningValue(this.locale, warning),
    list: warningList(this.locale, warning),
    cut: isTruncated(warning.value),
    where: [warning.service, warning.key].filter(Boolean).join(' · '),
  })));
}
