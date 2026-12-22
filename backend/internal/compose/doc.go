// Package compose implements the stacks that are deployed with Docker Compose
// (spec docs/specs/stack-compose.md), step B1: the availability check, the
// registrations and variables of the helper, the file worker that reads and
// writes compose files as the admin, and the operations list, get, register,
// save and vars.
//
// The root helper owns the logic. dockpitd imports only the types and the
// validation of names and values; the package parses no YAML.
package compose
