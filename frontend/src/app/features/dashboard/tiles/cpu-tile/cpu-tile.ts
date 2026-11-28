import { Component, computed, inject, input, signal } from '@angular/core';
import { Frame, StaticInfo } from '../../../../core/api/types';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { Bar } from '../../../../shared/bar/bar';
import { CelsiusPipe, NumPipe, PctPipe, WattPipe } from '../../../../shared/format/unit-pipes';
import { Sparkline } from '../../../../shared/sparkline/sparkline';
import { CoreGroup, groupThreads, isOffline } from './topology';

/** Ab dieser Anzahl Balken kompakt: kleine Balken ohne Zahl, Wert im Tooltip (docs/FRONTEND.md §4). */
const COMPACT_ABOVE = 16;

/**
 * CPU-Kachel mit Gesamtlast, Aufschlüsselung und Zeilen je logischer CPU oder P-Kern.
 */
@Component({
  selector: 'app-cpu-tile',
  imports: [Bar, CelsiusPipe, NumPipe, PctPipe, Sparkline, WattPipe],
  host: { class: 'card tile' },
  templateUrl: './cpu-tile.html',
  styleUrl: './cpu-tile.scss',
})
export class CpuTile {
  protected readonly locale = inject(LocaleService);

  readonly cpu = input.required<Frame['cpu']>();
  readonly cpuModel = input<string>();
  readonly temperatureC = input<number | null>();
  readonly power = input<Frame['power'] | null>(null);
  /** `static.topology`; `null`, solange `static` noch lädt (dann ein Kasten je Thread). */
  readonly topology = input<StaticInfo['topology'] | null>(null);

  protected readonly showDetails = signal(false);
  protected readonly packageSources = computed(() => this.power()?.sources?.filter((source) =>
    source.kind === 'rapl' && !source.nested && source.name.startsWith('package')) ?? []);
  /**
   * AMD vor Ryzen (Familien 15h/16h) hat kein RAPL; der Treiber `fam15h_power` liefert stattdessen
   * eine Schätzung der CPU-Leistung als hwmon-Quelle ohne Label (Name „fam15h_power <n>“).
   */
  private readonly fam15hSources = computed(() => this.power()?.sources?.filter((source) =>
    source.kind === 'hwmon' && !source.nested && source.name.startsWith('fam15h_power')) ?? []);
  /** `true`, wenn die Anzeige aus `fam15h_power` statt aus RAPL stammt. */
  protected readonly estimated = computed(() =>
    this.power()?.totalSource !== 'rapl-package' && !this.packageSources().length && this.fam15hSources().length > 0);
  protected readonly packagePower = computed(() => {
    const power = this.power();
    if (power?.totalSource === 'rapl-package' && power.totalW !== undefined) return power.totalW;
    const sources = this.packageSources().length ? this.packageSources() : this.fam15hSources();
    return sources.length ? sources.reduce((watts, source) => watts + source.watts, 0) : null;
  });

  /** Ändert sich (fast) nie – Zahl, daher `Object.is`-Gleichheit: `groups` rechnet nicht pro Frame neu. */
  private readonly threadCount = computed(() => this.cpu().threads.length);
  protected readonly groups = computed(() => groupThreads(this.topology(), this.threadCount()));
  protected readonly canCompact = computed(() => this.threadCount() > COMPACT_ABOVE);
  protected readonly compact = computed(() => this.canCompact() && !this.showDetails());
  protected readonly multiSocket = computed(() =>
    new Set(this.groups().filter((group) => group.pkg >= 0).map((group) => group.pkg)).size > 1);
  /** `freqMHz` fehlt auf VMs; einzelne `0` = unbekannt → „–“ (siehe `freq()`). */
  protected readonly hasFreq = computed(() => (this.cpu().freqMHz?.length ?? 0) > 0);

  protected readonly isOffline = isOffline;
  protected processorLabel(group: CoreGroup): string {
    const [cpu, ...siblings] = group.cpus;
    const type = group.coreType
      ? this.locale.t(group.coreType === 'performance' ? 'tiles.cpu.performanceCore' : 'tiles.cpu.efficiencyCore')
      : '';
    const primary = this.locale.format('tiles.cpu.logicalCpu', { cpu });
    const label = type ? `${primary} (${type})` : primary;
    if (!siblings.length) return label;
    return this.locale.format('tiles.cpu.withSiblings', { label, siblings: siblings.join(', ') });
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
