/** Katalogschlüssel der Warnungen aus Bearbeiten-, Anlege- und Update-Vorschau. */
export const WARNING_LABELS: Readonly<Partial<Record<string, string>>> = {
  host_network: 'edit.host_network',
  writable_home_bind: 'edit.writable_home_bind',
  writable_bind_setuid: 'edit.writable_bind_setuid',
  entrypoint_drops_image_cmd: 'edit.entrypoint_drops_image_cmd',
  image_tag_moved: 'edit.image_tag_moved',
  shared_named_volume: 'create.shared_named_volume',
  binds_unverified_until_start: 'create.binds_unverified_until_start',
};
