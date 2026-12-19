import { isSecretFolderPath, parseSecretFolderList, parseSecretFolderPreview, parseSecretFolderRevokePreview } from './secret-folder';
import { StackResponseError } from './stack';

describe('secret-folder', () => {
  it('prüft die Pfadform nach SF-10', () => {
    for (const ok of ['compose', 'compose/secrets', 'a/b/c/d/e/f/g/h', 'x_1.y-2']) expect(isSecretFolderPath(ok), ok).toBe(true);
    for (const bad of ['', '/compose', 'compose/', 'a//b', '..', 'a/.ssh', '-x', 'a b', 'ä', 'a/b/c/d/e/f/g/h/i', 'a'.repeat(65),
      Array(4).fill('a'.repeat(64)).join('/')]) {
      expect(isSecretFolderPath(bad), bad).toBe(false);
    }
  });

  it('weist falsche Antwortformen ab', () => {
    expect(() => parseSecretFolderList({ enabled: true })).toThrow(StackResponseError);
    const preview = {
      path: 'a', changesUnavailable: true, findings: [], changes: [], commands: [], warnings: [], releasable: true,
      confirmNonce: 'n', expiresAt: '2026-12-18T10:00:00Z',
    };
    expect(() => parseSecretFolderPreview({ ...preview, changes: [{ op: 'chown', entry: 'a', to: '0700' }] }, 'a'))
      .toThrow(StackResponseError);
    expect(parseSecretFolderPreview(preview, 'a').releasable).toBe(true);
    expect(() => parseSecretFolderPreview(preview, 'b')).toThrow(StackResponseError);
    expect(() => parseSecretFolderPreview({ ...preview, confirmNonce: undefined }, 'a')).toThrow(StackResponseError);
  });

  it('verlangt beim Widerruf confirmName gleich path', () => {
    const preview = {
      id: '0123456789abcdef', owner: 'anna', ownerUid: 1000, own: true, path: 'a', createdAt: '2026-12-18T10:00:00Z',
      confirmName: 'a', confirmNonce: 'n', expiresAt: '2026-12-18T10:02:00Z',
    };
    expect(parseSecretFolderRevokePreview(preview, preview.id).path).toBe('a');
    expect(() => parseSecretFolderRevokePreview({ ...preview, confirmName: 'b' }, preview.id)).toThrow(StackResponseError);
  });
});
