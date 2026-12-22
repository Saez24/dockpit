import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { isRegistryToken, parseRegistryList, registryIssue, usernameIssue } from './registry';
import { RegistryService } from './registry.service';

describe('RegistryService', () => {
  let service: RegistryService;
  let http: HttpTestingController;

  beforeEach(() => {
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
    service = TestBed.inject(RegistryService);
    http = TestBed.inject(HttpTestingController);
  });
  afterEach(() => http.verify());

  it('set: PUT mit Benutzer und Token; der Service behält nichts davon', async () => {
    const result = service.set('ghcr.io', 'alex', 'secret-token-1');
    const request = http.expectOne({ method: 'PUT', url: '/api/registries/ghcr.io' });
    expect(request.request.body).toEqual({ username: 'alex', token: 'secret-token-1' });
    const answer = { registry: 'ghcr.io', result: 'created', unverified: false, registryAllowed: true };
    request.flush(answer);
    expect(await result).toEqual(answer);
    expect(Object.keys(service)).toEqual(['http', 'saved', 'saves']);
    expect(service.saves()).toBe(1); // nur ein Zähler, nichts aus der Anfrage
  });

  it('remove: DELETE mit confirmName', async () => {
    const done = service.remove('ghcr.io');
    const request = http.expectOne({ method: 'DELETE', url: '/api/registries/ghcr.io' });
    expect(request.request.body).toEqual({ confirmName: 'ghcr.io' });
    request.flush({});
    await done;
  });

  it('ungültiger Name: keine Anfrage', async () => {
    await expect(service.remove('../x')).rejects.toThrow();
  });

  it('Eingaberegeln wie im Backend', () => {
    expect(['ghcr.io', 'gitea.example.org'].map(registryIssue)).toEqual(['', '']);
    expect(['index.docker.io', 'registry-1.docker.io'].map(registryIssue)).toEqual(['hub', 'hub']);
    for (const bad of ['localhost', 'ghcr.io:443', 'GHCR.io', 'https://ghcr.io', '10.0.0.1', 'ghcr.io/x']) {
      expect(registryIssue(bad), bad).toBe('format');
    }
    expect(usernameIssue('alex')).toBe('');
    expect(usernameIssue('ghp_abcdef')).toBe('token');
    expect(usernameIssue('a b')).toBe('format');
    expect(usernameIssue('a:b')).toBe('format');
    expect(['short', 'with space 123', 'umläut-123'].map(isRegistryToken)).toEqual([false, false, false]);
    expect(isRegistryToken('x'.repeat(2048))).toBe(true);
  });

  it('falsche Antwortform wird abgelehnt', () => {
    expect(() => parseRegistryList([{ registry: 'ghcr.io' }])).toThrow();
  });
});
