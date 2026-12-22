/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

variable "software_bundle_path" {
  type        = string
  description = "Unused in this configuration; declared so TF_VAR_software_bundle_path does not cause an error."
  default     = ""
}

data "infinity_software_bundle_revision" "webapp3_core" {
  bundle_type = "webapp3"
  core        = true
}

resource "infinity_software_bundle" "software_bundle-test" {
  bundle_type       = "webapp3"
  selected_revision = data.infinity_software_bundle_revision.webapp3_core.id
}
