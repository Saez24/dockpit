import { signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import de from '../../../../i18n/de.json';
import { StackJobStatus } from '../../../core/api/stack';
import { JOB_ID } from '../../../core/api/stack.fixtures';
import { AuthService } from '../../../core/auth/auth.service';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { StackJobPollState } from './stack-job-poller';
import { StackJob } from './stack-job';

describe('StackJob', () => {
  it('fragt nach abgelaufenem Zugriff ausdrücklich erneut an und rendert keine Servermeldung', async () => {
    const sentinel = 'SERVER_MESSAGE_MUST_NOT_BE_RENDERED';
    const status = signal<StackJobStatus & { message: string }>({
      jobId: JOB_ID, kind: 'stack', stack: 'media', phase: 'services', outcome: null,
      services: [], currentService: '', code: '', step: '', notes: [], message: sentinel,
    });
    const state = signal<StackJobPollState>('elevation');
    const resume = vi.fn();
    const requestElevation = vi.fn<() => Promise<boolean>>().mockResolvedValueOnce(false).mockResolvedValueOnce(true);
    TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        { provide: AuthService, useValue: { requestElevation, user: signal('admin') } },
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    });
    await TestBed.inject(LocaleService).init();
    const fixture = TestBed.createComponent(StackJob);
    fixture.componentRef.setInput('name', 'media');
    fixture.componentRef.setInput('poller', { status, state, resume, updatedAt: signal(Date.now()) });
    fixture.detectChanges();

    const element = fixture.nativeElement as HTMLElement;
    expect(element.querySelector('[role="alert"]')?.textContent).toContain(de['stacks.job.elevationExpired']);
    expect(element.textContent).not.toContain(sentinel);
    const elevate = element.querySelector<HTMLButtonElement>('[data-action="job-elevate"]')!;
    elevate.click();
    await fixture.whenStable();
    expect(requestElevation).toHaveBeenLastCalledWith({ forcePrompt: true });
    expect(resume).not.toHaveBeenCalled();
    elevate.click();
    await fixture.whenStable();
    expect(resume).toHaveBeenCalledOnce();

    status.update(job => ({ ...job, outcome: 'rolled_back', dataMayBeMigrated: true }));
    state.set('done');
    fixture.detectChanges();
    expect(element.querySelector('[data-outcome="rolled_back"]')?.textContent).toContain(de['stacks.job.rolledBack']);
    expect(element.querySelector('[data-compat]')?.textContent).toContain(de['stacks.job.rolledBackData']);
    expect(element.textContent).not.toContain(sentinel);
  });
});
