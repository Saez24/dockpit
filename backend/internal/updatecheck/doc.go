// Package updatecheck implements the image update check of the root helper
// (docs/specs/container-update.md §5-§7, changed by
// docs/specs/updates-registry-settings.md): for every container reference of
// an image that is not local it asks dockerd for the digest in the
// registry and compares it with the local image. It only reads from Docker:
// no pull, no tag, no container is changed (spec §2).
//
// Only the root helper runs a [Service]. Registry raw text never leaves the
// helper log; callers see the fixed codes and statuses below.
package updatecheck
