import { ActivatedRouteSnapshot, RouterStateSnapshot } from '@angular/router';
import { confirmLeave, LeaveGuarded } from './leave.guard';

describe('confirmLeave', () => {
  const route = {} as ActivatedRouteSnapshot;
  const state = (url: string) => ({ url }) as RouterStateSnapshot;

  it('fragt die Seite mit dem Ziel der Navigation', async () => {
    const page: LeaveGuarded = { canLeave: vi.fn(async (url: string) => url === '/login') };
    await expect(confirmLeave(page, route, state('/containers/x/edit'), state('/login'))).resolves.toBe(true);
    await expect(confirmLeave(page, route, state('/containers/x/edit'), state('/dashboard'))).resolves.toBe(false);
    expect(page.canLeave).toHaveBeenCalledWith('/dashboard');
  });

  it('ohne Komponente (nicht geladen): erlaubt', () => {
    expect(confirmLeave(null as unknown as LeaveGuarded, route, state('/'), state('/'))).toBe(true);
  });
});
