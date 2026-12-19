import { isPlatformBrowser } from '@angular/common';
import { Component, DestroyRef, ElementRef, Injector, PLATFORM_ID, afterNextRender, computed, effect, inject, signal } from '@angular/core';
import { containersResource, drivesResource, reloadEvery, updatesResource } from '../../core/api/resources';
import { availableUpdates } from '../../core/api/updates';
import { LocaleService } from '../../core/i18n/locale.service';
import { DashboardLayout } from '../../core/layout/dashboard-layout';
import { MonitorService } from '../../core/monitor/monitor.service';
import { ContainersTile } from './tiles/containers-tile/containers-tile';
import { CpuTile } from './tiles/cpu-tile/cpu-tile';
import { DisksTile } from './tiles/disks-tile/disks-tile';
import { MotherboardTile } from './tiles/motherboard-tile/motherboard-tile';
import { NetTile } from './tiles/net-tile/net-tile';
import { RamTile } from './tiles/ram-tile/ram-tile';

const TILE_TITLES = {
  cpu: 'tiles.cpu.title',
  ram: 'tiles.mem.title',
  net: 'tiles.net.title',
  containers: 'tiles.docker.title',
  disks: 'tiles.disks.title',
  motherboard: 'tiles.motherboard.title',
} as const;

type DashboardTile = keyof typeof TILE_TITLES;
const DEFAULT_ORDER = Object.keys(TILE_TITLES) as DashboardTile[];
const LIVE_TILES: ReadonlySet<DashboardTile> = new Set(['cpu', 'ram', 'net']);
const TILE_ORDER_STORAGE_KEY = 'dockpit-dashboard-order';
/** Spaltenumbrüche in rem (Breite der Dashboard-Fläche). */
const TWO_COLUMNS_REM = 45;
const THREE_COLUMNS_REM = 68;

/** Anzahl Spalten für eine Breite in px. */
export function columnCountFor(widthPx: number, remPx: number): number {
  if (widthPx >= THREE_COLUMNS_REM * remPx) return 3;
  if (widthPx >= TWO_COLUMNS_REM * remPx) return 2;
  return 1;
}

/**
 * Verteilt die Kacheln der Reihe nach auf feste Spalten (von oben nach unten, dann nächste Spalte).
 * Anders als CSS `column-count` hängt die Verteilung nicht von den Kachelhöhen ab – wird eine
 * Kachel höher (z. B. aufgeklappte Lastaufschlüsselung), springen die anderen nicht in andere Spalten.
 */
export function splitIntoColumns<T>(items: readonly T[], columns: number): T[][] {
  const count = Math.max(1, Math.min(columns, items.length || 1));
  const size = Math.ceil(items.length / count);
  return Array.from({ length: count }, (_, i) => items.slice(i * size, (i + 1) * size));
}

function isTile(value: unknown): value is DashboardTile {
  return typeof value === 'string' && Object.hasOwn(TILE_TITLES, value);
}

/** Laufwerke und Container-Liste höchstens alle 30 s. */
export const DASHBOARD_REFRESH_MS = 30_000;

/** Kacheln, Stream-Abo und 30-s-Ressourcen für das Dashboard. */
@Component({
  imports: [ContainersTile, CpuTile, DisksTile, MotherboardTile, NetTile, RamTile],
  styles: `
    :host { display: block; }
    .board { display: flex; align-items: flex-start; gap: 1rem; }
    .column { flex: 1 1 0; min-width: 0; display: flex; flex-direction: column; gap: 1rem; }
    .tile-slot { border-radius: 20px; }
    .tile-slot.drop-target { outline: 2px solid var(--accent); outline-offset: 2px; }
    .tile-tools { display: flex; align-items: center; gap: .25rem; margin-bottom: .25rem; color: var(--muted); }
    .tile-tools button { min-width: 44px; min-height: 44px; padding: .25rem; }
    .tile-tools button[aria-disabled='true'] { opacity: .55; }
    .grip { cursor: grab; min-width: 44px; min-height: 44px; display: grid; place-items: center; }
    .position { flex: 1; font-size: .85rem; }
    .stale { opacity: .55; }`,
  template: `
    <p class="visually-hidden" role="status">{{ moveAnnouncement() }}</p>
    @let f = frame();
    @let count = tileOrder().length;
    <div class="board">
      @for (column of columns(); track $index) {
      <div class="column">
      @for (tile of column; track tile) {
        @let index = tileOrder().indexOf(tile);
        @let first = index === 0;
        @let last = index === count - 1;
        @let liveTile = liveTiles.has(tile);
        @if (f || !liveTile || editing()) {
          <div class="tile-slot" [class.drop-target]="dropTarget() === tile"
            (dragover)="dragOver($event, tile)" (dragleave)="dragLeave($event, tile)" (drop)="drop($event, tile)">
            @if (editing()) {
              @let name = locale.t(tileTitles[tile]);
              <div class="tile-tools">
                <span class="grip" draggable="true" aria-hidden="true" [attr.title]="locale.format('dashboard.dragTile', { tile: name })"
                  (dragstart)="startDrag($event, tile)" (dragend)="clearDrag()">⠿</span>
                <span class="position">{{ locale.format('dashboard.tilePosition', { tile: name, position: index + 1, total: count }) }}</span>
                <button type="button" [attr.aria-disabled]="first"
                  [attr.aria-label]="locale.format('dashboard.moveEarlier', { tile: name })" (click)="moveBy($event, tile, -1)">↑</button>
                <button type="button" [attr.aria-disabled]="last"
                  [attr.aria-label]="locale.format('dashboard.moveLater', { tile: name })" (click)="moveBy($event, tile, 1)">↓</button>
              </div>
            }
            <div [class.stale]="liveTile && stale()">
              @if (liveTile && !f) {
                <div class="card tile"><p class="muted">{{ locale.t('common.noValue') }}</p></div>
              } @else {
                @switch (tile) {
                  @case ('cpu') {
                    @if (f) {
                      <app-cpu-tile [cpu]="f.cpu" [topology]="topology()" [cpuModel]="monitor.staticInfo()?.cpuModel"
                        [temperatureC]="f.temperatures?.cpuC" [power]="f.power" />
                    }
                  }
                  @case ('ram') { @if (f) { <app-ram-tile [mem]="f.mem" /> } }
                  @case ('net') { @if (f) { <app-net-tile [net]="f.net" /> } }
                  @case ('containers') {
                    <app-containers-tile [containers]="containers.hasValue() ? containers.value() || [] : null" [unavailable]="!!containers.error()"
                      [updates]="updateCount()" />
                  }
                  @case ('disks') { <app-disks-tile [drives]="drives.hasValue() ? drives.value() || [] : null" [error]="drives.error()" /> }
                  @case ('motherboard') {
                    <app-motherboard-tile [info]="monitor.staticInfo()" [frame]="f" [connection]="monitor.state()" />
                  }
                }
              }
            </div>
          </div>
        }
      }
      </div>
      }
    </div>`,
})
export class Dashboard {
  protected readonly monitor = inject(MonitorService);
  protected readonly locale = inject(LocaleService);
  private readonly layout = inject(DashboardLayout);
  protected readonly drives = drivesResource();
  protected readonly containers = containersResource();
  private readonly updates = updatesResource();
  protected readonly updateCount = computed(() => availableUpdates(this.updates.hasValue() ? this.updates.value() : undefined).length);
  protected readonly frame = this.monitor.frame;
  /** Eigene Referenz nur bei neuem `static` – die Gruppierung in der CPU-Kachel rechnet nicht pro Frame. */
  protected readonly topology = computed(() => this.monitor.staticInfo()?.topology ?? null);
  protected readonly stale = computed(() => this.monitor.state() !== 'live');
  private readonly isBrowser = isPlatformBrowser(inject(PLATFORM_ID));
  private readonly injector = inject(Injector);
  protected readonly tileOrder = signal(this.storedOrder());
  private readonly columnCount = signal(1);
  /** Verteilung über die volle Reihenfolge, damit ausgeblendete Kacheln nichts verschieben. */
  protected readonly columns = computed(() => splitIntoColumns(this.tileOrder(), this.columnCount()));
  protected readonly liveTiles = LIVE_TILES;
  protected readonly tileTitles = TILE_TITLES;
  protected readonly editing = this.layout.editing;
  protected readonly moveAnnouncement = signal('');
  protected readonly dropTarget = signal<DashboardTile | null>(null);
  private draggedTile: DashboardTile | null = null;

  constructor() {
    const lease = this.monitor.start();
    this.layout.mount();
    inject(DestroyRef).onDestroy(() => {
      lease.stop();
      this.layout.unmount();
    });
    reloadEvery(DASHBOARD_REFRESH_MS, this.drives, this.containers, this.updates);
    this.observeWidth();
    effect(() => {
      if (!this.editing()) {
        this.moveAnnouncement.set('');
        this.clearDrag();
      }
    });
  }

  protected moveBy(event: MouseEvent, tile: DashboardTile, offset: number): void {
    const button = event.currentTarget as HTMLButtonElement;
    const restoreFocus = button.ownerDocument.activeElement === button;
    if (this.move(tile, this.tileOrder().indexOf(tile) + offset) && restoreFocus) {
      afterNextRender(() => button.focus(), { injector: this.injector });
    }
  }

  protected startDrag(event: DragEvent, tile: DashboardTile): void {
    if (!event.dataTransfer) return;
    this.draggedTile = tile;
    event.dataTransfer.effectAllowed = 'move';
    event.dataTransfer.setData('text/plain', tile);
  }

  protected dragOver(event: DragEvent, tile: DashboardTile): void {
    if (!this.draggedTile || this.draggedTile === tile) return;
    event.preventDefault();
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
    this.dropTarget.set(tile);
  }

  protected dragLeave(event: DragEvent, tile: DashboardTile): void {
    const slot = event.currentTarget as HTMLElement;
    if (event.relatedTarget instanceof Node && slot.contains(event.relatedTarget)) return;
    if (this.dropTarget() === tile) this.dropTarget.set(null);
  }

  protected drop(event: DragEvent, tile: DashboardTile): void {
    if (!this.draggedTile) return;
    event.preventDefault();
    this.move(this.draggedTile, this.tileOrder().indexOf(tile));
    this.clearDrag();
  }

  protected clearDrag(): void {
    this.draggedTile = null;
    this.dropTarget.set(null);
  }

  private move(tile: DashboardTile, to: number): boolean {
    const order = this.tileOrder();
    const from = order.indexOf(tile);
    if (from === to || to < 0 || to >= order.length) return false;
    const next = order.filter((entry) => entry !== tile);
    next.splice(to, 0, tile);
    this.tileOrder.set(next);
    this.moveAnnouncement.set(this.locale.format('dashboard.tilePosition', {
      tile: this.locale.t(TILE_TITLES[tile]), position: to + 1, total: next.length,
    }));
    if (this.isBrowser) {
      try { localStorage.setItem(TILE_ORDER_STORAGE_KEY, JSON.stringify(next)); } catch { /* Speicher gesperrt */ }
    }
    return true;
  }

  private observeWidth(): void {
    if (!this.isBrowser || typeof ResizeObserver === 'undefined') return;
    const host = inject<ElementRef<HTMLElement>>(ElementRef).nativeElement;
    const doc = host.ownerDocument;
    const update = (width: number) => {
      const rem = parseFloat(doc.defaultView?.getComputedStyle(doc.documentElement).fontSize ?? '') || 16;
      this.columnCount.set(columnCountFor(width, rem));
    };
    const observer = new ResizeObserver((entries) => update(entries[0]?.contentRect.width ?? 0));
    observer.observe(host);
    inject(DestroyRef).onDestroy(() => observer.disconnect());
  }

  private storedOrder(): DashboardTile[] {
    if (this.isBrowser) {
      try {
        const raw = localStorage.getItem(TILE_ORDER_STORAGE_KEY);
        const saved: unknown = raw === null ? null : JSON.parse(raw);
        if (Array.isArray(saved)) return [...new Set([...saved.filter(isTile), ...DEFAULT_ORDER])];
      } catch { /* Speicher gesperrt oder gespeicherte Reihenfolge ungültig */ }
    }
    return DEFAULT_ORDER;
  }
}
