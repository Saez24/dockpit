import { HttpClient, HttpContext } from '@angular/common/http';
import { Service, inject } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import { NO_ELEVATION_PROMPT } from '../auth/auth.interceptor';
import { parseUpdateAllStatus, UpdateAllApply, UpdateAllStatus } from './update-all';
import { UPDATES_URL } from './update.service';

export const UPDATE_ALL_URL = `${UPDATES_URL}/all`;

/**
 * HTTP-Zugriff für „Alle aktualisieren“ (docs/API.md). Kein Aufruf öffnet von selbst den
 * Passwort-Dialog und wiederholt danach: `apply` darf nie zweimal gesendet werden.
 */
@Service()
export class UpdateAllService {
  private readonly http = inject(HttpClient);
  /** Klick auf „Alle aktualisieren“, einmal verbraucht; bewusst nicht im Router-State (Reload). */
  private listRequested = false;

  requestList(wanted = true): void {
    this.listRequested = wanted;
  }

  takeListRequest(): boolean {
    const wanted = this.listRequested;
    this.listRequested = false;
    return wanted;
  }

  /** Ohne `jobId` der aktuelle bzw. letzte Lauf. */
  async status(jobId = ''): Promise<UpdateAllStatus> {
    const url = jobId ? `${UPDATE_ALL_URL}/${encodeURIComponent(jobId)}` : UPDATE_ALL_URL;
    return parseUpdateAllStatus(await firstValueFrom(this.http.get<unknown>(url, { context: this.context() })));
  }

  async prepare(): Promise<void> {
    await firstValueFrom(this.http.post<unknown>(`${UPDATE_ALL_URL}/prepare`, null, { context: this.context() }));
  }

  async apply(request: UpdateAllApply): Promise<void> {
    await firstValueFrom(this.http.post<unknown>(`${UPDATE_ALL_URL}/apply`, request, { context: this.context() }));
  }

  async cancel(jobId: string): Promise<void> {
    await firstValueFrom(this.http.post<unknown>(
      `${UPDATE_ALL_URL}/${encodeURIComponent(jobId)}/cancel`, null, { context: this.context() }));
  }

  private context(): HttpContext {
    return new HttpContext().set(NO_ELEVATION_PROMPT, true);
  }
}
