action "infinity_gcp_remove_instance_metadata" "custom" {
  config {
    project  = "my-project"
    zone     = "europe-west1-b"
    instance = "my-instance"
    keys     = ["management_node_config", "serial-port-enable"]
  }
}
