/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

resource "terraform_data" "tf-test-conf-node" {
  input = "tf-test-conf-node"

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.infinity_gcp_remove_instance_metadata.tf-test-remove]
    }
  }
}

action "infinity_gcp_remove_instance_metadata" "tf-test-remove" {
  config {
    project  = "tf-test-project"
    zone     = "europe-west1-b"
    instance = "tf-test-conf-node"
  }
}
