import { Component, computed, inject, input, signal } from '@angular/core';
import { Frame, StaticInfo } from '../../../../core/api/types';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { Bar } from '../../../../shared/bar/bar';
import { NumPipe, PctPipe } from '../../../../shared/format/unit-pipes';
import { Sparkline } from '../../../../shared/sparkline/sparkline';
import { CoreGroup, coreLoad, groupThreads, isOffline } from './topology';

/** Ab dieser Anzahl Balken kompakt: kleine Balken ohne Zahl, Wert im Tooltip (docs/FRONTEND.md §4). */
export const COMPACT_ABOVE = 16;

export type CpuView = 'cores' | 'threads';

/**
 * CPU-Kachel: Gesamtlast, Aufschlüsselung, Verlauf und Raster je physischem Kern
 * (`static.topology`). Umschalter „Kerne | Threads“ nur, wenn ein Kern mehrere Threads hat.
 */
@Component({
  selector: 'app-cpu-tile',
  imports: [Bar, NumPipe, PctPipe, Sparkline],
  host: { class: 'card tile' },
  templateUrl: './cpu-tile.html',
  styleUrl: './cpu-tile.scss',
})
export class CpuTile {
  protected readonly locale = inject(LocaleService);

  readonly cpu = input.required<Frame['cpu']>();
  /** `static.topology`; `null`, solange `static` noch lädt (dann ein Kasten je Thread). */
  readonly topology = input<StaticInfo['topology'] | null>(null);

  protected readonly view = signal<CpuView>('threads');
  protected readonly showDetails = signal(false);

  /** Ändert sich (fast) nie – Zahl, daher `Object.is`-Gleichheit: `groups` rechnet nicht pro Frame neu. */
  private readonly threadCount = computed(() => this.cpu().threads.length);
  protected readonly groups = computed(() => groupThreads(this.topology(), this.threadCount()));
  protected readonly smt = computed(() => this.groups().some((g) => g.cpus.length > 1));
  protected readonly showCores = computed(() => this.smt() && this.view() === 'cores');
  protected readonly canCompact = computed(() =>
    (this.showCores() ? this.groups().length : this.threadCount()) > COMPACT_ABOVE);
  protected readonly compact = computed(() => this.canCompact() && !this.showDetails());
  private readonly multiSocket = computed(() =>
    new Set(this.groups().filter((group) => group.pkg >= 0).map((group) => group.pkg)).size > 1);
  /** `freqMHz` fehlt auf VMs; einzelne `0` = unbekannt → „–“ (siehe `freq()`). */
  protected readonly hasFreq = computed(() => (this.cpu().freqMHz?.length ?? 0) > 0);

  protected readonly isOffline = isOffline;
  protected readonly coreLoad = coreLoad;

  protected groupLabel(group: CoreGroup): string {
    if (group.pkg < 0) {
      return this.locale.format('tiles.cpu.threadLabel', { cpu: group.cpus[0] });
    }
    const core = group.index + 1;
    return this.multiSocket()
      ? this.locale.format('tiles.cpu.socketCoreLabel', { socket: group.pkg, core })
      : this.locale.format('tiles.cpu.coreLabel', { core });
  }

  /** Frequenz eines Threads in MHz, `null` bei unbekannt (0 oder fehlend). */
  protected freq(cpu: number): number | null {
    const v = this.cpu().freqMHz?.[cpu];
    return typeof v === 'number' && v > 0 ? v : null;
  }

  /** Gerundete Prozentzahl für Tooltip-Texte (Kompaktansicht). */
  protected rounded(v: number): number {
    return Math.round(v);
  }
}
