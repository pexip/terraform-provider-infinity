/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

resource "infinity_worker_ready" "tf-test-worker-ready" {
  worker_vm_id = 2
  triggers = {
    instance_id = "tf-test-instance-1"
  }
  timeout               = "5m"
  poll_interval         = "1s"
  consecutive_successes = 3
}
