import { HttpErrorResponse, HttpInterceptorFn } from '@angular/common/http';
import { inject } from '@angular/core';
import { Router } from '@angular/router';
import { catchError, from, switchMap, tap, throwError } from 'rxjs';
import { AuthService } from './auth.service';

const PUBLIC = ['/auth/login', '/auth/me', '/auth/elevate', '/setup'];

/**
 * - hängt das CSRF-Token an schreibende Requests
 * - 401 (Session abgelaufen) -> Login
 * - 403 "elevation_required" -> Passwort-Dialog, bei Erfolg wird die Anfrage wiederholt
 */
export const authInterceptor: HttpInterceptorFn = (req, next) => {
  const auth = inject(AuthService);
  const router = inject(Router);
  if (req.method !== 'GET' && auth.csrf()) {
    req = req.clone({ setHeaders: { 'X-CSRF-Token': auth.csrf() } });
  }
  const original = req;
  return next(req).pipe(
    tap({ next: (e) => { if (original.method !== 'GET' && 'status' in e && auth.elevated()) void auth.refresh(); } }),
    catchError((e: HttpErrorResponse) => {
      if (e.status === 401 && !PUBLIC.some((p) => original.url.includes(p))) {
        auth.expire();
        router.navigate(['/login']);
      }
      if (e.status === 403 && e.error?.error === 'elevation_required') {
        return from(auth.requestElevation()).pipe(
          switchMap((ok) => (ok ? next(original) : throwError(() => e))),
        );
      }
      return throwError(() => e);
    }),
  );
};
