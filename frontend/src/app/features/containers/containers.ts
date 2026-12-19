import { afterNextRender, Component, computed, DestroyRef, ElementRef, inject, Injector, linkedSignal, signal, untracked } from '@angular/core';
import { DatePipe } from '@angular/common';
import { HttpErrorResponse } from '@angular/common/http';
import { takeUntilDestroyed, toObservable } from '@angular/core/rxjs-interop';
import { exhaustMap } from 'rxjs';
import { MatButton } from '@angular/material/button';
import { MatMenuModule } from '@angular/material/menu';
import { Router, RouterLink } from '@angular/router';
import { ApiService, ContainerAction, ContainerInfo, ContainerStats } from '../../core/api/api.service';
import { REMOVABLE_STATES } from '../../core/api/container-remove';
import { containersResource, reloadEvery, stacksResource } from '../../core/api/resources';
import { isStackName } from '../../core/api/stack';
import { ContainerUpdate } from '../../core/api/updates';
import { AuthService } from '../../core/auth/auth.service';
import { LocaleService } from '../../core/i18n/locale.service';
import { ConfirmService } from '../../shared/confirm-dialog/confirm.service';
import { EditAvailability } from './edit-availability';
import { UpdateBar } from './update/update-bar';
import { UpdateNotice } from './update/update-notice';
import { injectUpdates } from './update/update-state';
import { UpdateStatusView } from './update/update-status';
import { RemoveLauncher, RemoveOutcome } from './remove/remove-launcher';
import { Bar } from '../../shared/bar/bar';
import { ContainerStatus } from '../../shared/container-status/container-status';
import { BytesPipe, PctPipe } from '../../shared/format/unit-pipes';

/** Name aus dem Router-State nach dem Anlegen (Docker-Namensform), sonst keine Meldung. */
const CREATED_NAME = /^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,62}$/;
/** Name aus dem Router-State nach dem Entfernen (Bearbeiten-Seite), Docker-Namensregel. */
const REMOVED_NAME = /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/;

/** Befunde eines verweigerten Starts: höchstens so viele anzeigen, Codes nur in dieser Form. */
const VIOLATIONS_MAX = 20;
const VIOLATION_CODE = /^[a-z][a-z0-9_]{0,63}$/;

/** Container-Liste und Stats alle 5 s, nur bei sichtbarem Tab. */
export const CONTAINERS_REFRESH_MS = 5000;
const CONTAINER_STACKS_REFRESH_MS = 30000;

/**
 * Vorschau dessen, was dockpitd an die Docker Engine API sendet (backend/internal/docker: `Do`).
 * Ohne `t`-Parameter: Docker nutzt das Stoppsignal und die Wartezeit des Containers (Standard 10 s).
 */
export function containerActionPreview(c: ContainerInfo, action: Exclude<ContainerAction, 'start'>): string[] {
  return [`POST /containers/${c.id}/${action}`];
}

@Component({
  imports: [Bar, BytesPipe, ContainerStatus, DatePipe, MatButton, MatMenuModule, PctPipe, RouterLink, UpdateBar, UpdateStatusView],
  styles: `
    .stack a { color: var(--text); text-decoration: underline; }
    .scroll-x { overflow-x: auto; padding: 0; }
    .alert { display: flex; align-items: center; gap: .75rem; flex-wrap: wrap; }
    .warn { color: var(--warn); }
    ul.err { margin: 0; padding-inline-start: 1.25rem; }
    .page-head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: .75rem; margin-bottom: 1rem; }
    .page-head h2 { margin: 0; }
    .page-head h2:focus { outline: none; }
    .menu-divider { margin: .25rem 0; border-top: 1px solid var(--border); }
    .remove-item:not([aria-disabled='true']) { color: var(--bad); }
    .create-action { display: grid; justify-items: end; gap: .25rem; }
    .create-action a, .create-action button { min-block-size: 44px; border-radius: 12px; }
    .create-action svg { inline-size: 1.1rem; block-size: 1.1rem; margin-inline-end: .35rem; }
    table { inline-size: 100%; min-inline-size: 86rem; table-layout: fixed; margin: 0; }
    .col-version { width: 15rem; }
    .col-stack { width: 10rem; }
    .col-network { width: 11rem; }
    .col-addresses { width: 17rem; }
    .col-metrics { width: 13rem; }
    .col-ports { width: 7rem; }
    th, td { padding: .55rem .6rem; text-align: start; vertical-align: top; font-size: smaller;}
    thead { background: var(--bg); }
    tbody tr + tr { border-top: 1px solid var(--border); }
    .identity { font-weight: 600; overflow-wrap: anywhere; }
    .image { max-inline-size: 24rem; overflow-wrap: anywhere; font-weight: 400; }
    .network { min-block-size: 2lh; }
    .network + .network { margin-top: .4rem; }
    .stack, .network { overflow-wrap: anywhere; }
    .network-address { font-variant-numeric: tabular-nums; }
    .cpu { display: flex; align-items: center; gap: .5rem; }
    .cpu app-bar { flex: 1; min-inline-size: 0; }
    .ram { margin-top: .25rem; }
    .metric { font-variant-numeric: tabular-nums; white-space: nowrap; }
    .container-heading { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: .65rem; align-items: start; }
    .container-icon {
      display: grid;
      place-items: center;
      inline-size: 44px;
      block-size: 44px;
      padding: 0;
      border-radius: 12px;
      background: var(--accent-bg);
      color: var(--accent);
      font: inherit;
    }
    .container-icon:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
    .menu-icon { inline-size: 1.1rem; block-size: 1.1rem; flex: none; }
    .mat-mdc-menu-item .menu-icon { margin-inline-end: .65rem; vertical-align: middle; }
    details { margin-top: .4rem; font-size: .65rem; font-weight: 400; }
    summary { cursor: pointer; color: var(--muted); }
    dl { margin: .4rem 0 0; }
    dt { font-weight: 600; font-size: smaller;}
    dd { margin: 0 0 .35rem; overflow-wrap: anywhere; font-size: smaller;}
  `,
  template: `
    <header class="page-head">
      <h2 id="containers-title" tabindex="-1">{{ locale.t('containers.title') }}</h2>
      <!-- Nur Container-Aktionen; Stacks werden ein eigener Hauptmenüpunkt, kein Button in dieser Leiste. -->
      <div class="create-action">
        @if (availability.unavailable()) {
          <!-- Fokussierbar gesperrt, damit der Grund per Tastatur und Screenreader erreichbar ist. -->
          <button matButton="filled" type="button" data-action="create" disabled disabledInteractive
            [attr.aria-label]="locale.t('containers.newAria')" aria-describedby="container-create-hint">
            <svg viewBox="0 0 24 24" aria-hidden="true" focusable="false">
              <path d="M12 5v14M5 12h14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" />
            </svg>
            {{ locale.t('containers.new') }}
          </button>
          <small id="container-create-hint" class="muted">{{ locale.t('containers.newUnavailable') }}</small>
        } @else {
          <a matButton="filled" routerLink="/containers/new" data-action="create" [attr.aria-label]="locale.t('containers.newAria')">
            <svg viewBox="0 0 24 24" aria-hidden="true" focusable="false">
              <path d="M12 5v14M5 12h14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" />
            </svg>
            {{ locale.t('containers.new') }}
          </a>
        }
      </div>
    </header>
    <!-- Region bleibt immer im DOM, damit Screenreader neue Meldungen zuverlässig ansagen. -->
    <div role="alert" class="alerts">
      @if (actionError()) {
        <p class="alert"><span class="err">{{ actionError() }}</span>
          @if (actionStack(); as stack) {
            <a [routerLink]="['/stacks', stack]">{{ locale.t('stacks.integration.openEditor') }}</a>
          }
          <button type="button" (click)="clearAction()">{{ locale.t('containers.dismissError') }}</button></p>
        @if (actionDetails().length) {
          <ul class="err" data-violations>
            @for (text of actionDetails(); track $index) { <li>{{ text }}</li> }
          </ul>
        }
      }
      @if (loadError()) { <p class="err">{{ loadError() }}</p> }
    </div>
    <div role="status">
      @if (initialLoading()) { <p class="muted">{{ locale.t('common.loading') }}</p> }
      @if (createdName()) { <p data-created>{{ locale.format('containers.createdNotice', { name: createdName() }) }}</p> }
      @if (removedName()) {
        <p class="alert" data-removed>{{ locale.format('containers.removedNotice', { name: removedName() }) }}
          <button type="button" (click)="removedName.set('')">{{ locale.t('containers.dismissError') }}</button></p>
      }
      @for (entry of updateNotice.entries(); track entry.id) {
        <p class="alert" data-update-notice><span class="warn">{{ entry.text }}</span>
          <button type="button" (click)="updateNotice.clear(entry.id)">{{ locale.t('containers.dismissError') }}</button></p>
      }
      @if (actionWarning()) {
        <p class="alert" data-unverified><span class="warn">{{ actionWarning() }}</span>
          <button type="button" (click)="actionWarning.set('')">{{ locale.t('containers.dismissError') }}</button></p>
      }
    </div>
    <app-update-bar [data]="updates.data()" [failed]="updates.failed()" (started)="updates.markRunning()"
      (consent)="allowChecks()" />
    <div class="card scroll-x" tabindex="0" role="region" [attr.aria-label]="locale.t('containers.title')">
      <table>
        <colgroup>
          <col />
          <col class="col-version" />
          <col class="col-stack" />
          <col class="col-network" />
          <col class="col-addresses" />
          <col class="col-ports" />
          <col class="col-metrics" />
        </colgroup>
        <thead><tr>
          <th>{{ locale.t('containers.colName') }}</th><th>{{ locale.t(updates.data()?.enabled ? 'containers.colVersionUpdate' : 'containers.colVersion') }}</th>
          <th>{{ locale.t('containers.colComposeProject') }}</th><th>{{ locale.t('containers.colNetworks') }}</th>
          <th>{{ locale.t('containers.colAddresses') }}</th><th>{{ locale.t('containers.colPorts') }}</th>
          <th>{{ locale.t('containers.colMetrics') }}</th>
        </tr></thead>
        <tbody>
          @for (c of rows(); track c.id) {
            @let running = c.state === 'running';
            @let s = running ? stats()[c.id] : undefined;
            @let name = containerName(c);
            @let update = updates.data()?.enabled ? updates.byId().get(c.id) : undefined;
            <tr>
              <td class="identity">
                <div class="container-heading">
                  <button type="button" class="container-icon" [matMenuTriggerFor]="actionsMenu"
                    [attr.aria-label]="locale.format('containers.menuLabel', { name })">
                    {{ initials(name) }}
                  </button>
                  <div>
                    {{ name }}
                    <app-container-status [attr.title]="c.status" [state]="running ? 'running' : 'exited'"
                      [label]="locale.t(running ? 'containers.started' : 'containers.stopped')"
                      [health]="running && c.status.includes('(healthy)') ? 'healthy' : 'none'"
                      [healthLabel]="locale.t('containers.healthy')" />
                    <div class="muted image">{{ c.image }}</div>
                    @if (c.created || c.ports?.length || c.mounts?.length) {
                      <details>
                        <summary>{{ locale.t('containers.details') }}</summary>
                        <dl>
                          <dt>{{ locale.t('containers.id') }}</dt><dd>{{ c.id }}</dd>
                          @if (c.created) {
                            <dt>{{ locale.t('containers.created') }}</dt><dd>{{ c.created * 1000 | date:'dd.MM.yyyy HH:mm' }}</dd>
                          }
                          @if (c.ports?.length) {
                            <dt>{{ locale.t('containers.colPorts') }}</dt>
                            @for (port of c.ports; track $index) {
                              <dd>@if (port.publicPort) { {{ port.ip }}{{ port.ip ? ' · ' : '' }}{{ port.publicPort }} → }{{ port.privatePort }}/{{ port.type }}</dd>
                            }
                          }
                          @if (c.mounts?.length) {
                            <dt>{{ locale.t('containers.mounts') }}</dt>
                            @for (mount of c.mounts; track $index) {
                              <dd>{{ mount.source }} → {{ mount.destination }}</dd>
                            }
                          }
                        </dl>
                      </details>
                    }
                  </div>
                </div>
                <mat-menu #actionsMenu="matMenu">
                  <ng-template matMenuContent>
                    @if (running) {
                      <button type="button" mat-menu-item [disabled]="busy()" (click)="act(c, 'stop')"
                        [attr.aria-label]="locale.format('containers.ariaStop', { name })">
                        <svg class="menu-icon" viewBox="0 0 24 24" aria-hidden="true" focusable="false">
                          <rect fill="currentColor" x="5" y="5" width="14" height="14" rx="2" />
                        </svg>
                        {{ locale.t('containers.actionStop') }}
                      </button>
                      <button type="button" mat-menu-item [disabled]="busy()" (click)="act(c, 'restart')"
                        [attr.aria-label]="locale.format('containers.ariaRestart', { name })">
                        <svg class="menu-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"
                          stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">
                          <path d="M20 5v5h-5M20 10a8 8 0 1 0 .2 4" />
                        </svg>
                        {{ locale.t('containers.actionRestart') }}
                      </button>
                    } @else {
                      <button type="button" mat-menu-item [disabled]="busy()" (click)="act(c, 'start')"
                        [attr.aria-label]="locale.format('containers.ariaStart', { name })">
                        <svg class="menu-icon" viewBox="0 0 24 24" aria-hidden="true" focusable="false">
                          <path fill="currentColor" d="m8 5 12 7-12 7z" />
                        </svg>
                        {{ locale.t('containers.actionStart') }}
                      </button>
                    }
                    @if (managedStack(c); as project) {
                      <a mat-menu-item data-action="edit" [routerLink]="['/stacks', project]"
                        [queryParams]="stackEditorParams(project, c)">{{ locale.t('stacks.integration.openEditor') }}</a>
                    } @else {
                      <!-- Gesperrt, aber fokussierbar (disabledInteractive): der Grund steht im Text. -->
                      <button type="button" mat-menu-item data-action="edit" disabledInteractive
                        [disabled]="busy() || !!c.composeProject || editBlocked(c)" (click)="edit(c)">
                        <svg class="menu-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"
                          stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">
                          <path d="m3 21 4-.9L20 7l-3-3L4 17zM14.5 6.5l3 3" />
                        </svg>
                        {{ locale.t(c.composeProject ? 'containers.editCompose' : editBlocked(c) ? 'containers.editUnavailable' : 'containers.edit') }}
                      </button>
                    }
                    <!-- Swarm und Policy-Befunde kennt erst die Inspektion: die Seite nennt dann die Gründe. -->
                    <button type="button" mat-menu-item data-action="duplicate" disabledInteractive
                      [disabled]="busy() || !!c.composeProject || editBlocked(c)" (click)="duplicate(c)">
                      <svg class="menu-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"
                        stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">
                        <rect x="9" y="9" width="11" height="11" rx="2" /><path d="M5 15V6a2 2 0 0 1 2-2h8" />
                      </svg>
                      {{ locale.t(c.composeProject ? 'containers.duplicateCompose' : editBlocked(c) ? 'containers.duplicateUnavailable' : 'containers.duplicate') }}
                    </button>
                    <!-- Nur gestoppte Container ohne Stack; Swarm und alles Weitere prüft der Helper (remove_refused). -->
                    @if (update?.origin && update?.ref && canElevate()) {
                      <button type="button" mat-menu-item data-action="revoke" (click)="revokeChecks(update!)">
                        {{ locale.t('updates.revoke') }}
                      </button>
                    }
                    <div class="menu-divider" role="separator"></div>
                    <button type="button" mat-menu-item class="remove-item" data-action="remove" disabledInteractive
                      [disabled]="busy() || !!c.composeProject || !removable(c)" (click)="remove(c)">
                      <svg class="menu-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"
                        stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">
                        <path d="M4 7h16M10 11v6M14 11v6M6 7l1 13h10l1-13M9 7V4h6v3" />
                      </svg>
                      {{ locale.t(c.composeProject ? 'containers.removeCompose' : !removable(c) ? 'containers.removeRunning' : 'containers.remove') }}
                    </button>
                  </ng-template>
                </mat-menu>
              </td>
              <td>
                <div class="image">{{ imageVersion(c.image) }}</div>
                @if (update) {
                  <app-update-status [update]="update" [canAllow]="canElevate()" (allow)="allowChecks(update.ref)"
                    [canUpdate]="canElevate() && !c.composeProject" [busy]="busy()" (updateRequested)="updateContainer(update)" />
                }
              </td>
              <td class="stack">
                @if (managedStack(c); as project) {
                  <a [routerLink]="['/stacks', project]">{{ project }}</a>
                } @else if (c.composeProject) {
                  {{ c.composeProject }}
                  @if (stackList.hasValue()) {
                    <div class="muted">{{ locale.t('stacks.integration.unmanaged') }}</div>
                  }
                } @else {
                  {{ locale.t('common.noValue') }}
                }
              </td>
              <td>
                @for (network of c.networks; track network.name) {
                  <div class="network">{{ network.name }}</div>
                } @empty {
                  <span class="muted">{{ locale.t('common.noValue') }}</span>
                }
              </td>
              <td class="muted network-address">
                @for (network of c.networks; track network.name) {
                  <div class="network">
                    <div>{{ network.ip || locale.t('common.noValue') }}</div>
                    @if (network.mac) { <div>{{ network.mac }}</div> }
                  </div>
                } @empty {
                  <span>{{ locale.t('common.noValue') }}</span>
                }
              </td>
              <td class="muted">{{ ports(c) }}</td>
              <td class="metric">
                @if (s) {
                  <div class="cpu">
                    <span>{{ s.cpuPercent | pct: 1 }}</span>
                    <app-bar [value]="s.cpuPercent" [label]="locale.format('containers.cpuLabel', { name })"
                      [warnAt]="40" [badAt]="80" />
                  </div>
                  <div class="ram">{{ s.memUsageBytes | bytes }}
                    @if (s.memLimitBytes > 0) { <span class="muted">/ {{ s.memLimitBytes | bytes }}</span> }
                  </div>
                } @else {
                  {{ locale.t('common.noValue') }}
                }
              </td>
            </tr>
          } @empty {
            @if (loaded()) {
              <tr><td colspan="7" class="muted">{{ locale.t('containers.empty') }}</td></tr>
            }
          }
        </tbody>
      </table>
    </div>`,
})
export class Containers {
  private readonly api = inject(ApiService);
  private readonly router = inject(Router);
  protected readonly availability = inject(EditAvailability);
  private readonly destroyRef = inject(DestroyRef);
  private readonly confirm = inject(ConfirmService);
  private readonly remover = inject(RemoveLauncher);
  private readonly injector = inject(Injector);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);
  protected readonly locale = inject(LocaleService);

  private readonly list = containersResource();
  protected readonly stackList = stacksResource();
  private readonly stacksByName = computed(() => new Map(
    (this.stackList.hasValue() ? this.stackList.value()?.stacks ?? [] : []).map(stack => [stack.name, stack]),
  ));
  /** Letzte erfolgreich geladene Liste – bleibt bei Lade-/Refresh-Fehlern stehen. */
  protected readonly rows = linkedSignal<ContainerInfo[] | undefined, ContainerInfo[]>({
    source: () => (this.list.hasValue() ? this.list.value() : undefined),
    computation: (value, prev) => value ?? prev?.value ?? [],
  });
  protected readonly loaded = computed(() => this.list.hasValue());
  protected readonly initialLoading = computed(() =>
    this.list.isLoading() && !this.loaded() && !this.loadError(),
  );

  protected readonly stats = signal<Record<string, ContainerStats>>({});
  protected readonly updates = injectUpdates();
  private readonly auth = inject(AuthService);
  protected readonly canElevate = this.auth.canElevate;
  protected readonly updateNotice = inject(UpdateNotice);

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
   * Fehler einer Aktion (Start/Stopp/Neustart, Dialog bzw. Bearbeitungsseite nicht ladbar). Wird **nicht** vom
   * Refresh gelöscht – nur durch eine erfolgreiche Folgeaktion oder „Meldung schließen“.
   */
  protected readonly actionError = signal('');
  protected readonly actionStack = signal<string | null>(null);
  /** Befunde eines verweigerten geprüften Starts (image-pull §10.2), als Texte. */
  protected readonly actionDetails = signal<string[]>([]);
  /** Hinweis nach `200 {"result":"unverified"}`: gestartet, aber Mounts ungeprüft (IP-7). */
  protected readonly actionWarning = signal('');
  /** Erfolgsmeldung nach dem Anlegen (Router-State `created` der Anlegen-Seite). */
  protected readonly createdName = signal('');
  /** Erfolgsmeldung nach dem Entfernen (Dialog in der Liste oder Router-State der Bearbeiten-Seite). */
  protected readonly removedName = signal('');
  protected readonly busy = signal(false);

  /** Von der Bearbeitungsseite gemeldet (`edit_unsupported`): Menüeintrag gesperrt. */
  protected editBlocked(c: ContainerInfo): boolean {
    return this.availability.unavailable() || this.availability.unsupported().has(c.id);
  }

  constructor() {
    const state = untracked(() => this.router.currentNavigation())?.extras.state;
    const created = state?.['created'];
    if (typeof created === 'string' && CREATED_NAME.test(created)) {
      // Erst nach dem ersten Rendern setzen: die Statusregion steht dann schon und sagt die Meldung an.
      afterNextRender(() => this.createdName.set(created));
    }
    const removed = state?.['removed'];
    if (typeof removed === 'string' && REMOVED_NAME.test(removed)) {
      afterNextRender(() => {
        this.removedName.set(removed);
        this.focusTitle();
      });
    }
    reloadEvery(CONTAINERS_REFRESH_MS, this.list);
    reloadEvery(CONTAINER_STACKS_REFRESH_MS, this.stackList);
    toObservable(this.rows).pipe(
      // A list refresh must not supersede a batch that is still sampling Docker.
      exhaustMap((rows) => {
        const ids = rows.filter((c) => c.state === 'running').map((c) => c.id);
        const running = new Set(ids);
        this.stats.update((current) => Object.fromEntries(
          Object.entries(current).filter(([id]) => running.has(id)),
        ));
        return this.api.containerStatsFor(ids);
      }),
      takeUntilDestroyed(),
    ).subscribe(([id, sample]) => this.stats.update((current) => ({ ...current, [id]: sample })));
  }

  /** Zustimmung für eine Referenz oder, ohne Angabe, Auswahl aus allen unbestätigten. */
  protected allowChecks(ref?: string) {
    const refs = ref ? [ref] : [...new Set((this.updates.data()?.containers ?? [])
      .filter((u) => u.code === 'origin_unconfirmed' && u.ref).map((u) => u.ref))];
    return this.openOrigins(true, refs);
  }

  protected revokeChecks(update: ContainerUpdate) {
    return this.openOrigins(false, [update.ref]);
  }

  private async openOrigins(allowed: boolean, refs: string[]) {
    if (!refs.length) return;
    try {
      const { openOriginsDialog } = await import('./update/origins-dialog');
      if (this.destroyRef.destroyed) return;
      const saved = await openOriginsDialog(this.injector, { allowed, refs });
      // Der Auslöser „Prüfen erlauben“ verschwindet danach: Fokus auf die Seitenüberschrift.
      if (saved && allowed && !this.destroyRef.destroyed) this.focusTitle();
    } catch (error) {
      // Dialog-Chunk nicht ladbar (Netz, neue Version).
      if (!this.destroyRef.destroyed) this.actionError.set(this.locale.errorText(error));
      return;
    }
    // Auch nach Abbruch oder Fehler im Dialog: Der Stand kann veraltet sein.
    if (!this.destroyRef.destroyed) this.updates.reload();
  }

  /** „Aktualisieren“ (container-update.md §8.1): Erhöhung, dann Dialog (lazy). */
  protected async updateContainer(update: ContainerUpdate) {
    if (this.busy() || update.status !== 'update_available') return;
    this.busy.set(true);
    let sent = false;
    try {
      if (!(await this.auth.requestElevation())) return;
      const { openUpdateDialog } = await import('./update/update-dialog');
      if (this.destroyRef.destroyed) return;
      sent = await openUpdateDialog(this.injector, { id: update.id, name: update.name, remoteDigest: update.remoteDigest });
    } catch (error) {
      // Dialog-Chunk nicht ladbar (Netz, neue Version).
      if (!this.destroyRef.destroyed) this.actionError.set(this.locale.errorText(error));
      return;
    } finally {
      this.busy.set(false);
    }
    if (this.destroyRef.destroyed) return;
    this.list.reload();
    this.updates.reload();
    // Zeile und Knopf werden ersetzt: Fokus nicht im Dokument verlieren.
    if (sent) this.focusTitle();
  }

  protected managedStack(c: ContainerInfo): string | null {
    const project = c.composeProject;
    return isStackName(project) && project !== 'new' && this.stacksByName().has(project) ? project : null;
  }

  protected stackEditorParams(project: string, c: ContainerInfo): { service: string } | null {
    const service = this.stacksByName().get(project)?.services.find(entry =>
      c.names?.some(name => name.replace(/^\//, '') === entry.containerName),
    );
    return service ? { service: service.service } : null;
  }

  protected containerName(c: ContainerInfo): string {
    return c.names?.[0] ?? c.id;
  }

  protected initials(name: string): string {
    const [first = '', second] = name.split(/[-_.\s]+/).filter(Boolean);
    return (second ? first[0] + second[0] : first.slice(0, 2)).toUpperCase();
  }

  protected imageVersion(image: string): string {
    const digestIndex = image.indexOf('@');
    if (digestIndex !== -1) return image.slice(digestIndex + 1);
    if (image.startsWith('sha256:')) return image;
    const tagIndex = image.lastIndexOf(':');
    if (tagIndex > image.lastIndexOf('/')) return image.slice(tagIndex + 1);
    return image ? 'latest' : this.locale.t('common.noValue');
  }

  protected ports(c: ContainerInfo): string {
    return c.ports?.filter((p) => p.publicPort).map((p) => `${p.publicPort}→${p.privatePort}`).join(', ') ?? '';
  }

  protected async edit(c: ContainerInfo) {
    if (this.busy() || c.composeProject || this.editBlocked(c)) return;
    try {
      // Eigene Seite (lazy Chunk); beim Zurückkommen lädt die Liste neu.
      await this.router.navigate(['/containers', c.id, 'edit']);
    } catch (error) {
      // Chunk nicht ladbar (Netz, neue Version): Meldung in der Liste.
      if (!this.destroyRef.destroyed) this.actionError.set(this.locale.errorText(error));
    }
  }

  /** Duplizieren: Anlegen-Seite mit der Vorlage (`/containers/new?from=<id>`). */
  protected async duplicate(c: ContainerInfo) {
    if (this.busy() || c.composeProject || this.editBlocked(c)) return;
    try {
      await this.router.navigate(['/containers/new'], { queryParams: { from: c.id } });
    } catch (error) {
      if (!this.destroyRef.destroyed) this.actionError.set(this.locale.errorText(error));
    }
  }

  /** Entfernen nur im gestoppten Zustand (Spec §12); maßgeblich bleibt die Prüfung im Helper. */
  protected removable(c: ContainerInfo): boolean {
    return REMOVABLE_STATES.includes(c.state);
  }

  /**
   * „Entfernen…“: Erhöhung, Vorschau, Dialog (lazy). Danach Liste neu laden; „Stoppen“ aus dem
   * Dialog startet die normale Stopp-Bestätigung (eigener Klick, nie automatisch).
   */
  protected async remove(c: ContainerInfo) {
    if (this.busy() || c.composeProject || !this.removable(c)) return;
    this.actionStack.set(null);
    this.busy.set(true);
    let outcome: RemoveOutcome;
    try {
      outcome = await this.remover.open({ id: c.id, name: this.containerName(c), canStop: true });
    } catch (error) {
      // Dialog-Chunk nicht ladbar (Netz, neue Version).
      if (!this.destroyRef.destroyed) this.actionError.set(this.locale.errorText(error));
      return;
    } finally {
      this.busy.set(false);
    }
    if (this.destroyRef.destroyed) return;
    switch (outcome.kind) {
      case 'removed':
        this.clearAction();
        this.actionWarning.set('');
        this.removedName.set(outcome.name);
        this.list.reload();
        // Die Zeile (und ihr Menü-Auslöser) verschwindet: Fokus auf die Seitenüberschrift (D-13).
        afterNextRender(() => this.focusTitle(), { injector: this.injector });
        break;
      case 'uncertain':
        this.actionWarning.set(outcome.text);
        this.list.reload();
        break;
      case 'gone':
        this.showRemoveError(outcome.text);
        this.list.reload();
        break;
      case 'failed':
        this.showRemoveError(outcome.text);
        this.actionStack.set(outcome.stack ?? null);
        break;
      case 'stop':
        await this.act(c, 'stop');
        break;
    }
  }

  private focusTitle() {
    (this.host.nativeElement.querySelector('#containers-title') as HTMLElement | null)?.focus();
  }

  private showRemoveError(text: string) {
    this.removedName.set('');
    this.actionError.set(text);
    this.actionDetails.set([]);
  }

  protected async act(c: ContainerInfo, a: ContainerAction) {
    if (this.busy()) return;
    this.busy.set(true);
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
      this.actionWarning.set('');
      const result = await this.api.containerAction(c.id, a);
      this.clearAction();
      if (result === 'unverified') this.actionWarning.set(this.locale.format('containers.startUnverified', { name: this.containerName(c) }));
      this.list.reload();
    } catch (e) {
      await this.showActionError(e, a);
    } finally {
      this.busy.set(false);
    }
  }

  protected clearAction() {
    this.actionError.set('');
    this.actionStack.set(null);
    this.actionDetails.set([]);
  }

  /**
   * Geprüfter Start/Neustart (image-pull §10.2): `422 policy_violation` → „Start verweigert“ mit
   * Befunden (Texte über den Befund-Katalog der Bearbeitung, nur bei Bedarf geladen).
   */
  private async showActionError(e: unknown, a: ContainerAction) {
    this.actionStack.set(null);
    const body = e instanceof HttpErrorResponse && a !== 'stop' ? e.error as Record<string, unknown> | null : null;
    let details: string[] = [];
    let text = this.locale.errorText(e);
    if (body?.['error'] === 'policy_violation') {
      text = this.locale.t('containers.startRefused');
      details = await this.violationTexts(body['violations']).catch(() => []);
    } else if (body?.['error'] === 'edit_unsupported') {
      text = this.locale.t(hasViolation(body['violations'], 'restart_stop_timeout')
        ? 'containers.restartStopTimeout' : 'containers.startUnsupported');
    }
    if (this.destroyRef.destroyed) return;
    this.actionError.set(text);
    this.actionDetails.set(details);
  }

  private async violationTexts(raw: unknown): Promise<string[]> {
    if (!Array.isArray(raw)) return [];
    const valid = raw.slice(0, VIOLATIONS_MAX).filter((v): v is { code: string; path?: string } =>
      typeof v === 'object' && v !== null && typeof v.code === 'string' && VIOLATION_CODE.test(v.code)
      && (v.path === undefined || (typeof v.path === 'string' && v.path.length <= 512)));
    if (!valid.length) return [];
    const { violationMessage } = await import('./edit/edit-spec.validators');
    const texts = valid.map((v) => {
      const msg = violationMessage({ code: v.code, path: v.path ?? '' });
      return this.locale.has(msg.key) ? this.locale.format(msg.key, msg.params) : this.locale.t('form.invalid');
    });
    return [...new Set(texts)];
  }
}

/** Ob die Befundliste einer Fehlerantwort den Code `code` enthält (Eingabe ungeprüft). */
function hasViolation(raw: unknown, code: string): boolean {
  return Array.isArray(raw) && raw.slice(0, VIOLATIONS_MAX).some((v) =>
    typeof v === 'object' && v !== null && (v as { code?: unknown }).code === code);
}
