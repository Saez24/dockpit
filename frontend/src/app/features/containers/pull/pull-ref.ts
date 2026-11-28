import { byteLen, validImageRef } from '../edit/edit-spec.validators';

/** Befunde wie der Helper (`dockeredit/pullref.go`, Spec §4.1). */
export type PullRefCode = 'ref_invalid' | 'ref_tag_required' | 'registry_not_allowed';

export type PullRefResult =
  | { ok: true; canonical: string; domain: string; tag: string; digest: string; pinnedByDigest: boolean }
  | { ok: false; code: PullRefCode };

const DOCKER_HUB = 'docker.io';
const MAX_REF = 255;
/** Jeder Wert, der in die Docker-URL geht (IP-4). */
const SAFE_PARAM = /^[a-z0-9._/:@-]+$/;
const IMAGE_ID = /^sha256:[a-f0-9]{64}$/;

const safe = (v: string) => byteLen(v) <= MAX_REF && SAFE_PARAM.test(v) && !v.includes('..');

/**
 * Clientseitige Vorprüfung einer Pull-Referenz, nur für die Anzeige („Wird geladen: …“).
 * Spiegelt `NormalizePullRef` (Spec §4.1); maßgeblich bleibt die Prüfung im Helper.
 */
export function normalizePullRef(ref: string, registries: readonly string[]): PullRefResult {
  const parsed = parse(ref);
  if (!parsed.ok) return parsed;
  if (!registries.includes(parsed.domain)) return { ok: false, code: 'registry_not_allowed' };
  // Invariante (IP-3): die kanonische Form ergibt dieselbe Referenz.
  const again = parse(parsed.canonical);
  if (!again.ok || again.canonical !== parsed.canonical || again.domain !== parsed.domain) {
    return { ok: false, code: 'registry_not_allowed' };
  }
  return parsed;
}

function parse(ref: string): PullRefResult {
  if (!ref || byteLen(ref) > MAX_REF || IMAGE_ID.test(ref) || !validImageRef(ref)) return { ok: false, code: 'ref_invalid' };
  const at = ref.indexOf('@');
  let rest = at >= 0 ? ref.slice(0, at) : ref;
  const digest = at >= 0 ? ref.slice(at + 1) : '';
  let tag = '';
  const colon = rest.lastIndexOf(':');
  if (colon >= 0 && !rest.slice(colon).includes('/')) {
    tag = rest.slice(colon + 1);
    rest = rest.slice(0, colon);
  }
  let domain = DOCKER_HUB;
  let path = rest;
  const slash = rest.indexOf('/');
  if (slash >= 0) {
    const first = rest.slice(0, slash);
    if (/[.:]/.test(first) || first === 'localhost') {
      domain = first.toLowerCase();
      path = rest.slice(slash + 1);
    } else if (first.toLowerCase() !== first) {
      // distribution/reference nähme „Foo“ als Host (IP-3).
      return { ok: false, code: 'ref_invalid' };
    }
  }
  if (domain.includes(':')) return { ok: false, code: 'registry_not_allowed' };
  if (domain === 'index.docker.io') domain = DOCKER_HUB;
  if (domain === DOCKER_HUB && !path.includes('/')) path = `library/${path}`;
  if (!tag && !digest) return { ok: false, code: 'ref_tag_required' };
  const fromImage = `${domain}/${path}`;
  const canonical = fromImage + (tag ? `:${tag}` : '') + (digest ? `@${digest}` : '');
  if (!safe(canonical) || !safe(fromImage) || !safe(digest || tag)) return { ok: false, code: 'ref_invalid' };
  return { ok: true, canonical, domain, tag, digest, pinnedByDigest: !!digest };
}
