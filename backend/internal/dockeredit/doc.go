// Package dockeredit is the Docker-independent validation core for editing a
// single container through the root helper (docs/specs/container-edit.md).
//
// It contains the client schema [EditSpec] with strict decoding and field
// validation, the host policy (hard bans and /etc/dockpit/container-policy.json),
// the normalisation of a Docker inspect result into an EditSpec, the
// Dockpit-owned create body, and the bind-mount, device and port checks.
//
// The package never talks to Docker and never imports Docker SDK types. File
// system access happens only in the bind/device/policy checks, behind small
// seams so tests run unprivileged and hermetic. It is pure Go (no cgo).
package dockeredit
