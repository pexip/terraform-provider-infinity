resource "infinity_worker_vm" "worker" {
  # ... Conferencing Node configuration ...
}

resource "google_compute_instance" "infinity_worker" {
  # ... Conferencing Node VM configuration ...

  metadata = {
    conferencing_node_config = infinity_worker_vm.worker.config
  }

  lifecycle {
    # Stop Terraform re-adding the key after the action removes it.
    ignore_changes = [metadata["conferencing_node_config"]]
  }
}

# Remove the bootstrap configuration once the node has booted, for example
# after a resource that waits for the node to sync with the Manager.
resource "terraform_data" "wait_for_node" {
  triggers_replace = [google_compute_instance.infinity_worker.id]

  # ... wait for the node ...

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.infinity_gcp_remove_instance_metadata.bootstrap]
    }
  }
}

action "infinity_gcp_remove_instance_metadata" "bootstrap" {
  config {
    project  = google_compute_instance.infinity_worker.project
    zone     = google_compute_instance.infinity_worker.zone
    instance = google_compute_instance.infinity_worker.name
  }
}
