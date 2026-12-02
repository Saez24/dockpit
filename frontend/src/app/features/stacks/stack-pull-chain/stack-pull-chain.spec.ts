import { Component, input, output } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import de from '../../../../i18n/de.json';
import { PullConfig } from '../../../core/api/image-pull';
import { ImagePullService } from '../../../core/api/image-pull.service';
import { LOCALE_LOADER } from '../../../core/i18n/locale-messages';
import { LocaleService } from '../../../core/i18n/locale.service';
import { ImagePull, PullSettled } from '../../containers/pull/image-pull';
import { StackPullChain } from './stack-pull-chain';

@Component({ selector: 'app-image-pull', template: '' })
class PullStub {
  readonly ref = input.required<string>();
  readonly missing = input(false);
  readonly confirm = input(true);
  readonly autoStart = input(false);
  readonly settled = output<PullSettled>();
}

describe('StackPullChain', () => {
  async function create(config: PullConfig) {
    TestBed.configureTestingModule({
      providers: [
        { provide: ImagePullService, useValue: { loadConfig: async () => config } },
        { provide: LOCALE_LOADER, useValue: async () => de },
      ],
    }).overrideComponent(StackPullChain, { remove: { imports: [ImagePull] }, add: { imports: [PullStub] } });
    await TestBed.inject(LocaleService).init();
    const fixture = TestBed.createComponent(StackPullChain);
    fixture.componentRef.setInput('images', [
      { service: 'app', ref: 'example/app:2' }, { service: 'worker', ref: 'example/app:2' },
      { service: 'db', ref: 'postgres:16' },
    ]);
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
    return fixture;
  }

  it('bietet bei deaktivierter Policy keinen Start an', async () => {
    const fixture = await create({ enabled: false, registries: [], reason: 'registries_empty' });
    const element = fixture.nativeElement as HTMLElement;
    expect(element.querySelector('[data-action="pull-all"]')).toBeNull();
    expect(element.textContent).toContain(de['pull.disabled.policy']);
  });

  it('fasst gleiche Images zusammen und wiederholt nur ab der fehlgeschlagenen Zeile', async () => {
    const fixture = await create({ enabled: true, registries: ['docker.io'] });
    const element = fixture.nativeElement as HTMLElement;
    const completed = vi.fn();
    fixture.componentInstance.completed.subscribe(completed);
    expect(element.querySelectorAll('li[data-ref]')).toHaveLength(2);

    element.querySelector<HTMLButtonElement>('[data-action="pull-all"]')!.click();
    fixture.detectChanges();
    element.querySelector<HTMLButtonElement>('[data-action="pull-all-confirm"]')!.click();
    fixture.componentInstance['onSettled'](0, { kind: 'present' });
    fixture.componentInstance['onSettled'](1, { kind: 'cancelled' });
    fixture.detectChanges();
    expect(element.querySelectorAll('li[data-ref]')[0].getAttribute('data-state')).toBe('present');
    expect(completed).not.toHaveBeenCalled();

    element.querySelector<HTMLButtonElement>('[data-action="pull-retry"]')!.click();
    fixture.componentInstance['onSettled'](1, { kind: 'pulled' });
    expect(completed).toHaveBeenCalledOnce();
  });
});
