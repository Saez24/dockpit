import { Injector, provideZonelessChangeDetection } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { openLeaveDialog } from './leave-dialog';

describe('LeaveDialog', () => {
  const data = { title: 'Änderungen verwerfen?', body: 'Text', stayLabel: 'Weiter bearbeiten', leaveLabel: 'Verwerfen' };

  beforeEach(() => {
    TestBed.configureTestingModule({ providers: [provideZonelessChangeDetection()] });
  });

  async function choose(action: 'stay' | 'leave'): Promise<boolean> {
    const result = openLeaveDialog(TestBed.inject(Injector), data);
    const button = await vi.waitFor(() => {
      TestBed.tick();
      const el = document.querySelector<HTMLButtonElement>(`mat-dialog-container [data-action="${action}"]`);
      expect(el).not.toBeNull();
      return el!;
    });
    expect(document.querySelector('mat-dialog-container')!.textContent).toContain(data.title);
    button.click();
    TestBed.tick();
    return result;
  }

  it('„Weiter bearbeiten“ steht zuerst und liefert false', async () => {
    const result = openLeaveDialog(TestBed.inject(Injector), data);
    await vi.waitFor(() => {
      TestBed.tick();
      const buttons = document.querySelectorAll<HTMLButtonElement>('mat-dialog-container button');
      expect(buttons[0]?.dataset['action']).toBe('stay');
      buttons[0].click();
    });
    TestBed.tick();
    await expect(result).resolves.toBe(false);
  });

  it('„Verwerfen“ ist als destruktiv markiert', async () => {
    void openLeaveDialog(TestBed.inject(Injector), data);
    await vi.waitFor(() => {
      TestBed.tick();
      expect(document.querySelector('mat-dialog-container [data-action="leave"]')!.classList).toContain('danger');
    });
    document.querySelector<HTMLButtonElement>('mat-dialog-container [data-action="stay"]')!.click();
    TestBed.tick();
  });

  it('„Verwerfen“ liefert true', async () => {
    await expect(choose('leave')).resolves.toBe(true);
  });
});
