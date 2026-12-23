resource "google_compute_instance" "infinity_manager" {
  # ... Management Node VM configuration ...

  metadata = {
    management_node_config = data.infinity_manager_config.config.management_node_config
  }

  lifecycle {
    # Stop Terraform re-adding the key after the action removes it.
    ignore_changes = [metadata["management_node_config"]]
  }
}

resource "infinity_manager_ready" "this" {
  triggers = {
    instance_id = google_compute_instance.infinity_manager.id
  }

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.infinity_gcp_remove_instance_metadata.bootstrap]
    }
  }
}

action "infinity_gcp_remove_instance_metadata" "bootstrap" {
  config {
    project  = google_compute_instance.infinity_manager.project
    zone     = google_compute_instance.infinity_manager.zone
    instance = google_compute_instance.infinity_manager.name
  }
}
