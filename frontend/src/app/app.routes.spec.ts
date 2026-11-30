import { Route } from '@angular/router';
import { routes } from './app.routes';
import { authGuard } from './core/auth/auth.guard';
import { confirmLeave } from './shared/leave-dialog/leave.guard';

describe('app.routes', () => {
  const shell = routes.find((r) => r.path === '' && r.canActivate)!;
  const editRoute = (): Route => shell.children!.find((r) => r.path === 'containers/:id/edit')!;

  it('Bearbeitungsseite liegt hinter dem Auth-Guard', () => {
    expect(shell.canActivate).toEqual([authGuard]);
    expect(editRoute()).toBeDefined();
  });

  it('Bearbeitungsseite ist lazy und fragt beim Verlassen nach', async () => {
    const route = editRoute();
    expect(route.component).toBeUndefined();
    expect(route.canDeactivate).toEqual([confirmLeave]);
    const { ContainerEdit } = await import('./features/containers/container-edit');
    expect(await route.loadComponent!()).toBe(ContainerEdit);
  });

  it('Anlegen (/containers/new): hinter dem Auth-Guard, lazy, gleiche Seite im Modus create, fragt beim Verlassen', async () => {
    const route = shell.children!.find((r) => r.path === 'containers/new')!;
    expect(route).toBeDefined();
    expect(route.component).toBeUndefined();
    expect(route.data).toEqual({ mode: 'create' });
    expect(route.canDeactivate).toEqual([confirmLeave]);
    const { ContainerEdit } = await import('./features/containers/container-edit');
    expect(await route.loadComponent!()).toBe(ContainerEdit);
  });

  it('Stack-Liste (/stacks): hinter dem Auth-Guard, lazy', async () => {
    const route = shell.children!.find((r) => r.path === 'stacks')!;
    expect(route.component).toBeUndefined();
    const { StackList } = await import('./features/stacks/stack-list/stack-list');
    expect(await route.loadComponent!()).toBe(StackList);
  });
});
