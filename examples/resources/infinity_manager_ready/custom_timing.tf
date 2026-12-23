resource "infinity_manager_ready" "this" {
  triggers = {
    instance_id = google_compute_instance.infinity_manager.id
  }

  timeout               = "30m"
  poll_interval         = "15s"
  consecutive_successes = 3
}
