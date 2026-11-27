import { HttpClient } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { exhaustMap, Observable, takeWhile, timer } from 'rxjs';
import {
  EditApplyRequest, EditApplyResponse, EditInspection, EditJobStatus, EditPreview, EditPreviewOptions,
} from './edit-spec';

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

  jobStatus(jobId: string): Observable<EditJobStatus> {
    return this.http.get<EditJobStatus>(`/api/docker/edit-jobs/${encodeURIComponent(jobId)}`);
  }

  /** Fragt sofort und dann alle 2 s ab; endet nach dem ersten Status mit `outcome`. */
  watchJob(jobId: string): Observable<EditJobStatus> {
    return timer(0, EDIT_JOB_POLL_MS).pipe(
      exhaustMap(() => this.jobStatus(jobId)),
      takeWhile((job) => !job.outcome, true),
    );
  }

  private editPath(id: string): string {
    return `/api/docker/containers/${encodeURIComponent(id)}/edit`;
  }
}
