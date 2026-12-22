import { Component, ElementRef, computed, inject, input, model, output, signal, viewChild } from '@angular/core';
import { COMPOSE_YAML_MAX_BYTES } from '../../../../core/api/compose';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { hasHiddenChars } from '../../../../shared/safe-text/safe-text';
import { Position, indentEdit, lineRange, positionAt } from './yaml-text';

const MODIFIERS: ReadonlySet<string> = new Set(['Shift', 'Control', 'Alt', 'Meta', 'AltGraph', 'CapsLock']);

/**
 * Textfeld für die Compose-Datei (stack-ui.md §5): Tab rückt ein, Esc-dann-Tab verlässt das Feld,
 * Strg/Cmd+S speichert. Kein YAML-Parser. Der Text lebt nur im Signal des Besitzers.
 */
@Component({
  selector: 'app-yaml-editor',
  styles: `
    :host { display: block; margin-bottom: var(--space-4); }
    .head { display: flex; flex-wrap: wrap; justify-content: space-between; gap: var(--space-1) var(--space-3); margin-bottom: var(--space-1); }
    label { font-weight: 500; }
    .status { font-size: var(--ed-hint); color: var(--muted); font-variant-numeric: tabular-nums; }
    .status.err { color: var(--bad); }
    textarea {
      box-sizing: border-box; display: block; inline-size: 100%; block-size: min(70dvh, 30lh); min-block-size: 12lh;
      padding: var(--space-3); font-family: var(--font-mono); font-size: var(--ed-mono); line-height: var(--ed-mono-lh);
      color: var(--text); background: var(--bg); border: 1px solid var(--ed-outline); border-radius: var(--r-sm);
      tab-size: 2; white-space: pre; overflow: auto; resize: vertical;
    }
    textarea[aria-invalid='true'] { border-color: var(--bad); }
    textarea[readonly] { color: var(--muted); }
    .hint { margin: var(--space-1) 0 0; font-size: var(--ed-hint); color: var(--muted); }
    .hint.active { font-weight: 600; color: var(--text); }
    .warn { color: var(--warn); }
  `,
  template: `
    <div class="head">
      <label for="compose-yaml">{{ locale.t('stacks.editor.label') }}</label>
      <span id="compose-yaml-status" class="status" [class.err]="tooLarge()">
        <span aria-hidden="true">{{ locale.format('stacks.editor.position', { line: caret().line, column: caret().column }) }}</span>
        <span class="visually-hidden">{{ locale.format('stacks.editor.positionAria', { line: caret().line, column: caret().column }) }}</span>
        · {{ locale.format('stacks.editor.size', { size: sizeKiB() }) }}
      </span>
    </div>
    <textarea #area id="compose-yaml" [value]="text()" [readOnly]="readOnly()" spellcheck="false" autocapitalize="off"
      autocomplete="off" wrap="off" [attr.aria-invalid]="tooLarge() || null" [attr.aria-describedby]="describedBy()"
      (input)="onInput()" (keydown)="onKeydown($event)" (keyup)="updateCaret()" (click)="updateCaret()"
      (blur)="tabEscape.set(false)"></textarea>
    @if (tooLarge()) { <p class="hint err" id="compose-yaml-large">{{ locale.t('compose.page.tooLarge') }}</p> }
    @if (hidden()) { <p class="hint warn">{{ locale.t('compose.page.invisible') }}</p> }
    @if (!readOnly()) {
      <p class="hint" id="compose-yaml-tab" [class.active]="tabEscape()">{{ locale.t('stacks.editor.tabHint') }}</p>
    }
  `,
})
export class YamlEditor {
  protected readonly locale = inject(LocaleService);
  readonly text = model.required<string>();
  readonly readOnly = input(false);
  readonly save = output<void>();
  private readonly area = viewChild.required<ElementRef<HTMLTextAreaElement>>('area');
  protected readonly caret = signal<Position>({ line: 1, column: 1 });
  protected readonly tabEscape = signal(false);
  private readonly bytes = computed(() => new TextEncoder().encode(this.text()).length);
  protected readonly tooLarge = computed(() => this.bytes() > COMPOSE_YAML_MAX_BYTES);
  protected readonly sizeKiB = computed(() => (Math.ceil(this.bytes() / 102.4) / 10).toLocaleString('de-DE'));
  protected readonly hidden = computed(() => hasHiddenChars(this.text()));
  protected readonly describedBy = computed(() =>
    ['compose-yaml-status', this.readOnly() ? '' : 'compose-yaml-tab', this.tooLarge() ? 'compose-yaml-large' : '']
      .filter(Boolean).join(' '));

  /** Fokus auf den Anfang der Zeile (Sprung aus Befunden und Warnungen). */
  goToLine(line: number) {
    const area = this.area().nativeElement;
    const { start, end } = lineRange(area.value, line);
    area.focus();
    area.setSelectionRange(start, end);
    const height = parseFloat(getComputedStyle(area).lineHeight) || 20;
    area.scrollTop = Math.max(0, (line - 3) * height);
    this.updateCaret();
  }

  protected onInput() {
    this.text.set(this.area().nativeElement.value);
    this.updateCaret();
  }

  protected updateCaret() {
    const area = this.area().nativeElement;
    this.caret.set(positionAt(area.value, area.selectionStart));
  }

  protected onKeydown(event: KeyboardEvent) {
    if ((event.ctrlKey || event.metaKey) && !event.altKey && event.key.toLowerCase() === 's') {
      event.preventDefault();
      this.save.emit();
      return;
    }
    if (event.key === 'Escape') {
      this.tabEscape.set(true);
      return;
    }
    if (event.key !== 'Tab') {
      if (!MODIFIERS.has(event.key)) this.tabEscape.set(false);
      return;
    }
    if (this.readOnly() || this.tabEscape() || event.ctrlKey || event.metaKey || event.altKey) {
      this.tabEscape.set(false);
      return;
    }
    event.preventDefault();
    const area = this.area().nativeElement;
    const edit = indentEdit(area.value, area.selectionStart, area.selectionEnd, event.shiftKey);
    if (!edit) return;
    area.setRangeText(edit.text, edit.start, edit.end);
    area.setSelectionRange(edit.selectionStart, edit.selectionEnd);
    this.onInput();
  }
}
