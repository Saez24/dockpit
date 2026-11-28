import { normalizePullRef } from './pull-ref';

const REGISTRIES = ['docker.io', 'ghcr.io', 'lscr.io', 'quay.io'];
const DIGEST = `sha256:${'a'.repeat(64)}`;

describe('normalizePullRef (Spec §4.1)', () => {
  it.each([
    ['nginx:1.27', 'docker.io/library/nginx:1.27'],
    ['linuxserver/jellyfin:10.10.3', 'docker.io/linuxserver/jellyfin:10.10.3'],
    [`Index.Docker.io/library/redis@${DIGEST}`, `docker.io/library/redis@${DIGEST}`],
    ['ghcr.io/home-assistant/home-assistant:stable', 'ghcr.io/home-assistant/home-assistant:stable'],
    ['docker.io/nginx:latest', 'docker.io/library/nginx:latest'],
  ])('%s → %s', (ref, canonical) => {
    expect(normalizePullRef(ref, REGISTRIES)).toMatchObject({ ok: true, canonical });
  });

  it.each([
    ['nginx', 'ref_tag_required'],
    ['ghcr.io/owner/app', 'ref_tag_required'],
    ['registry.example.com:5000/app:1', 'registry_not_allowed'],
    ['localhost/app:1', 'registry_not_allowed'],
    ['10.0.0.5/app:1', 'registry_not_allowed'],
    ['example.com/app:1', 'registry_not_allowed'],
    ['Foo/app:1', 'ref_invalid'],
    ['[::1]/app:1', 'ref_invalid'],
    [DIGEST, 'ref_invalid'],
    ['', 'ref_invalid'],
    ['nginx:Latest', 'ref_invalid'],
    ['nginx:a..b', 'ref_invalid'],
    [`nginx:${'a'.repeat(250)}`, 'ref_invalid'],
  ])('%s → %s', (ref, code) => {
    expect(normalizePullRef(ref, REGISTRIES)).toEqual({ ok: false, code });
  });

  it('Tag und Digest: geladen wird per Digest, der Tag bleibt für den Hinweis', () => {
    expect(normalizePullRef(`nginx:1.27@${DIGEST}`, REGISTRIES)).toEqual({
      ok: true, canonical: `docker.io/library/nginx:1.27@${DIGEST}`, domain: 'docker.io', tag: '1.27', digest: DIGEST, pinnedByDigest: true,
    });
  });

  it('ohne freigegebene Registries ist nichts erlaubt', () => {
    expect(normalizePullRef('nginx:1', [])).toEqual({ ok: false, code: 'registry_not_allowed' });
  });

  it('ist idempotent: die kanonische Form ergibt sich selbst', () => {
    for (const ref of ['nginx:1.27', 'quay.io/a/b/c:1', `lscr.io/linuxserver/x@${DIGEST}`]) {
      const first = normalizePullRef(ref, REGISTRIES);
      if (!first.ok) throw new Error(ref);
      expect(normalizePullRef(first.canonical, REGISTRIES)).toEqual(first);
    }
  });
});
