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

  it('Einstellungen: hinter dem Auth-Guard und lazy', async () => {
    const route = shell.children!.find((r) => r.path === 'settings')!;
    expect(route.component).toBeUndefined();
    const { Settings } = await import('./features/settings/settings');
    expect(await route.loadComponent!()).toBe(Settings);
  });

  it('Compose-Stacks: Liste, Anlegen (vor :name) und Stack-Seite sind lazy, Entwurfsseiten fragen beim Verlassen', async () => {
    const paths = shell.children!.map((r) => r.path);
    expect(paths.indexOf('stacks/new')).toBeLessThan(paths.indexOf('stacks/:name'));
    const route = (path: string) => shell.children!.find((r) => r.path === path)!;
    const { ComposeStackList } = await import('./features/stacks/compose/list/list');
    const { ComposeStackCreate } = await import('./features/stacks/compose/create/create');
    const { ComposeStackPage } = await import('./features/stacks/compose/page/page');
    for (const [path, component] of [['stacks', ComposeStackList], ['stacks/new', ComposeStackCreate], ['stacks/:name', ComposeStackPage]] as const) {
      expect(route(path).component).toBeUndefined();
      expect(await route(path).loadComponent!()).toBe(component);
    }
    expect(route('stacks/new').canDeactivate).toEqual([confirmLeave]);
    expect(route('stacks/:name').canDeactivate).toEqual([confirmLeave]);
  });
});
