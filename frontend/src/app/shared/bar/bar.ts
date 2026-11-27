import { Component, computed, inject, input } from '@angular/core';
import { LocaleService } from '../../core/i18n/locale.service';

/** Begrenzt auf 0–100; ungültige Werte (NaN, null) → 0. */
export function clampPercent(v: number | null | undefined): number {
  return typeof v === 'number' && Number.isFinite(v) ? Math.min(100, Math.max(0, v)) : 0;
}

/**
 * Füllstandsbalken 0–100 % als `role="meter"`. Breite über SVG `<rect [attr.width]>` in
 * viewBox-Einheiten – weder `style`-Attribut noch Style-Binding (CSP, docs/FRONTEND.md §5).
 * Farbe nie allein: Der Wert steht in `aria-valuetext` und gehört sichtbar daneben.
 *
 * `<app-bar [value]="cpu" [label]="locale.t('tiles.cpu.total')" [warnAt]="40" [badAt]="80" />`
 */
@Component({
  selector: 'app-bar',
  host: {
    role: 'meter',
    'aria-valuemin': '0',
    'aria-valuemax': '100',
    '[attr.aria-valuenow]': 'rounded()',
    '[attr.aria-valuetext]': 'valueText()',
    '[attr.aria-label]': 'label() || null',
    '[class.warn]': 'level() === "warn"',
    '[class.bad]': 'level() === "bad"',
  },
  styles: `
    :host { display: block; height: 8px; margin: .4rem 0; border-radius: 4px; overflow: hidden; background: var(--hover); color: var(--accent); }
    :host(.warn) { color: var(--usage-orange); }
    :host(.bad) { color: var(--bad); }
    svg { display: block; width: 100%; height: 100%; }
    rect { fill: currentColor; }`,
  template: `
    <svg viewBox="0 0 100 1" preserveAspectRatio="none" aria-hidden="true" focusable="false">
      <rect x="0" y="0" height="1" [attr.width]="width()" />
    </svg>`,
})
export class Bar {
  private readonly locale = inject(LocaleService);

  /** Füllstand in Prozent; Werte außerhalb 0–100 werden begrenzt. */
  readonly value = input<number | null | undefined>(0);
  /** Bereits übersetzte Bezeichnung (Pflicht für Screenreader, z. B. „/mnt/data“). */
  readonly label = input('');
  /** Ab diesem Wert orange (`warn`), ab `badAt` rot (`bad`); `undefined` = nie. */
  readonly warnAt = input<number | undefined>(undefined);
  readonly badAt = input<number | undefined>(undefined);

  protected readonly width = computed(() => clampPercent(this.value()));
  protected readonly rounded = computed(() => Math.round(this.width()));
  protected readonly valueText = computed(() => this.locale.format('units.percent', { value: this.rounded() }));
  protected readonly level = computed(() => {
    const v = this.width();
    const bad = this.badAt(), warn = this.warnAt();
    if (bad !== undefined && v >= bad) return 'bad';
    if (warn !== undefined && v >= warn) return 'warn';
    return 'ok';
  });
}
