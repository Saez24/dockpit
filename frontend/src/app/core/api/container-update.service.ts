import { HttpClient, HttpContext } from '@angular/common/http';
import { Service, inject } from '@angular/core';
import { firstValueFrom, map, Observable } from 'rxjs';
import { NO_ELEVATION_PROMPT } from '../auth/auth.interceptor';
import { ContainerEditService } from './container-edit.service';
import { parseUpdatePreview, UpdateApplyRequest, UpdatePreview, UpdatePreviewRequest } from './container-update';
import { EditApplyResponse, EditJobStatus } from './edit-spec';
import { UPDATES_URL } from './update.service';
import { parseUpdateList } from './updates';

/** HTTP-Zugriff für das Update eines Einzelcontainers (docs/API.md). Der Job läuft über `edit-jobs`. */
@Service()
export class ContainerUpdateService {
  private readonly http = inject(HttpClient);
  private readonly jobs = inject(ContainerEditService);

  preview(id: string, request: UpdatePreviewRequest): Observable<UpdatePreview> {
    return this.http.post<unknown>(`${this.path(id)}/preview`, request).pipe(map(parseUpdatePreview));
  }

  /**
   * Nie automatisch wiederholen: auch kein Passwort-Dialog mit erneutem Senden (die Nonce gehört
   * zum alten Verwaltungszugriff). Bei `403` braucht es eine neue Vorschau.
   */
  apply(id: string, confirm: UpdateApplyRequest): Observable<EditApplyResponse> {
    return this.http.post<EditApplyResponse>(`${this.path(id)}/apply`,
      { confirmNonce: confirm.confirmNonce, acknowledged: confirm.acknowledged },
      { context: new HttpContext().set(NO_ELEVATION_PROMPT, true) });
  }

  /** Ein `403` beim Polling öffnet keinen Dialog; der Aufrufer bietet den Verwaltungszugriff an. */
  watchJob(jobId: string): Observable<EditJobStatus> {
    return this.jobs.watchJob(jobId, new HttpContext().set(NO_ELEVATION_PROMPT, true));
  }

  /** Aktueller Ziel-Digest laut Prüfstand, `''` ohne verfügbares Update. */
  currentDigest(id: string): Promise<string> {
    return firstValueFrom(this.http.get<unknown>(UPDATES_URL).pipe(map((value) => {
      const entry = parseUpdateList(value).containers.find((c) => c.id === id);
      return entry?.status === 'update_available' ? entry.remoteDigest : '';
    })));
  }

  private path(id: string): string {
    return `/api/docker/containers/${encodeURIComponent(id)}/update`;
  }
}
