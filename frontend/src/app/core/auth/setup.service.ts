import { HttpClient } from '@angular/common/http';
import { Service, inject } from '@angular/core';
import { firstValueFrom } from 'rxjs';

/** Body von `POST /api/setup` (Feldnamen exakt wie docs/API.md). */
export interface SetupRequest {
  code: string;
  username: string;
  password: string;
  sudo: boolean;
}

/** Ersteinrichtung: erster Administrator (öffentliche Endpunkte, siehe docs/API.md). */
@Service()
export class SetupService {
  private readonly http = inject(HttpClient);

  /** `true`, solange noch kein Administrator existiert (`GET /api/setup/status`). */
  async needed(): Promise<boolean> {
    const r = await firstValueFrom(this.http.get<{ needed: boolean }>('/api/setup/status'));
    return r.needed === true;
  }

  /** Legt den ersten Administrator an (`POST /api/setup`). Fehler kommen als HttpErrorResponse. */
  async create(req: SetupRequest): Promise<void> {
    const { code, username, password, sudo } = req;
    await firstValueFrom(this.http.post<{ ok: boolean }>('/api/setup', { code, username, password, sudo }));
  }
}
