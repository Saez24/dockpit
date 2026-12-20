import { StackRemovePreview } from './stack-remove';

/** Testdaten „Stack entfernen“ (nur in Specs importiert). */
export const REMOVE_PREVIEW: StackRemovePreview = {
  name: 'media', deleteVolumes: false,
  containers: [
    { service: 'app', name: 'media-app-1', class: 'recreated', state: 'running', stopTimeout: 10, image: 'ghcr.io/x/app:2.1', workingDir: '/home/admin/media' },
    { service: '', name: 'media-other-1', class: 'unrelated', state: 'exited', stopTimeout: 10 },
  ],
  networks: [
    { name: 'media_default', remove: true, reason: '' },
    { name: 'proxy', remove: false, reason: 'external' },
  ],
  volumes: [{ name: 'media_data', remove: false, reason: 'keep' }],
  warnings: ['recreated_containers', 'container_data_lost'],
  uncheckedStacks: ['other'],
  calls: ['DELETE /v1.44/networks/x'],
  estimatedSeconds: 85,
  confirmNonce: 'abcdefghijklmnopqrstuv',
  expiresAt: '2099-01-01T00:00:00Z',
};
