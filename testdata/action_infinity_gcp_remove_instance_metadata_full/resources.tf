/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

resource "terraform_data" "tf-test-manager" {
  input = "tf-test-manager"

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
    instance = "tf-test-manager"
    keys     = ["management_node_config"]
  }
}
