/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

resource "infinity_worker_ready" "tf-test-worker-ready" {
  worker_vm_id = 1
}
