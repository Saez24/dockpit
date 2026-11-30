import { provideZonelessChangeDetection } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { ContainerStatus } from './container-status';

describe('ContainerStatus', () => {
  const render = (state: string, health = 'none', healthLabel = '') => {
    TestBed.configureTestingModule({ providers: [provideZonelessChangeDetection()] });
    const fixture = TestBed.createComponent(ContainerStatus);
    fixture.componentRef.setInput('state', state);
    fixture.componentRef.setInput('label', `L:${state}`);
    fixture.componentRef.setInput('health', health);
    fixture.componentRef.setInput('healthLabel', healthLabel);
    fixture.detectChanges();
    return fixture.nativeElement as HTMLElement;
  };

  it('läuft: Dreieck und Text, Klasse status am Host', () => {
    const el = render('running');
    expect(el.classList.contains('status')).toBe(true);
    expect(el.querySelector('.status-icon')?.classList.contains('status-running')).toBe(true);
    expect(el.textContent).toContain('L:running');
    expect(el.querySelector('.health')).toBeNull();
  });

  it('fehlt: Kontur statt Fläche', () => {
    const icon = render('missing').querySelector('.status-icon')!;
    expect(icon.classList.contains('status-missing')).toBe(true);
    expect(icon.classList.contains('status-running')).toBe(false);
  });

  it('gesund: Schild mit zugänglichem Namen', () => {
    const img = render('running', 'healthy', 'Gesund').querySelector('[role="img"]')!;
    expect(img.getAttribute('aria-label')).toBe('Gesund');
    expect(img.getAttribute('title')).toBe('Gesund');
  });

  it('nicht gesund: sichtbarer Text, nicht nur Farbe', () => {
    const el = render('running', 'unhealthy', 'Nicht gesund');
    expect(el.querySelector('.health-text')?.textContent).toBe('Nicht gesund');
    expect(el.querySelector('[role="img"]')).toBeNull();
  });

  it('startet: nur Text', () => {
    expect(render('running', 'starting', 'Startet').querySelector('.muted')?.textContent).toBe('Startet');
  });
});
