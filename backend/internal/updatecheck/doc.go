// Package updatecheck implements the image update check of the root helper
// (docs/specs/container-update.md §5-§7, step S1): for every container
// reference with a proof of origin it asks dockerd for the digest in the
// registry and compares it with the local image. It only reads from Docker:
// no pull, no tag, no container is changed (spec §2).
//
// Only the root helper runs a [Service]. Registry raw text never leaves the
// helper log; callers see the fixed codes and statuses below.
package updatecheck
