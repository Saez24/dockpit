# VM fixtures (anonymised, Docker 29.10.0, API 1.57, min API 1.40, Debian, amd64)

Source: `docker inspect <name>` on the user's Debian VM, 2026-11-27.
Anonymisation by team lead: user name -> `admin` (paths `/home/admin/...`), LAN subnet -> `192.0.2.0/24` (host part kept),
all MAC addresses -> `02:00:00:00:xx:yy`, Env values -> `REDACTED` (names kept), health-check log outputs trimmed
(Paperless contained CSRF tokens), Portainer extension labels shortened. Everything else is verbatim.

All four containers are Compose-managed (`com.docker.compose.project`), stack files under `/data/compose/<N>/`
(Portainer stack storage) or `/home/admin/compose/...`.

Network `lan-net`:
`docker network inspect lan-net --format '{{.Driver}} {{json .IPAM.Config}} {{json .Options}}'`
```
macvlan [{"Subnet":"192.0.2.0/24","IPRange":"192.0.2.248/30","Gateway":"192.0.2.1","AuxiliaryAddresses":{"debian":"192.0.2.101","unraid":"192.0.2.90"}}] {"parent":"enp1s0"}
```
Pi-hole uses a static IPv4 `192.0.2.49` (inside the subnet, outside IPRange). AuxiliaryAddresses mark host IPs.

Observed: MaskedPaths = Docker 28+ set incl. `/proc/interrupts` and powercap, no `thermal_throttle` entries on this host.
New inspect fields vs. older APIs: `ImageManifestDescriptor`, `Storage.RootFS.Snapshot`, `NetworkSettings.Networks.*.GwPriority`,
`DNSNames`; `Driver` = `overlayfs` (containerd snapshotter).
