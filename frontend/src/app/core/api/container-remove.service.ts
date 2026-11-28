import { HttpClient } from '@angular/common/http';
import { Service, inject } from '@angular/core';
import { Observable, map } from 'rxjs';
import { RemovePreview, RemoveRequest } from './container-remove';

/**
 * HTTP-Zugriff fürs Entfernen eines Containers (container-remove.md §10). CSRF-Header und
 * Erhöhung (`403 elevation_required`) erledigt der Auth-Interceptor; Fehler kommen als
 * HttpErrorResponse beim Aufrufer an.
 */
@Service()
export class ContainerRemoveService {
  private readonly http = inject(HttpClient);

  /** Vorschau mit Nonce; ohne Body (ein Body ergäbe `400 bad_request`, RM-16). */
  preview(id: string): Observable<RemovePreview> {
    return this.http.post<RemovePreview>(`${this.path(id)}/preview`, null);
  }

  /** Entfernt den Container; nur die zwei Bestätigungsfelder gehen an den Server. Erfolg: `204`. */
  remove(id: string, confirm: RemoveRequest): Observable<void> {
    // JSON-Antworttyp, damit Fehlerkörper (`{"error":…}`) geparst ankommen; `204` liefert `null`.
    return this.http.post<null>(this.path(id), { confirmNonce: confirm.confirmNonce, confirmName: confirm.confirmName })
      .pipe(map(() => undefined));
  }

  private path(id: string): string {
    return `/api/docker/containers/${encodeURIComponent(id)}/remove`;
  }
}
