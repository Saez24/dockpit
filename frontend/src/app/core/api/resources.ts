import { HttpContext, HttpResourceRef, httpResource } from '@angular/common/http';
import { DestroyRef, inject } from '@angular/core';
import { DOCUMENT } from '@angular/common';
import { NO_ELEVATION_PROMPT } from '../auth/auth.interceptor';
import { ContainerInfo } from './api.service';
import { ComposeList, parseComposeList } from './compose';
import { RegistryEntry, parseRegistryList } from './registry';
import { REGISTRIES_URL } from './registry.service';
import { COMPOSE_URL } from './compose.service';
import { DiskInfo, DockerNetwork, DockerSummary, DriveInfo } from './types';
import { parseSecretFolderList, SecretFolderList } from './secret-folder';
import { SECRET_FOLDERS_URL } from './secret-folder.service';
import { parseStackList, StackList } from './stack';
import { UPDATES_URL } from './update.service';
import { parseUpdateList, UpdateList } from './updates';
import { SETTINGS_URL, Settings, parseSettings } from './settings';

/*
 * Lesende Abfragen als `httpResource` (Injection-Kontext nötig). Die URLs stehen nur hier,
 * Komponenten benutzen `HttpClient` nie direkt. Der Auth-Interceptor greift wie gewohnt.
 */

/** `GET /api/system/disks` – höchstens alle 30 s neu laden (docs/API.md). */
export const disksResource = (): HttpResourceRef<DiskInfo[] | undefined> =>
  httpResource<DiskInfo[]>(() => '/api/system/disks');

export const drivesResource = (): HttpResourceRef<DriveInfo[] | undefined> =>
  httpResource<DriveInfo[]>(() => '/api/system/drives');

/** `GET /api/docker/summary` – höchstens alle 30 s neu laden. */
export const dockerSummaryResource = (): HttpResourceRef<DockerSummary | undefined> =>
  httpResource<DockerSummary>(() => '/api/docker/summary');

/**
 * `GET /api/docker/networks` (Session, ohne Erhöhung): Netzwerke samt IPAM, nach Name sortiert.
 * `enabled` steuert, ob überhaupt geladen wird (z. B. erst mit bearbeitbarem Formular); einmalig.
 */
export const dockerNetworksResource = (enabled: () => boolean): HttpResourceRef<DockerNetwork[] | undefined> =>
  httpResource<DockerNetwork[]>(() => (enabled() ? '/api/docker/networks' : undefined));

/** `GET /api/docker/containers`; `enabled` wie bei den Netzwerken (Standard: immer). */
export const containersResource = (enabled: () => boolean = () => true): HttpResourceRef<ContainerInfo[] | undefined> =>
  httpResource<ContainerInfo[]>(() => (enabled() ? '/api/docker/containers' : undefined));

/**
 * `GET /api/docker/stacks` (Sitzung). Enthält nur E7-Daten ohne Geheimnisse (stack-ui.md §12); die
 * Antwort wird geprüft (`parseStackList`), eine falsche Form ergibt den Fehlerzustand.
 */
export const stacksResource = (enabled: () => boolean = () => true): HttpResourceRef<StackList | undefined> =>
  httpResource<StackList>(() => (enabled() ? '/api/docker/stacks' : undefined), { parse: parseStackList });

/** `GET /api/docker/compose` (Sitzung): Stacks mit Compose, fremde Projekte und Verfügbarkeit. */
export const composeListResource = (enabled: () => boolean = () => true): HttpResourceRef<ComposeList | undefined> =>
  httpResource<ComposeList>(() => (enabled() ? COMPOSE_URL : undefined), { parse: parseComposeList });

/** `GET /api/docker/updates` (Sitzung, verlängert den Verwaltungszugriff nicht). */
export const updatesResource = (): HttpResourceRef<UpdateList | undefined> =>
  httpResource<UpdateList>(() => UPDATES_URL, { parse: parseUpdateList });

/** `GET /api/settings` (Sitzung, verlängert den Verwaltungszugriff nicht). */
export const settingsResource = (): HttpResourceRef<Settings | undefined> =>
  httpResource<Settings>(() => SETTINGS_URL, { parse: parseSettings });

/**
 * `GET /api/docker/stack-folders` (Verwaltungszugriff ohne Verlängerung, stack-folders.md §10). `owner` ist der
 * Benutzer mit Verwaltungszugriff (sonst `null`, keine Abfrage); ein Wechsel lädt neu und verwirft den Wert.
 * Kein Passwort-Dialog und kein Polling.
 */
export const secretFoldersResource = (owner: () => string | null): HttpResourceRef<SecretFolderList | undefined> =>
  httpResource<SecretFolderList>(
    () => (owner() ? { url: SECRET_FOLDERS_URL, context: new HttpContext().set(NO_ELEVATION_PROMPT, true) } : undefined),
    { parse: parseSecretFolderList },
  );

/**
 * `GET /api/registries` (Verwaltungszugriff ohne Verlängerung). `owner` wie bei den Secrets-Ordnern: ohne
 * Verwaltungszugriff keine Abfrage, und der Wert wird verworfen. Kein Passwort-Dialog und kein Polling.
 */
export const registriesResource = (owner: () => string | null): HttpResourceRef<RegistryEntry[] | undefined> =>
  httpResource<RegistryEntry[]>(
    () => (owner() ? { url: REGISTRIES_URL, context: new HttpContext().set(NO_ELEVATION_PROMPT, true) } : undefined),
    { parse: parseRegistryList },
  );

/**
 * Lädt Ressourcen alle `ms` Millisekunden neu – aber nur, solange der Tab sichtbar ist.
 * Wird der Tab nach mehr als `ms` wieder sichtbar, wird sofort nachgeladen.
 * `reload()` ist bei laufender Anfrage ein No-op, Anfragen stapeln sich also nicht.
 * Aufräumen automatisch über `DestroyRef`. Nur im Injection-Kontext aufrufen.
 */
export function reloadEvery(ms: number, ...resources: { reload(): boolean }[]): void {
  const doc = inject(DOCUMENT);
  let last = Date.now();
  const reload = () => {
    last = Date.now();
    resources.forEach((r) => r.reload());
  };
  const timer = setInterval(() => {
    if (doc.visibilityState !== 'hidden') reload();
  }, ms);
  const onVisibility = () => {
    if (doc.visibilityState !== 'hidden' && Date.now() - last >= ms) reload();
  };
  doc.addEventListener('visibilitychange', onVisibility);
  inject(DestroyRef).onDestroy(() => {
    clearInterval(timer);
    doc.removeEventListener('visibilitychange', onVisibility);
  });
}
