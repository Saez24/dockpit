// Package updateall implements the helper job "Alle aktualisieren"
// (docs/specs/updates-registry-settings.md §7).
//
// A run first prepares a plan (pull and preview per single container, check
// per compose stack; no container and no tag is changed) and then, after the
// admin confirmed the plan, updates its units one after the other. It calls
// only the functions of a single update in [dockeredit], [imagepull],
// [compose] and [updatecheck]; it makes no Docker call of its own. A run
// lives in memory only: a restart of the helper never continues it.
package updateall
