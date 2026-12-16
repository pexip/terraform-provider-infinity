/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

variable "software_bundle_path" {
  type        = string
  description = "Path to a webapp3 software bundle file (set via TF_VAR_software_bundle_path)."
}

resource "infinity_software_bundle_revision" "software_bundle_revision-test" {
  package = var.software_bundle_path
}

resource "infinity_software_bundle" "software_bundle-test" {
  bundle_type       = infinity_software_bundle_revision.software_bundle_revision-test.bundle_type
  selected_revision = infinity_software_bundle_revision.software_bundle_revision-test.id
}
