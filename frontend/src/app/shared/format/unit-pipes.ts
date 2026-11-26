import { LOCALE_ID, Pipe, PipeTransform, inject } from '@angular/core';
import { LocaleService } from '../../core/i18n/locale.service';
import { UnitContext, formatBytes, formatBytesPerSec, formatCelsius, formatKib, formatLinkSpeed, formatNumber, formatPercent, formatUptime, formatWatt } from './units';

/**
 * Kontext für die Einheiten-Pipes: Zahlen über `LOCALE_ID`, Einheiten über `LocaleService`.
 * Pure Pipes rechnen nur bei geändertem Eingabewert neu – ein Sprachwechsel zur Laufzeit
 * greift daher erst beim nächsten Wert (es gibt derzeit nur `de`, `LOCALE_ID` ist ohnehin fest).
 */
function unitContext(): UnitContext {
  const locale = inject(LocaleService);
  return {
    localeId: inject(LOCALE_ID),
    t: (key) => locale.t(key),
    format: (key, params) => locale.format(key, params),
  };
}

/** `{{ 1536 | bytes }}` → „1,5 KB“. */
@Pipe({ name: 'bytes' })
export class BytesPipe implements PipeTransform {
  private readonly ctx = unitContext();
  transform(value: number | null | undefined): string {
    return formatBytes(value, this.ctx);
  }
}

/** `{{ mem.usedKB | kib }}` – Eingabe in KiB → „7,8 GB“. */
@Pipe({ name: 'kib' })
export class KibPipe implements PipeTransform {
  private readonly ctx = unitContext();
  transform(value: number | null | undefined): string {
    return formatKib(value, this.ctx);
  }
}

/** `{{ net.rxBps | bytesPerSec }}` → „1,5 MB/s“. */
@Pipe({ name: 'bytesPerSec' })
export class BytesPerSecPipe implements PipeTransform {
  private readonly ctx = unitContext();
  transform(value: number | null | undefined): string {
    return formatBytesPerSec(value, this.ctx);
  }
}

/** `{{ cpu.total | pct }}` → „42 %“; Nachkommastellen optional: `| pct: 1`. Eigener Name, weil Angulars `percent` mit 100 multipliziert. */
@Pipe({ name: 'pct' })
export class PctPipe implements PipeTransform {
  private readonly ctx = unitContext();
  transform(value: number | null | undefined, digits = 0): string {
    return formatPercent(value, this.ctx, digits);
  }
}

/** `{{ power.totalW | watt }}` → „12,3 W“. */
@Pipe({ name: 'watt' })
export class WattPipe implements PipeTransform {
  private readonly ctx = unitContext();
  transform(value: number | null | undefined, digits = 1): string {
    return formatWatt(value, this.ctx, digits);
  }
}

@Pipe({ name: 'celsius' })
export class CelsiusPipe implements PipeTransform {
  private readonly ctx = unitContext();
  transform(value: number | null | undefined): string {
    return formatCelsius(value, this.ctx);
  }
}

/** `{{ frame.uptime | uptime }}` – Sekunden → „3 T 4 Std.“. */
@Pipe({ name: 'uptime' })
export class UptimePipe implements PipeTransform {
  private readonly ctx = unitContext();
  transform(value: number | null | undefined): string {
    return formatUptime(value, this.ctx);
  }
}

/** `{{ load | num: 2 }}` → „0,52“ – Zahl ohne Einheit über `Intl.NumberFormat` mit `LOCALE_ID`. */
@Pipe({ name: 'num' })
export class NumPipe implements PipeTransform {
  private readonly ctx = unitContext();
  transform(value: number | null | undefined, digits = 0): string {
    return formatNumber(value, this.ctx, digits);
  }
}

/** `{{ iface.speedMbps | linkSpeed }}` → „1 Gbit/s“. */
@Pipe({ name: 'linkSpeed' })
export class LinkSpeedPipe implements PipeTransform {
  private readonly ctx = unitContext();
  transform(value: number | null | undefined): string {
    return formatLinkSpeed(value, this.ctx);
  }
}
