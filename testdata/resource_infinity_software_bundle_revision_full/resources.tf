/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

resource "infinity_software_bundle_revision" "software_bundle_revision-test" {
  package = "${path.module}/tf-test-webapp3-full.bundle"
}
