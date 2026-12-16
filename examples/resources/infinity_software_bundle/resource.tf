resource "infinity_software_bundle_revision" "webapp3" {
  package = "/path/to/pexip-infinity-webapp3-installer-43-16.0_16.0.0.86149.3.0.bundle"
}

resource "infinity_software_bundle" "webapp3" {
  bundle_type       = infinity_software_bundle_revision.webapp3.bundle_type
  selected_revision = infinity_software_bundle_revision.webapp3.id
}
