import { HttpClient } from '@angular/common/http';
import { Injectable, computed, inject, signal } from '@angular/core';
import { firstValueFrom } from 'rxjs';

interface Me {
  user: string;
  csrfToken: string;
  canElevate: boolean;
  elevated: boolean;
  elevatedUntil: number; // Unix-ms
}

@Injectable({ providedIn: 'root' })
export class AuthService {
  private http = inject(HttpClient);
  private state = signal<Me | null>(null);
  private now = signal(Date.now());
  private checked = false;
  private waiting: ((ok: boolean) => void)[] = [];

  readonly user = computed(() => this.state()?.user ?? null);
  readonly csrf = computed(() => this.state()?.csrfToken ?? '');
  readonly canElevate = computed(() => this.state()?.canElevate ?? false);
  readonly elevated = computed(() => {
    const s = this.state();
    return !!s?.elevated && s.elevatedUntil > this.now();
  });
  readonly minutesLeft = computed(() => Math.max(0, Math.ceil(((this.state()?.elevatedUntil ?? 0) - this.now()) / 60000)));
  readonly dialogOpen = signal(false);

  constructor() {
    setInterval(() => this.now.set(Date.now()), 15000);
  }

  /** Prüft einmalig, ob schon eine gültige Session besteht (z. B. nach Seiten-Reload). */
  async restore(): Promise<boolean> {
    if (!this.checked) {
      this.checked = true;
      try { this.state.set(await firstValueFrom(this.http.get<Me>('/api/auth/me'))); } catch { /* nicht angemeldet */ }
    }
    return this.state() !== null;
  }

  /** Holt den aktuellen Stand (z. B. verlängerte Erhöhung nach einer Aktion). */
  async refresh() {
    try { this.state.set(await firstValueFrom(this.http.get<Me>('/api/auth/me'))); this.now.set(Date.now()); } catch { /* ignorieren */ }
  }

  async login(username: string, password: string) {
    this.state.set(await firstValueFrom(this.http.post<Me>('/api/auth/login', { username, password })));
    this.checked = true;
  }

  async logout() {
    try { await firstValueFrom(this.http.post('/api/auth/logout', null)); } finally { this.state.set(null); }
  }

  expire() { this.state.set(null); this.closeDialog(false); }

  // ---- Verwaltungszugriff ----

  /** Öffnet den Passwort-Dialog; Promise liefert true, wenn freigeschaltet wurde. */
  requestElevation(): Promise<boolean> {
    if (this.elevated()) return Promise.resolve(true);
    this.dialogOpen.set(true);
    return new Promise((res) => this.waiting.push(res));
  }

  async elevate(password: string) {
    this.state.set(await firstValueFrom(this.http.post<Me>('/api/auth/elevate', { password })));
    this.now.set(Date.now());
    this.closeDialog(true);
  }

  async dropElevation() {
    this.state.set(await firstValueFrom(this.http.post<Me>('/api/auth/drop-elevation', null)));
  }

  closeDialog(ok: boolean) {
    this.dialogOpen.set(false);
    this.waiting.splice(0).forEach((r) => r(ok));
  }
}
