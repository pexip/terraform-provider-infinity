/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

data "infinity_software_bundle_revision" "software_bundle_revision-test" {
  bundle_type = "webapp3"
  core        = true
}
