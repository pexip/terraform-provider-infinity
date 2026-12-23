resource "infinity_worker_ready" "this" {
  worker_vm_id = infinity_worker_vm.worker.resource_id

  triggers = {
    instance_id = google_compute_instance.infinity_worker.id
  }

  timeout               = "30m"
  poll_interval         = "15s"
  consecutive_successes = 2
}
