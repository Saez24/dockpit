import { HttpClient, HttpErrorResponse } from '@angular/common/http';
import { Injectable, Injector, computed, inject, signal } from '@angular/core';
import { Observable, firstValueFrom } from 'rxjs';
import { createCountdown } from '../api/retry-after';
import { ELEVATE_DIALOG_LOADER, ElevateDialogHandle } from './elevate-dialog-loader';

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
  private readonly injector = inject(Injector);
  private readonly loadDialog = inject(ELEVATE_DIALOG_LOADER);
  private dialogRef?: ElevateDialogHandle;
  /** Zählt Öffnungsversuche; ein überholter Lazy-Load (z. B. nach `expire()`) öffnet nichts mehr. */
  private openSeq = 0;
  /** Der Server hat die Erhöhung abgelehnt: die lokale Restlaufzeit gilt nicht mehr. */
  private rejected = false;
  /** Eine abgelehnte Anfrage wartet auf den Dialog; Abbruch verwirft die Erhöhung. */
  private renewing = false;
  /** Zählt beendete Erhöhungsentscheidungen (Dialog, Abmeldung), siehe `elevationRound()`. */
  private round = 0;
  /** Erste Runde der laufenden Sitzung; kennzeichnet zugleich die Sitzung für späte Antworten. */
  private sessionStart = 0;

  readonly user = computed(() => this.state()?.user ?? null);
  readonly csrf = computed(() => this.state()?.csrfToken ?? '');
  readonly canElevate = computed(() => this.state()?.canElevate ?? false);
  readonly elevated = computed(() => {
    const s = this.state();
    return !!s?.elevated && s.elevatedUntil > this.now();
  });
  readonly minutesLeft = computed(() => Math.max(0, Math.ceil(((this.state()?.elevatedUntil ?? 0) - this.now()) / 60000)));
  /** `true`, solange der Passwort-Dialog lädt oder offen ist (verhindert doppeltes Öffnen). */
  readonly dialogOpen = signal(false);
  /**
   * `Retry-After`-Sperre des Passwort-Dialogs. Liegt hier statt im Dialog, damit sie
   * Schließen/Öffnen überdauert (der Dialog wird beim Schließen zerstört).
   */
  readonly elevateLock = createCountdown();

  constructor() {
    setInterval(() => this.now.set(Date.now()), 15000);
  }

  /** Prüft einmalig, ob schon eine gültige Session besteht (z. B. nach Seiten-Reload). */
  async restore(): Promise<boolean> {
    if (!this.checked) {
      this.checked = true;
      try { await this.adopt(this.http.get<Me>('/api/auth/me')); } catch { /* nicht angemeldet */ }
    }
    return this.state() !== null;
  }

  /** Holt den aktuellen Stand (z. B. verlängerte Erhöhung nach einer Aktion). */
  async refresh() {
    try { await this.adopt(this.http.get<Me>('/api/auth/me')); this.now.set(Date.now()); } catch { /* ignorieren */ }
  }

  /**
   * Fragt `GET /api/auth/me` ab, ohne Fehler zu verschlucken – z. B. nachdem der
   * Aufbau eines Streams fehlgeschlagen ist (EventSource liefert keinen Status).
   */
  async probe(): Promise<'ok' | 'unauthorized' | 'unreachable'> {
    const session = this.sessionStart;
    try {
      if (!(await this.adopt(this.http.get<Me>('/api/auth/me')))) return 'unreachable';
      this.now.set(Date.now());
      return 'ok';
    } catch (e) {
      // Ein 401 aus einer früheren Sitzung sagt nichts über die neue.
      return session === this.sessionStart && e instanceof HttpErrorResponse && e.status === 401 ? 'unauthorized' : 'unreachable';
    }
  }

  async login(username: string, password: string) {
    const me = await firstValueFrom(this.http.post<Me>('/api/auth/login', { username, password }));
    this.expire(); // alles aus einer früheren Sitzung verwerfen
    this.state.set(me);
    this.checked = true;
  }

  async logout() {
    try { await firstValueFrom(this.http.post('/api/auth/logout', null)); } finally { this.expire(); }
  }

  /** Beendet die Sitzung im Client: Dialog schließen, Wartende ablehnen, neue Sitzung zählen. */
  expire() {
    this.state.set(null);
    this.rejected = false;
    this.closeDialog(false);
    this.sessionStart = this.round;
  }

  /** Übernimmt die Antwort nur, wenn die Sitzung seit dem Absenden nicht gewechselt hat. */
  private async adopt(request: Observable<Me>): Promise<boolean> {
    const session = this.sessionStart;
    const me = await firstValueFrom(request);
    if (session !== this.sessionStart) return false;
    this.state.set(me);
    return true;
  }

  // ---- Verwaltungszugriff ----

  /**
   * Öffnet den Passwort-Dialog (lazy geladen); Promise liefert true, wenn freigeschaltet wurde.
   * Mehrfache Aufrufe teilen sich einen Dialog und dasselbe Ergebnis. Nach einer serverseitigen
   * Ablehnung (`rejectElevation`) fragt er auch bei lokal noch gültiger Restlaufzeit.
   */
  requestElevation(): Promise<boolean> {
    if (!this.rejected && this.elevated()) return Promise.resolve(true);
    const result = new Promise<boolean>((res) => this.waiting.push(res));
    if (!this.dialogOpen()) {
      this.dialogOpen.set(true);
      void this.openDialog();
    }
    return result;
  }

  /** Vor dem Absenden merken: ordnet eine spätere Ablehnung der Anfrage zeitlich ein. */
  elevationRound(): number {
    return this.round;
  }

  /**
   * Der Server meldet `elevation_required` für eine Anfrage aus Runde `sentIn`. `elevated()` bleibt
   * vorerst stehen, damit Seiten ihren Entwurf nicht schon vor einem Dialog verwerfen.
   * Antworten auf Anfragen von vor der letzten Entscheidung zählen nicht.
   */
  rejectElevation(sentIn = this.round) {
    if (sentIn === this.round) this.rejected = true;
  }

  /**
   * Wie `rejectElevation`, fragt aber sofort neu nach dem Passwort. Liefert `true`, wenn die
   * Anfrage wiederholt werden soll; bei Abbruch gilt die Erhöhung als beendet.
   * Wurde seit dem Absenden schon entschieden, gilt dieses Ergebnis ohne zweiten Dialog.
   * Nicht wiederholt wird, wenn die Anfrage aus einer früheren Sitzung stammt oder
   * inzwischen ein neuer Dialog offen ist.
   */
  renewElevation(sentIn: number): Promise<boolean> {
    if (sentIn !== this.round) {
      return Promise.resolve(sentIn >= this.sessionStart && !this.dialogOpen() && this.elevated());
    }
    this.rejected = true;
    this.renewing = true;
    return this.requestElevation();
  }

  async elevate(password: string) {
    // Späte Antwort: darf auch den Dialog der neuen Sitzung nicht bestätigen.
    if (!(await this.adopt(this.http.post<Me>('/api/auth/elevate', { password })))) return;
    this.now.set(Date.now());
    this.rejected = false;
    this.closeDialog(true);
  }

  async dropElevation() {
    if (await this.adopt(this.http.post<Me>('/api/auth/drop-elevation', null))) this.rejected = false;
  }

  /** Schließt den Dialog (falls offen) und löst alle wartenden Anfragen mit `ok` auf. */
  closeDialog(ok: boolean) {
    const ref = this.dialogRef;
    this.dialogRef = undefined;
    ref?.close(ok);
    this.settle(ok);
  }

  private async openDialog() {
    const seq = ++this.openSeq;
    const current = () => this.dialogOpen() && seq === this.openSeq;
    let ref: ElevateDialogHandle;
    try {
      const open = await this.loadDialog();
      if (!current()) return; // inzwischen abgebrochen oder durch neuen Versuch ersetzt
      ref = open(this.injector);
    } catch {
      if (current()) this.settle(false); // Chunk nicht ladbar: Aktion scheitert wie bei Abbruch
      return;
    }
    this.dialogRef = ref;
    // Escape/Hintergrund schließen über MatDialog; späte Meldungen eines alten Dialogs ignorieren.
    ref.afterClosed().subscribe((ok) => {
      if (this.dialogRef !== ref) return;
      this.dialogRef = undefined;
      this.settle(ok === true);
    });
  }

  private settle(ok: boolean) {
    this.openSeq++; // laufende Lazy-Loads verwerfen
    this.round++;
    if (!ok && this.renewing) this.state.update((s) => s && { ...s, elevated: false, elevatedUntil: 0 });
    this.renewing = false;
    this.dialogOpen.set(false);
    this.waiting.splice(0).forEach((r) => r(ok));
  }
}
