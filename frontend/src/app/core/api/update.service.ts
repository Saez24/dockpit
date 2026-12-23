import { HttpClient } from '@angular/common/http';
import { Service, inject } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import { SETTINGS_URL, Settings, parseSettings } from './settings';

export const UPDATES_URL = '/api/docker/updates';

/** Ändernde Zugriffe des Update-Checks (Verwaltungszugriff); die Liste lädt `updatesResource`. */
@Service()
export class UpdateService {
  private readonly http = inject(HttpClient);

  /** Ohne Body (ein Body ergäbe `400`); `202`, der Lauf arbeitet im Hintergrund. */
  async check(): Promise<void> {
    await firstValueFrom(this.http.post<unknown>(`${UPDATES_URL}/check`, null));
  }

  /** Antwort: die neuen Einstellungen. */
  async setInterval(intervalHours: number): Promise<Settings> {
    return parseSettings(await firstValueFrom(this.http.put<unknown>(`${SETTINGS_URL}/updates`, { intervalHours })));
  }
}
