import { Component, computed, inject, input } from '@angular/core';
import { Frame, StaticInfo } from '../../../../core/api/types';
import { LocaleService } from '../../../../core/i18n/locale.service';
import { MonitorState } from '../../../../core/monitor/monitor.service';
import { CelsiusPipe, NumPipe, UptimePipe, WattPipe } from '../../../../shared/format/unit-pipes';

const STATE_KEYS: Record<MonitorState, string> = {
  idle: 'stream.state.idle',
  connecting: 'stream.state.connecting',
  live: 'stream.state.live',
  reconnecting: 'stream.state.reconnecting',
  expired: 'stream.state.expired',
  revoked: 'stream.state.revoked',
  unavailable: 'stream.state.unavailable',
};

const HINT_KEYS: Partial<Record<MonitorState, string>> = {
  reconnecting: 'stream.hint.reconnecting',
  expired: 'stream.hint.expired',
  revoked: 'stream.hint.revoked',
  unavailable: 'errors.too_many_streams',
};
const BOARD_POWER_LABELS: ReadonlySet<string> = new Set(['board', 'mainboard', 'motherboard']);

@Component({
  selector: 'app-motherboard-tile',
  imports: [CelsiusPipe, NumPipe, UptimePipe, WattPipe],
  host: { class: 'card tile' },
  styles: `
    :host { display: block; }
    p { margin: .25rem 0; }
    .hostname { font-size: 1.25rem; font-weight: 600; overflow-wrap: anywhere; }
    .status { display: inline-flex; gap: .4rem; align-items: center; }
    .dot { width: .6rem; height: .6rem; border-radius: 50%; background: var(--muted); }
    .dot.live { background: var(--ok); }
    .dot.pending { background: var(--warn); }
    .dot.failed { background: var(--bad); }
    h4 { margin: .75rem 0 .25rem; color: var(--muted); font-weight: 500; }
    dl { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: .5rem 1rem; margin: 0; }
    dt { color: var(--muted); }
    dd { margin: 0; overflow-wrap: anywhere; }
  `,
  template: `
    <h3 class="tile-title">{{ locale.t('tiles.motherboard.title') }}</h3>
    @let state = connection();
    <p class="muted">
      <span class="status" aria-live="polite">
        <span class="dot" aria-hidden="true" [class.live]="state === 'live'"
          [class.pending]="state === 'connecting' || state === 'reconnecting'"
          [class.failed]="state === 'expired' || state === 'revoked' || state === 'unavailable'"></span>
        {{ locale.format('stream.ariaStatus', { state: locale.t(stateKey()) }) }}
      </span>
    </p>
    @if (hint(); as h) { <p class="muted hint">{{ locale.t(h) }}</p> }
    @if (info(); as data) {
      @if (data.hostname) { <p class="hostname">{{ data.hostname }}</p> }
      @if (data.osPrettyName || data.kernel) {
        <p class="muted">
          {{ data.osPrettyName }}
          @if (data.osPrettyName && data.kernel) { · }
          @if (data.kernel) { {{ locale.format('dashboard.kernel', { version: data.kernel }) }} }
        </p>
      }
    }
    @if (frame(); as f) {
      <p>{{ locale.format('dashboard.uptimeLabel', { value: (f.uptime | uptime) }) }}</p>
      <p>{{ locale.format('dashboard.load', { m1: (f.cpu.load[0] | num: 2), m5: (f.cpu.load[1] | num: 2), m15: (f.cpu.load[2] | num: 2) }) }}</p>
      @let board = f.temperatures?.boardC;
      @let acpi = f.temperatures?.acpiC;
      @let watts = platformPower();
      <dl>
        @if (board == null && acpi != null) {
          <dt>{{ locale.t('tiles.motherboard.acpiTemperature') }}</dt>
          <dd [title]="locale.t('tiles.motherboard.acpiTemperatureHint')">{{ acpi | celsius }}</dd>
        } @else {
          <dt>{{ locale.t('tiles.hardware.temperature') }}</dt>
          <dd>{{ board == null ? locale.t('common.unavailable') : (board | celsius) }}</dd>
        }
        @for (source of boardPower(); track source.id) {
          <dt>{{ locale.format('tiles.motherboard.boardPowerSource', { source: source.name }) }}</dt>
          <dd>{{ source.watts | watt }}</dd>
        }
        @if (watts !== null) {
          <dt>{{ locale.t('tiles.motherboard.platformPower') }}</dt>
          <dd>{{ watts | watt }}</dd>
        }
      </dl>
    }
    @if (info(); as data) {
      @if (data.boardVendor || data.boardName || data.boardVersion || data.biosVendor || data.biosVersion || data.biosDate) {
        <h4>{{ locale.t('tiles.motherboard.board') }}</h4>
        <dl>
          @if (data.boardVendor || data.boardName) {
            <dt>{{ locale.t('tiles.motherboard.model') }}</dt><dd>{{ data.boardVendor }} {{ data.boardName }}</dd>
          }
          @if (data.boardVersion) {
            <dt>{{ locale.t('tiles.motherboard.revision') }}</dt><dd>{{ data.boardVersion }}</dd>
          }
          @if (data.biosVendor || data.biosVersion) {
            <dt>{{ locale.t('tiles.motherboard.firmware') }}</dt><dd>{{ data.biosVendor }} {{ data.biosVersion }}</dd>
          }
          @if (data.biosDate) {
            <dt>{{ locale.t('tiles.motherboard.date') }}</dt><dd>{{ data.biosDate }}</dd>
          }
        </dl>
      } @else {
        <p class="muted">{{ locale.t('tiles.motherboard.unavailable') }}</p>
      }
    } @else {
      <p class="muted">{{ locale.t('tiles.motherboard.unavailable') }}</p>
    }
  `,
})
export class MotherboardTile {
  protected readonly locale = inject(LocaleService);
  readonly info = input<StaticInfo | null | undefined>();
  readonly frame = input<Frame | null>(null);
  readonly connection = input<MonitorState>('idle');

  protected readonly stateKey = computed(() => STATE_KEYS[this.connection()]);
  protected readonly hint = computed(() => HINT_KEYS[this.connection()]);
  protected readonly platformPower = computed(() => {
    const power = this.frame()?.power;
    return power?.totalSource === 'rapl-psys' ? power.totalW ?? null : null;
  });
  protected readonly boardPower = computed(() => this.frame()?.power.sources?.filter((source) =>
    source.kind === 'hwmon' && !source.nested && BOARD_POWER_LABELS.has(source.name.trim().toLowerCase())) ?? []);
}
