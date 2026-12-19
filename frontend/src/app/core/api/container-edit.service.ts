import { HttpClient, HttpContext } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { exhaustMap, Observable, takeWhile, timer } from 'rxjs';
import {
  CreateApplyRequest, CreatePreviewOptions, EditApplyRequest, EditApplyResponse, EditInspection, EditJobStatus, EditPreview,
  EditPreviewOptions,
} from './edit-spec';

/** Volle Docker-ID; nur so geht `duplicateOf` an den Server (sonst `400`). */
const FULL_ID = /^[a-f0-9]{64}$/;

const CREATE_PATH = '/api/docker/containers/create';

/** Poll-Intervall des Jobstatus in Millisekunden. */
export const EDIT_JOB_POLL_MS = 2000;

/**
 * HTTP-Zugriff für das Bearbeiten eines Containers (docs/API.md).
 * CSRF-Header und Erhöhung erledigt der Auth-Interceptor; Fehler kommen als
 * HttpErrorResponse beim Aufrufer an.
 */
@Injectable({ providedIn: 'root' })
export class ContainerEditService {
  private readonly http = inject(HttpClient);

  inspect(id: string): Observable<EditInspection> {
    return this.http.get<EditInspection>(this.editPath(id));
  }

  /**
   * Sendet `rawSpec` unverändert als `spec`, damit der Server den Text des
   * JSON-Modus prüft (doppelte Schlüssel, unbekannte Felder) und nicht eine
   * im Browser neu serialisierte Fassung.
   */
  preview(id: string, options: EditPreviewOptions, rawSpec: string): Observable<EditPreview> {
    const head = JSON.stringify({
      revision: options.revision, keepBackup: options.keepBackup, waitSeconds: options.waitSeconds,
    });
    const body = `${head.slice(0, -1)},"spec":${rawSpec}}`;
    return this.http.post<EditPreview>(`${this.editPath(id)}/preview`, body, {
      headers: { 'Content-Type': 'application/json' },
    });
  }

  apply(id: string, confirm: EditApplyRequest): Observable<EditApplyResponse> {
    return this.http.post<EditApplyResponse>(`${this.editPath(id)}/apply`, {
      confirmNonce: confirm.confirmNonce, confirmName: confirm.confirmName,
    });
  }

  /** Wie `preview`: `rawSpec` geht unverändert als `spec` an den Server (container-create.md §4.1). */
  createPreview(options: CreatePreviewOptions, rawSpec: string): Observable<EditPreview> {
    const head = JSON.stringify({ start: options.start, waitSeconds: options.waitSeconds });
    return this.http.post<EditPreview>(`${CREATE_PATH}/preview`, `${head.slice(0, -1)},"spec":${rawSpec}}`, {
      headers: { 'Content-Type': 'application/json' },
    });
  }

  /** `duplicateOf` nur mit voller ID; ein anderer Wert wird weggelassen statt einen `400` zu riskieren. */
  createApply(confirm: CreateApplyRequest): Observable<EditApplyResponse> {
    return this.http.post<EditApplyResponse>(`${CREATE_PATH}/apply`, {
      confirmNonce: confirm.confirmNonce, confirmName: confirm.confirmName,
      ...(confirm.duplicateOf && FULL_ID.test(confirm.duplicateOf) ? { duplicateOf: confirm.duplicateOf } : {}),
    });
  }

  jobStatus(jobId: string, context?: HttpContext): Observable<EditJobStatus> {
    return this.http.get<EditJobStatus>(`/api/docker/edit-jobs/${encodeURIComponent(jobId)}`, { context });
  }

  /** Fragt sofort und dann alle 2 s ab; endet nach dem ersten Status mit `outcome`. */
  watchJob(jobId: string, context?: HttpContext): Observable<EditJobStatus> {
    return timer(0, EDIT_JOB_POLL_MS).pipe(
      exhaustMap(() => this.jobStatus(jobId, context)),
      takeWhile((job) => !job.outcome, true),
    );
  }

  private editPath(id: string): string {
    return `/api/docker/containers/${encodeURIComponent(id)}/edit`;
  }
}
