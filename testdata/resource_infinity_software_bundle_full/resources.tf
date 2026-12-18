/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

resource "infinity_software_bundle" "software_bundle-test" {
  bundle_type       = "webapp3"
  selected_revision = "/api/admin/configuration/v1/software_bundle_revision/7/"
}
