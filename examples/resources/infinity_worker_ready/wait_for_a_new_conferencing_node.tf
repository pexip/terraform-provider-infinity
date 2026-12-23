resource "infinity_worker_vm" "worker" {
  # ... Conferencing Node configuration ...
}

resource "google_compute_instance" "infinity_worker" {
  # ... Conferencing Node VM configuration ...

  metadata = {
    conferencing_node_config = infinity_worker_vm.worker.config
  }
}

# Block until the node has synced with the Manager, and wait again whenever
# the VM is replaced.
resource "infinity_worker_ready" "this" {
  worker_vm_id = infinity_worker_vm.worker.resource_id

  triggers = {
    instance_id = google_compute_instance.infinity_worker.id
  }
}
