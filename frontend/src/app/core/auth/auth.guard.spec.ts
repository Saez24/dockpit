import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Component } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { authGuard } from './auth.guard';

@Component({ template: '' })
class TestPage {}

describe('authGuard', () => {
  it('leitet nach einer asynchronen 401-Antwort beim Session-Check zum Login um', async () => {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([
          { path: 'dashboard', component: TestPage, canActivate: [authGuard] },
          { path: 'login', component: TestPage },
        ]),
      ],
    });
    const router = TestBed.inject(Router);
    const http = TestBed.inject(HttpTestingController);

    const navigation = router.navigateByUrl('/dashboard');
    const request = await vi.waitFor(() => http.expectOne({ method: 'GET', url: '/api/auth/me' }));
    request.flush({ error: 'unauthorized' }, { status: 401, statusText: 'Unauthorized' });

    await expect(navigation).resolves.toBe(true);
    expect(router.url).toBe('/login');
    http.verify();
  });
});
