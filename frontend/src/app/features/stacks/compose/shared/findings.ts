import { Component, computed, inject, input, output, signal } from '@angular/core';
import { MatButton } from '@angular/material/button';
import { Finding } from '../../../../core/api/compose';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { SafeText } from '../../../../shared/safe-text/safe-text';
import { findingText } from './compose-texts';

/** Befunde der Prüfung samt Ausgabe von Compose. Alles nur als Text. */
@Component({
  selector: 'app-compose-findings',
  imports: [MatButton, SafeText],
  styles: `
    :host { display: block; margin-bottom: var(--space-4); padding: var(--space-3); border: 1px solid var(--bad); border-radius: var(--r-md); }
    h3 { margin: 0 0 var(--space-2); font-size: var(--ed-h3); color: var(--bad); }
    ul { margin: 0; padding: 0; list-style: none; }
    li { padding-block: var(--space-2); }
    li + li { border-top: 1px solid var(--border); }
    p { margin: 0 0 var(--space-1); font-size: inherit; }
    .where { font-family: var(--font-mono); color: var(--muted); }
    pre {
      max-block-size: min(240px, 40dvh); overflow: auto; margin: var(--space-2) 0 0; padding: var(--space-3);
      background: var(--bg); border: 1px solid var(--border); border-radius: var(--r-md);
      font: var(--ed-mono)/var(--ed-mono-lh) var(--font-mono); white-space: pre-wrap; overflow-wrap: anywhere;
    }
    summary { min-block-size: var(--ed-ctl); display: list-item; align-content: center; cursor: pointer; }
    @media (forced-colors: active) { :host { border-color: CanvasText; } }
  `,
  host: { 'data-findings': '' },
  template: `
    <h3 id="compose-findings-title" tabindex="-1">{{ locale.t('compose.editor.findings.title') }}</h3>
    <p data-intro>{{ locale.t(intro() || 'compose.editor.findings.blocking') }}</p>
    <ul>
      @for (f of findings(); track $index) {
        <li>
          @if (f.line) {
            <button matButton="outlined" type="button" data-action="goto" (click)="goto.emit(f.line)">
              {{ locale.format('compose.text.truncatedLine', { line: f.line }) }}
            </button>
          }
          @if (f.service || f.key) {
            <p class="where"><app-safe-text [text]="where(f)" /></p>
          }
          <p><app-safe-text [text]="text(f)" /></p>
          @if (f.command) {
            <pre><app-safe-text [text]="f.command" /></pre>
            <button matButton="outlined" type="button" data-action="copy" (click)="copy(f.command)">{{ locale.t('compose.page.copy') }}</button>
          }
        </li>
      }
    </ul>
    <div role="status">@if (copied(); as key) { <p>{{ locale.t(key) }}</p> }</div>
    @if (output()) {
      <details [open]="configFailed()">
        <summary>{{ locale.t('compose.page.output') }}</summary>
        <pre tabindex="0"><app-safe-text [text]="output()" /></pre>
      </details>
    }
  `,
})
export class ComposeFindings {
  protected readonly locale = inject(LocaleService);
  readonly findings = input.required<Finding[]>();
  readonly output = input('');
  /** i18n-Key, wenn die Befunde nicht vom Bereitstellen stammen (Starten). */
  readonly intro = input('');
  readonly goto = output<number>();
  protected readonly copied = signal('');
  protected readonly configFailed = computed(() => this.findings().some((f) => f.code === 'config_failed'));

  protected text(f: Finding): string {
    return findingText(this.locale, f);
  }

  protected where(f: Finding): string {
    return [f.service, f.key].filter(Boolean).join(' · ');
  }

  protected async copy(command: string) {
    try {
      await navigator.clipboard.writeText(command);
      this.copied.set('compose.page.copied');
    } catch {
      this.copied.set('compose.page.copyFailed');
    }
  }
}
