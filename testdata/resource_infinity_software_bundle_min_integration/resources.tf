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

variable "software_bundle_core_revision" {
  type        = string
  description = "Resource URI of the core webapp3 revision (set via TF_VAR_software_bundle_core_revision). Core revisions ship with Infinity and cannot be created in Terraform."
}

resource "infinity_software_bundle" "software_bundle-test" {
  bundle_type       = "webapp3"
  selected_revision = var.software_bundle_core_revision
}
