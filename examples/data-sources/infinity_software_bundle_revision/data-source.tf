# Core webapp3 revision shipped with Infinity
data "infinity_software_bundle_revision" "webapp3_core" {
  bundle_type = "webapp3"
  core        = true
}

# A revision uploaded outside Terraform, for example through the admin UI
data "infinity_software_bundle_revision" "webapp3_16" {
  bundle_type = "webapp3"
  revision    = "43-16.0"
}

resource "infinity_software_bundle" "webapp3" {
  bundle_type = "webapp3"

  # Use the core revision. To switch to the uploaded revision, set this to
  # data.infinity_software_bundle_revision.webapp3_16.id
  selected_revision = data.infinity_software_bundle_revision.webapp3_core.id
}
