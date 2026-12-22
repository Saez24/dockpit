// Package registryauth holds the registry credentials of the root helper
// (docs/specs/updates-registry-settings.md): the token file, the choice of the
// credential for one Engine API call and the operations that list, store and
// remove credentials.
//
// Only the root helper opens a [Store] and runs a [Service]; it is the only
// reader of the token file (UR-1). dockpitd uses the exported request, answer
// and audit types. A token never leaves the package except inside the value of
// the X-Registry-Auth header and the body of POST /auth, both of which go to
// the Docker socket only; [Secret] keeps it out of logs and formatted output
// (UR-2).
package registryauth
