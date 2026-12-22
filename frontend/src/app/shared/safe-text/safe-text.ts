/**
 * Darstellung fremder Zeichenketten (B2-5, stack-compose-ui.md §6): Steuer- und Formatzeichen (Bidi,
 * Nullbreite, Zeilentrenner) werden durch eine sichtbare Marke `U+202E` **ersetzt**.
 */
import { Component, computed, inject, input } from '@angular/core';
import { LocaleService } from '../../core/i18n/locale.service';

export interface TextSegment {
  /** `true`: `value` ist die Marke eines unsichtbaren Zeichens. */
  hidden: boolean;
  value: string;
}

// Zeilenumbruch und Tab bleiben, alles andere aus Cc/Cf sowie U+2028/U+2029 wird markiert.
const HIDDEN = /(?![\n\t])[\p{Cc}\p{Cf}\u2028\u2029]/gu;

export const hasHiddenChars = (text: string): boolean => text.replace(/\r\n/g, '\n').search(HIDDEN) !== -1;

export function textSegments(text: string): TextSegment[] {
  const source = text.replace(/\r\n/g, '\n');
  const out: TextSegment[] = [];
  let last = 0;
  for (const match of source.matchAll(HIDDEN)) {
    if (match.index > last) out.push({ hidden: false, value: source.slice(last, match.index) });
    const code = match[0].codePointAt(0)!.toString(16).toUpperCase().padStart(4, '0');
    out.push({ hidden: true, value: `U+${code}` });
    last = match.index + match[0].length;
  }
  if (last < source.length) out.push({ hidden: false, value: source.slice(last) });
  return out;
}

@Component({
  selector: 'app-safe-text',
  styles: `
    :host { direction: ltr; unicode-bidi: isolate; white-space: pre-wrap; overflow-wrap: anywhere; }
    .ctl-chip {
      border: 1px solid var(--warn); border-radius: var(--r-sm); padding: 0 var(--space-1);
      font: 0.85em var(--font-mono); color: var(--warn);
    }
    .note { display: block; white-space: normal; color: var(--warn); font-size: 0.85em; }
    @media (forced-colors: active) { .ctl-chip { border-color: CanvasText; } }
  `,
  template: `@if (flagged()) { @if (note()) { <span class="note">{{ locale.t('compose.text.hidden') }}</span> } }@for (s of segments(); track $index) {@if (s.hidden) {<span class="ctl-chip">{{ s.value }}</span>} @else {<ng-container>{{ s.value }}</ng-container>}}`,
})
export class SafeText {
  protected readonly locale = inject(LocaleService);
  readonly text = input.required<string>();
  /** Hinweissatz über dem Wert; in Ausgabezeilen aus. */
  readonly note = input(true);
  protected readonly segments = computed(() => textSegments(this.text()));
  protected readonly flagged = computed(() => this.segments().some((s) => s.hidden));
}
