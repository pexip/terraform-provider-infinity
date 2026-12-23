resource "infinity_worker_ready" "this" {
  worker_vm_id = infinity_worker_vm.worker.resource_id
}
