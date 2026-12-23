resource "google_compute_instance" "infinity_manager" {
  # ... Management Node VM configuration ...
}

provider "infinity" {
  address  = "https://${google_compute_instance.infinity_manager.network_interface[0].network_ip}"
  username = var.infinity_username
  password = var.infinity_password
  insecure = true
}

# Block until the Manager API answers, and wait again whenever the VM is replaced.
resource "infinity_manager_ready" "this" {
  triggers = {
    instance_id = google_compute_instance.infinity_manager.id
  }
}

resource "infinity_licence" "license" {
  entitlement_id = var.license_key

  depends_on = [infinity_manager_ready.this]
}
