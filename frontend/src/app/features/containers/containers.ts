import { Component, OnDestroy, OnInit, inject, signal } from '@angular/core';
import { ApiService, ContainerAction, ContainerInfo, ContainerStats } from '../../core/api/api.service';
import { LocaleService } from '../../core/i18n/locale.service';
import { ConfirmService } from '../../shared/confirm-dialog/confirm.service';

/**
 * Vorschau dessen, was dockpitd an die Docker Engine API sendet (backend/internal/docker: `Do`).
 * Ohne `t`-Parameter: Docker nutzt das Stoppsignal und die Wartezeit des Containers (Standard 10 s).
 */
export function containerActionPreview(c: ContainerInfo, action: Exclude<ContainerAction, 'start'>): string[] {
  return [`POST /containers/${c.id}/${action}`];
}

@Component({
  styles: `.scroll-x { overflow-x: auto; }`,
  template: `
    <h2>{{ locale.t('containers.title') }}</h2>
    @if (error()) { <p class="err">{{ error() }}</p> }
    <div class="card scroll-x">
      <table>
        <thead><tr>
          <th>{{ locale.t('containers.colName') }}</th><th>{{ locale.t('containers.colImage') }}</th>
          <th>{{ locale.t('containers.colStatus') }}</th><th>{{ locale.t('containers.colCpu') }}</th>
          <th>{{ locale.t('containers.colRam') }}</th><th>{{ locale.t('containers.colPorts') }}</th>
          <th>{{ locale.t('containers.colActions') }}</th>
        </tr></thead>
        <tbody>
          @for (c of list(); track c.id) {
            <tr>
              <td>{{ c.names[0] }}</td>
              <td class="muted">{{ c.image }}</td>
              <td [class.err]="c.state !== 'running'">{{ c.status }}</td>
              <td>{{ stats()[c.id] ? stats()[c.id].cpuPercent.toFixed(1) + ' %' : locale.t('common.noValue') }}</td>
              <td>{{ stats()[c.id] ? mb(stats()[c.id].memUsageBytes) : locale.t('common.noValue') }}</td>
              <td class="muted">{{ ports(c) }}</td>
              <td>
                @if (c.state === 'running') {
                  <button [disabled]="busy()" (click)="act(c, 'restart')"
                    [attr.aria-label]="locale.format('containers.ariaRestart', { name: c.names[0] })">{{ locale.t('containers.actionRestart') }}</button>
                  <button [disabled]="busy()" (click)="act(c, 'stop')"
                    [attr.aria-label]="locale.format('containers.ariaStop', { name: c.names[0] })">{{ locale.t('containers.actionStop') }}</button>
                } @else {
                  <button [disabled]="busy()" (click)="act(c, 'start')"
                    [attr.aria-label]="locale.format('containers.ariaStart', { name: c.names[0] })">{{ locale.t('containers.actionStart') }}</button>
                }
              </td>
            </tr>
          } @empty { <tr><td colspan="7" class="muted">{{ locale.t('containers.empty') }}</td></tr> }
        </tbody>
      </table>
    </div>`,
})
export class Containers implements OnInit, OnDestroy {
  private api = inject(ApiService);
  private confirm = inject(ConfirmService);
  protected readonly locale = inject(LocaleService);
  protected list = signal<ContainerInfo[]>([]);
  protected stats = signal<Record<string, ContainerStats>>({});
  protected error = signal('');
  protected busy = signal(false);
  private timer?: ReturnType<typeof setInterval>;

  ngOnInit() { this.load(); this.timer = setInterval(() => this.load(), 5000); }
  ngOnDestroy() { clearInterval(this.timer); }

  protected mb = (b: number) => (b / 1048576).toFixed(0) + ' MB';
  protected ports = (c: ContainerInfo) =>
    c.ports.filter((p) => p.publicPort).map((p) => `${p.publicPort}→${p.privatePort}`).join(', ');

  protected async act(c: ContainerInfo, a: ContainerAction) {
    if (a !== 'start') {
      this.busy.set(true); // kein zweiter Klick, solange der Dialog lädt
      const name = c.names[0] ?? c.id;
      const ok = await this.confirm.ask(a === 'stop'
        ? {
          title: this.locale.format('confirm.stopTitle', { name }),
          body: this.locale.t('confirm.stopBody'),
          name,
          previewCommands: containerActionPreview(c, a),
          previewNote: this.locale.t('confirm.stopPreviewNote'),
          submitLabel: this.locale.t('confirm.stopSubmit'),
        }
        : {
          title: this.locale.format('confirm.restartTitle', { name }),
          body: this.locale.t('confirm.restartBody'),
          name,
          previewCommands: containerActionPreview(c, a),
          previewNote: this.locale.t('confirm.restartPreviewNote'),
          submitLabel: this.locale.t('confirm.restartSubmit'),
        }).catch(() => null); // Dialog-Chunk nicht ladbar (Netz, neue Version)
      if (ok === null) this.error.set(this.locale.t('errors.unknown'));
      if (ok !== true) { this.busy.set(false); return; }
    }
    this.busy.set(true);
    this.api.containerAction(c.id, a).subscribe({
      next: () => { this.busy.set(false); this.load(); },
      error: (e: unknown) => { this.busy.set(false); this.error.set(this.locale.errorText(e)); },
    });
  }

  private load() {
    this.api.containers().subscribe({
      next: (l) => {
        this.list.set(l); this.error.set('');
        l.filter((c) => c.state === 'running').forEach((c) =>
          this.api.containerStats(c.id).subscribe((s) => this.stats.update((o) => ({ ...o, [c.id]: s }))));
      },
      error: (e: unknown) => this.error.set(this.locale.errorText(e)),
    });
  }
}
