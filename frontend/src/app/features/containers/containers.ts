import { Component, computed, inject, linkedSignal, resource, signal } from '@angular/core';
import { ApiService, ContainerAction, ContainerInfo, ContainerStats } from '../../core/api/api.service';
import { containersResource, reloadEvery } from '../../core/api/resources';
import { LocaleService } from '../../core/i18n/locale.service';
import { ConfirmService } from '../../shared/confirm-dialog/confirm.service';
import { BytesPipe, PctPipe } from '../../shared/format/unit-pipes';

/** Container-Liste und Stats alle 5 s, nur bei sichtbarem Tab. */
export const CONTAINERS_REFRESH_MS = 5000;

/**
 * Vorschau dessen, was dockpitd an die Docker Engine API sendet (backend/internal/docker: `Do`).
 * Ohne `t`-Parameter: Docker nutzt das Stoppsignal und die Wartezeit des Containers (Standard 10 s).
 */
export function containerActionPreview(c: ContainerInfo, action: Exclude<ContainerAction, 'start'>): string[] {
  return [`POST /containers/${c.id}/${action}`];
}

@Component({
  imports: [BytesPipe, PctPipe],
  styles: `
    .scroll-x { overflow-x: auto; }
    .alert { display: flex; align-items: center; gap: .75rem; flex-wrap: wrap; }
  `,
  template: `
    <h2>{{ locale.t('containers.title') }}</h2>
    <!-- Region bleibt immer im DOM, damit Screenreader neue Meldungen zuverlässig ansagen. -->
    <div role="alert" class="alerts">
      @if (actionError()) {
        <p class="alert"><span class="err">{{ actionError() }}</span>
          <button type="button" (click)="actionError.set('')">{{ locale.t('containers.dismissError') }}</button></p>
      }
      @if (loadError()) { <p class="err">{{ loadError() }}</p> }
    </div>
    <div role="status">
      @if (initialLoading()) { <p class="muted">{{ locale.t('common.loading') }}</p> }
    </div>
    <div class="card scroll-x">
      <table>
        <thead><tr>
          <th>{{ locale.t('containers.colName') }}</th><th>{{ locale.t('containers.colImage') }}</th>
          <th>{{ locale.t('containers.colStatus') }}</th><th>{{ locale.t('containers.colCpu') }}</th>
          <th>{{ locale.t('containers.colRam') }}</th><th>{{ locale.t('containers.colPorts') }}</th>
          <th>{{ locale.t('containers.colActions') }}</th>
        </tr></thead>
        <tbody>
          @for (c of rows(); track c.id) {
            @let s = stats()[c.id];
            @let name = containerName(c);
            <tr>
              <td>{{ name }}</td>
              <td class="muted">{{ c.image }}</td>
              <td [class.err]="c.state !== 'running'">{{ c.status }}</td>
              <td>{{ s ? (s.cpuPercent | pct: 1) : locale.t('common.noValue') }}</td>
              <td>{{ s ? (s.memUsageBytes | bytes) : locale.t('common.noValue') }}</td>
              <td class="muted">{{ ports(c) }}</td>
              <td>
                @if (c.state === 'running') {
                  <button [disabled]="busy()" (click)="act(c, 'restart')"
                    [attr.aria-label]="locale.format('containers.ariaRestart', { name })">{{ locale.t('containers.actionRestart') }}</button>
                  <button [disabled]="busy()" (click)="act(c, 'stop')"
                    [attr.aria-label]="locale.format('containers.ariaStop', { name })">{{ locale.t('containers.actionStop') }}</button>
                } @else {
                  <button [disabled]="busy()" (click)="act(c, 'start')"
                    [attr.aria-label]="locale.format('containers.ariaStart', { name })">{{ locale.t('containers.actionStart') }}</button>
                }
              </td>
            </tr>
          } @empty {
            @if (loaded()) { <tr><td colspan="7" class="muted">{{ locale.t('containers.empty') }}</td></tr> }
          }
        </tbody>
      </table>
    </div>`,
})
export class Containers {
  private readonly api = inject(ApiService);
  private readonly confirm = inject(ConfirmService);
  protected readonly locale = inject(LocaleService);

  private readonly list = containersResource();
  /** Letzte erfolgreich geladene Liste – bleibt bei Lade-/Refresh-Fehlern stehen. */
  protected readonly rows = linkedSignal<ContainerInfo[] | undefined, ContainerInfo[]>({
    source: () => (this.list.hasValue() ? this.list.value() : undefined),
    computation: (value, prev) => value ?? prev?.value ?? [],
  });
  protected readonly loaded = computed(() => this.list.hasValue());
  protected readonly initialLoading = computed(() =>
    this.list.isLoading() && !this.loaded() && !this.loadError(),
  );

  /** Neue Liste (neues Array) → Stats der laufenden Container neu laden. */
  private readonly statsRes = resource({
    params: () => (this.list.hasValue() ? this.list.value().filter((c) => c.state === 'running').map((c) => c.id) : undefined),
    loader: ({ params }) => this.api.containerStatsFor(params),
  });
  /** Während des Nachladens die alten Stats zeigen (kein Flackern auf „–“). */
  protected readonly stats = linkedSignal<Record<string, ContainerStats> | undefined, Record<string, ContainerStats>>({
    source: () => (this.statsRes.hasValue() ? this.statsRes.value() : undefined),
    computation: (value, prev) => value ?? prev?.value ?? {},
  });

  /**
   * Fehler beim (periodischen) Laden der Liste: spiegelt den aktuellen Zustand und
   * verschwindet erst nach einem erfolgreichen Refresh. Während eines Refreshs bleibt der
   * alte Text stehen, damit die Alert-Region nicht alle 5 s neu angesagt wird.
   */
  protected readonly loadError = linkedSignal<{ status: string; error: unknown }, string>({
    source: () => ({ status: this.list.status(), error: this.list.error() }),
    computation: ({ status, error }, prev) => {
      if (status === 'error') return this.locale.errorText(error);
      if (status === 'resolved' || status === 'local') return '';
      return prev?.value ?? '';
    },
  });

  /**
   * Fehler einer Aktion (Start/Stopp/Neustart, Dialog nicht ladbar). Wird **nicht** vom
   * Refresh gelöscht – nur durch eine erfolgreiche Folgeaktion oder „Meldung schließen“.
   */
  protected readonly actionError = signal('');
  protected readonly busy = signal(false);

  constructor() {
    reloadEvery(CONTAINERS_REFRESH_MS, this.list);
  }

  protected containerName(c: ContainerInfo): string {
    return c.names?.[0] ?? c.id;
  }

  protected ports(c: ContainerInfo): string {
    return c.ports?.filter((p) => p.publicPort).map((p) => `${p.publicPort}→${p.privatePort}`).join(', ') ?? '';
  }

  protected async act(c: ContainerInfo, a: ContainerAction) {
    this.busy.set(true); // kein zweiter Klick, solange Dialog oder Anfrage laufen
    try {
      if (a !== 'start') {
        const name = this.containerName(c);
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
        if (ok === null) this.actionError.set(this.locale.t('errors.unknown'));
        if (ok !== true) return;
      }
      await this.api.containerAction(c.id, a);
      this.actionError.set('');
      this.list.reload();
    } catch (e) {
      this.actionError.set(this.locale.errorText(e));
    } finally {
      this.busy.set(false);
    }
  }
}
