import { HttpContextToken, HttpErrorResponse, HttpInterceptorFn } from '@angular/common/http';
import { inject } from '@angular/core';
import { Router } from '@angular/router';
import { catchError, from, switchMap, tap, throwError } from 'rxjs';
import { AuthService } from './auth.service';

/** Endpunkte, deren 401 kein Session-Ende bedeutet (falsches Passwort, nicht angemeldet). */
const PUBLIC = ['/api/auth/login', '/api/auth/me', '/api/auth/elevate', '/api/setup'];

/**
 * Pfad exakt oder als Unterpfad (`/api/setup/status`) – kein Teilstring-Treffer wie
 * `/api/docker/containers/setup/stop`. Query und Fragment zählen nicht.
 */
export const isPublicApi = (url: string): boolean => {
  const path = url.split(/[?#]/, 1)[0];
  return PUBLIC.some((p) => path === p || path.startsWith(p + '/'));
};

/**
 * Anfrage soll bei `403 elevation_required` **keinen** Passwort-Dialog öffnen, sondern den Fehler
 * durchreichen (Status-Polling eines Stack-Jobs, stack-ui.md D-12, D4-3: sonst jede Sekunde ein Dialog).
 * Die Ablehnung wird trotzdem gemerkt: die nächste ausdrückliche Anforderung fragt das Passwort ab.
 */
export const NO_ELEVATION_PROMPT = new HttpContextToken<boolean>(() => false);

const isElevationRequired = (e: HttpErrorResponse): boolean =>
  e.status === 403 && e.error?.error === 'elevation_required';

/**
 * Nur relative Anfragen an die eigene API. Absolute (`https://…`) und
 * protokollrelative (`//host/…`) URLs fallen heraus, damit Token und
 * Sitzungslogik nie an fremde Hosts gehen.
 */
export const isOwnApi = (url: string): boolean => url.startsWith('/api/');

/**
 * Nur für Anfragen an die eigene API (`/api/…`):
 * - hängt das CSRF-Token an schreibende Requests
 * - 401 (Session abgelaufen) -> Login
 * - 403 "elevation_required" -> Passwort-Dialog, bei Erfolg wird die Anfrage höchstens einmal
 *   wiederholt. Andere 403 (CSRF, Origin, Gruppe, Nonce) werden nur durchgereicht.
 */
export const authInterceptor: HttpInterceptorFn = (req, next) => {
  if (!isOwnApi(req.url)) return next(req);
  const auth = inject(AuthService);
  const router = inject(Router);
  const csrf = auth.csrf();
  if (req.method !== 'GET' && csrf) {
    req = req.clone({ setHeaders: { 'X-CSRF-Token': csrf } });
  }
  const original = req;
  const send = () => next(original).pipe(
    tap({ next: (e) => { if (original.method !== 'GET' && 'status' in e && auth.elevated()) void auth.refresh(); } }),
    catchError((e: HttpErrorResponse) => {
      if (e.status === 401 && !isPublicApi(original.url)) {
        auth.expire();
        router.navigate(['/login']);
      }
      return throwError(() => e);
    }),
  );
  const sentIn = auth.elevationRound();
  return send().pipe(
    catchError((e: HttpErrorResponse) => {
      if (!isElevationRequired(e)) return throwError(() => e);
      if (original.context.get(NO_ELEVATION_PROMPT)) {
        auth.rejectElevation(sentIn);
        return throwError(() => e);
      }
      return from(auth.renewElevation(sentIn)).pipe(
        switchMap((ok) => {
          if (!ok) return throwError(() => e);
          const retriedIn = auth.elevationRound();
          // Kein zweiter Dialog: erneute Ablehnung nur merken.
          return send().pipe(catchError((again: HttpErrorResponse) => {
            if (isElevationRequired(again)) auth.rejectElevation(retriedIn);
            return throwError(() => again);
          }));
        }),
      );
    }),
  );
};
