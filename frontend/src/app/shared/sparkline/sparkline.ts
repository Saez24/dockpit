import { Component, computed, inject, input } from '@angular/core';
import { LocaleService } from '../../core/i18n/locale.service';
import { HistoryKey, MonitorService } from '../../core/monitor/monitor.service';
import { RingBuffer } from '../../core/monitor/ring-buffer';

/** Zeichenfläche in viewBox-Einheiten; die Anzeigegröße kommt aus CSS (`preserveAspectRatio="none"`). */
export const SPARK_W = 100;
export const SPARK_H = 30;

/**
 * SVG-Pfad (`d`) für einen Ringpuffer: neuester Wert rechts, `NaN` = Lücke (neuer Teilpfad),
 * y-Achse 0…`max` (Werte darüber werden abgeschnitten). Weniger als zwei Punkte → `''`.
 */
export function sparklinePath(buf: RingBuffer, max: number): string {
  const n = buf.length;
  if (n < 2 || !(max > 0)) return '';
  const step = SPARK_W / (buf.capacity - 1);
  const offset = buf.capacity - n; // Puffer noch nicht voll: Kurve beginnt rechts versetzt
  let d = '';
  let pen = false;
  for (let i = 0; i < n; i++) {
    const v = buf.at(i);
    if (!Number.isFinite(v)) { pen = false; continue; }
    const x = (offset + i) * step;
    const y = SPARK_H - (Math.min(Math.max(v, 0), max) / max) * SPARK_H;
    d += `${pen ? 'L' : 'M'}${x.toFixed(1)} ${y.toFixed(1)}`;
    pen = true;
  }
  return d;
}

/** Größter endlicher Wert im Puffer (für automatische Skalierung), mindestens 1. */
function bufferMax(buf: RingBuffer): number {
  let m = 0;
  for (let i = 0; i < buf.length; i++) {
    const v = buf.at(i);
    if (Number.isFinite(v) && v > m) m = v;
  }
  return m > 0 ? m : 1;
}

/**
 * Verlaufskurve eines `MonitorService`-Puffers (docs/FRONTEND.md §6.3): schlankes SVG, keine
 * Animation, kein `style`-Attribut. Die Puffer werden in-place beschrieben – das `computed`
 * hängt deshalb an `historyVersion()` und zeichnet bei jedem Frame neu.
 *
 * `<app-sparkline series="cpu" [max]="100" [label]="locale.t('tiles.cpu.title')" />`
 */
@Component({
  selector: 'app-sparkline',
  host: {
    role: 'img',
    '[attr.aria-label]': 'ariaLabel()',
  },
  styles: `
    :host { display: block; height: 2.5rem; color: var(--accent); }
    svg { display: block; width: 100%; height: 100%; overflow: visible; }
    path { fill: none; stroke: currentColor; stroke-width: 1.5; stroke-linejoin: round; stroke-linecap: round; }`,
  template: `
    <svg [attr.viewBox]="viewBox" preserveAspectRatio="none" aria-hidden="true" focusable="false">
      @if (path(); as d) { <path [attr.d]="d" vector-effect="non-scaling-stroke" /> }
    </svg>`,
})
export class Sparkline {
  private readonly monitor = inject(MonitorService);
  private readonly locale = inject(LocaleService);

  /** Welcher Verlauf aus `MonitorService.history`. */
  readonly series = input.required<HistoryKey>();
  /** Feste Obergrenze (z. B. 100 für Prozent); ohne Angabe skaliert die Kurve auf ihr Maximum. */
  readonly max = input<number | undefined>(undefined);
  /** Bereits übersetzte Bezeichnung (z. B. „CPU“) für den Screenreader-Text. */
  readonly label = input('');

  protected readonly viewBox = `0 0 ${SPARK_W} ${SPARK_H}`;

  protected readonly path = computed(() => {
    this.monitor.historyVersion(); // Puffer ändern sich in-place – Version ist der Auslöser
    const buf = this.monitor.history[this.series()];
    const max = this.max();
    return sparklinePath(buf, max !== undefined && max > 0 ? max : bufferMax(buf));
  });

  protected readonly ariaLabel = computed(() => {
    const label = this.label();
    return label ? this.locale.format('common.historyAria', { label }) : this.locale.t('common.historyLabel');
  });
}
