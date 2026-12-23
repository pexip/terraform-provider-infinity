/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"context"
	"errors"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/pexip/go-infinity-sdk/v42"
	"github.com/pexip/go-infinity-sdk/v42/status"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/pexip/terraform-provider-infinity/internal/test"
)

const workerVMStatusEndpoint = "status/v1/worker_vm/"

// workerStatusList returns a mock Run function that fills a worker VM status
// list response with the given entries.
func workerStatusList(meta status.Meta, vms ...status.WorkerVM) func(mock.Arguments) {
	return func(args mock.Arguments) {
		list := args.Get(3).(*status.WorkerVMListResponse)
		*list = status.WorkerVMListResponse{Meta: meta, Objects: vms}
	}
}

func syncedWorker(statusID, configID int, name string) status.WorkerVM {
	return status.WorkerVM{ID: statusID, ConfigurationID: configID, Name: name, SyncStatus: workerSyncStatusSynced, Version: "39.0"}
}

func TestInfinityWorkerReady(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	client := infinity.NewClientMock()

	// Both worker VMs used by the min and full configs are synced. Status IDs
	// deliberately differ from configuration IDs.
	client.On("GetJSON", mock.Anything, workerVMStatusEndpoint, mock.Anything, mock.Anything).
		Return(nil).
		Run(workerStatusList(status.Meta{TotalCount: 2},
			syncedWorker(11, 1, "tf-test-worker-1"),
			syncedWorker(12, 2, "tf-test-worker-2"),
		)).Maybe()

	testInfinityWorkerReady(t, client)
}

func testInfinityWorkerReady(t *testing.T, client InfinityClient) {
	const name = "infinity_worker_ready.tf-test-worker-ready"

	fullChecks := resource.ComposeTestCheckFunc(
		resource.TestCheckResourceAttrSet(name, "id"),
		resource.TestCheckResourceAttr(name, "worker_vm_id", "2"),
		resource.TestCheckResourceAttr(name, "triggers.%", "1"),
		resource.TestCheckResourceAttr(name, "triggers.instance_id", "tf-test-instance-1"),
		resource.TestCheckResourceAttr(name, "timeout", "5m"),
		resource.TestCheckResourceAttr(name, "poll_interval", "1s"),
		resource.TestCheckResourceAttr(name, "consecutive_successes", "3"),
		resource.TestCheckResourceAttr(name, "name", "tf-test-worker-2"),
		resource.TestCheckResourceAttr(name, "version", "39.0"),
	)
	minChecks := resource.ComposeTestCheckFunc(
		resource.TestCheckResourceAttrSet(name, "id"),
		resource.TestCheckResourceAttr(name, "worker_vm_id", "1"),
		resource.TestCheckNoResourceAttr(name, "triggers.%"),
		resource.TestCheckResourceAttr(name, "timeout", "15m"),
		resource.TestCheckResourceAttr(name, "poll_interval", "10s"),
		resource.TestCheckResourceAttr(name, "consecutive_successes", "1"),
		resource.TestCheckResourceAttr(name, "name", "tf-test-worker-1"),
		resource.TestCheckResourceAttr(name, "version", "39.0"),
	)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(client),
		Steps: []resource.TestStep{
			{
				// Step 1: Create with full config
				Config: test.LoadTestFolder(t, "resource_infinity_worker_ready_full"),
				Check:  fullChecks,
			},
			{
				// Step 2: Update to min config (changing worker_vm_id and triggers replaces the resource)
				Config: test.LoadTestFolder(t, "resource_infinity_worker_ready_min"),
				Check:  minChecks,
			},
			{
				// Step 3: Destroy
				Config:  test.LoadTestFolder(t, "resource_infinity_worker_ready_min"),
				Destroy: true,
			},
			{
				// Step 4: Create with min config
				Config: test.LoadTestFolder(t, "resource_infinity_worker_ready_min"),
				Check:  minChecks,
			},
			{
				// Step 5: Update to full config
				Config: test.LoadTestFolder(t, "resource_infinity_worker_ready_full"),
				Check:  fullChecks,
			},
		},
	})
}

func TestInfinityWorkerReadyWaitsForSync(t *testing.T) {
	t.Parallel()

	client := infinity.NewClientMock()
	call := func() *mock.Call {
		return client.On("GetJSON", mock.Anything, workerVMStatusEndpoint, mock.Anything, mock.Anything).Return(nil)
	}

	// No status yet, then a manager error, then syncing, then synced.
	call().Run(workerStatusList(status.Meta{TotalCount: 0})).Once()
	client.On("GetJSON", mock.Anything, workerVMStatusEndpoint, mock.Anything, mock.Anything).Return(errors.New("503 Service Unavailable")).Once()
	call().Run(workerStatusList(status.Meta{TotalCount: 1},
		status.WorkerVM{ID: 5, ConfigurationID: 3, Name: "tf-test-worker", SyncStatus: "SYNCING"},
	)).Once()
	call().Run(workerStatusList(status.Meta{TotalCount: 1}, syncedWorker(5, 3, "tf-test-worker"))).Once()

	r := &InfinityWorkerReadyResource{InfinityClient: client}
	got, err := r.waitForWorker(context.Background(), 3, 5*time.Second, time.Millisecond, 1)

	require.NoError(t, err)
	require.Equal(t, workerReadyStatus{Name: "tf-test-worker", Version: "39.0"}, got)
	client.AssertNumberOfCalls(t, "GetJSON", 4)
}

func TestInfinityWorkerReadyTimeoutReportsSyncStatus(t *testing.T) {
	t.Parallel()

	client := infinity.NewClientMock()
	client.On("GetJSON", mock.Anything, workerVMStatusEndpoint, mock.Anything, mock.Anything).Return(nil).
		Run(workerStatusList(status.Meta{TotalCount: 1},
			status.WorkerVM{ID: 5, ConfigurationID: 3, Name: "tf-test-worker", SyncStatus: "SYNCING"},
		)).Maybe()

	r := &InfinityWorkerReadyResource{InfinityClient: client}
	_, err := r.waitForWorker(context.Background(), 3, 50*time.Millisecond, 5*time.Millisecond, 1)

	require.ErrorContains(t, err, `sync status "SYNCING"`)
}

func TestInfinityWorkerReadyFindsWorkerOnLaterPage(t *testing.T) {
	t.Parallel()

	client := infinity.NewClientMock()
	page := func(offset string) interface{} {
		return mock.MatchedBy(func(params *url.Values) bool { return params.Get("offset") == offset })
	}

	client.On("GetJSON", mock.Anything, workerVMStatusEndpoint, page(""), mock.Anything).Return(nil).
		Run(workerStatusList(status.Meta{TotalCount: 3, Next: "/api/admin/status/v1/worker_vm/?offset=2"},
			syncedWorker(1, 10, "tf-test-a"),
			syncedWorker(2, 20, "tf-test-b"),
		)).Once()
	client.On("GetJSON", mock.Anything, workerVMStatusEndpoint, page("2"), mock.Anything).Return(nil).
		Run(workerStatusList(status.Meta{TotalCount: 3, Offset: 2},
			syncedWorker(3, 30, "tf-test-c"),
		)).Once()

	r := &InfinityWorkerReadyResource{InfinityClient: client}
	vm, err := r.findWorkerStatus(context.Background(), 30)

	require.NoError(t, err)
	require.NotNil(t, vm)
	require.Equal(t, "tf-test-c", vm.Name)
	client.AssertExpectations(t)
}

func TestInfinityWorkerReadyMatchesConfigurationID(t *testing.T) {
	t.Parallel()

	client := infinity.NewClientMock()
	// Status entry 3 belongs to a different node (configuration 9); the node
	// with configuration ID 3 has status ID 7.
	client.On("GetJSON", mock.Anything, workerVMStatusEndpoint, mock.Anything, mock.Anything).Return(nil).
		Run(workerStatusList(status.Meta{TotalCount: 2},
			syncedWorker(3, 9, "tf-test-other"),
			syncedWorker(7, 3, "tf-test-mine"),
		)).Once()

	r := &InfinityWorkerReadyResource{InfinityClient: client}
	vm, err := r.findWorkerStatus(context.Background(), 3)

	require.NoError(t, err)
	require.Equal(t, "tf-test-mine", vm.Name)
}
