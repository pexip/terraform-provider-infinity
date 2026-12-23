/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"context"
	"errors"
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

const managementVMStatusEndpoint = "status/v1/management_vm/"

func mockManagementVMList(args mock.Arguments) {
	list := args.Get(3).(*status.ManagementVMListResponse)
	*list = status.ManagementVMListResponse{
		Objects: []status.ManagementVM{
			{ID: 1, Name: "tf-test-mgr", Primary: true, Version: "39.0"},
		},
	}
}

func TestInfinityManagerReady(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	client := infinity.NewClientMock()

	// Every create polls the management VM status endpoint until it succeeds.
	client.On("GetJSON", mock.Anything, managementVMStatusEndpoint, mock.Anything, mock.Anything).
		Return(nil).Run(mockManagementVMList).Maybe()

	testInfinityManagerReady(t, client)
}

func testInfinityManagerReady(t *testing.T, client InfinityClient) {
	const name = "infinity_manager_ready.tf-test-manager-ready"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(client),
		Steps: []resource.TestStep{
			{
				// Step 1: Create with full config
				Config: test.LoadTestFolder(t, "resource_infinity_manager_ready_full"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet(name, "id"),
					resource.TestCheckResourceAttrSet(name, "version"),
					resource.TestCheckResourceAttr(name, "triggers.%", "1"),
					resource.TestCheckResourceAttr(name, "triggers.instance_id", "tf-test-instance-1"),
					resource.TestCheckResourceAttr(name, "timeout", "5m"),
					resource.TestCheckResourceAttr(name, "poll_interval", "1s"),
					resource.TestCheckResourceAttr(name, "consecutive_successes", "3"),
				),
			},
			{
				// Step 2: Update to min config (removing triggers replaces the resource)
				Config: test.LoadTestFolder(t, "resource_infinity_manager_ready_min"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet(name, "id"),
					resource.TestCheckResourceAttrSet(name, "version"),
					resource.TestCheckNoResourceAttr(name, "triggers.%"),
					resource.TestCheckResourceAttr(name, "timeout", "15m"),
					resource.TestCheckResourceAttr(name, "poll_interval", "10s"),
					resource.TestCheckResourceAttr(name, "consecutive_successes", "2"),
				),
			},
			{
				// Step 3: Destroy
				Config:  test.LoadTestFolder(t, "resource_infinity_manager_ready_min"),
				Destroy: true,
			},
			{
				// Step 4: Create with min config
				Config: test.LoadTestFolder(t, "resource_infinity_manager_ready_min"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet(name, "id"),
					resource.TestCheckResourceAttrSet(name, "version"),
					resource.TestCheckNoResourceAttr(name, "triggers.%"),
					resource.TestCheckResourceAttr(name, "timeout", "15m"),
					resource.TestCheckResourceAttr(name, "poll_interval", "10s"),
					resource.TestCheckResourceAttr(name, "consecutive_successes", "2"),
				),
			},
			{
				// Step 5: Update to full config (adding triggers replaces the resource)
				Config: test.LoadTestFolder(t, "resource_infinity_manager_ready_full"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet(name, "id"),
					resource.TestCheckResourceAttrSet(name, "version"),
					resource.TestCheckResourceAttr(name, "triggers.%", "1"),
					resource.TestCheckResourceAttr(name, "triggers.instance_id", "tf-test-instance-1"),
					resource.TestCheckResourceAttr(name, "timeout", "5m"),
					resource.TestCheckResourceAttr(name, "poll_interval", "1s"),
					resource.TestCheckResourceAttr(name, "consecutive_successes", "3"),
				),
			},
		},
	})
}

func TestInfinityManagerReadyWaitRetriesUntilConsecutiveSuccesses(t *testing.T) {
	t.Parallel()

	client := infinity.NewClientMock()
	bootErr := errors.New("connection refused")

	// fail, fail, succeed, fail (resets the count), succeed, succeed
	client.On("GetJSON", mock.Anything, managementVMStatusEndpoint, mock.Anything, mock.Anything).Return(bootErr).Twice()
	client.On("GetJSON", mock.Anything, managementVMStatusEndpoint, mock.Anything, mock.Anything).Return(nil).Run(mockManagementVMList).Once()
	client.On("GetJSON", mock.Anything, managementVMStatusEndpoint, mock.Anything, mock.Anything).Return(bootErr).Once()
	client.On("GetJSON", mock.Anything, managementVMStatusEndpoint, mock.Anything, mock.Anything).Return(nil).Run(mockManagementVMList).Twice()

	r := &InfinityManagerReadyResource{InfinityClient: client}
	version, err := r.waitForManager(context.Background(), 5*time.Second, time.Millisecond, 2)

	require.NoError(t, err)
	require.Equal(t, "39.0", version)
	client.AssertNumberOfCalls(t, "GetJSON", 6)
}

func TestInfinityManagerReadyWaitTimesOut(t *testing.T) {
	t.Parallel()

	client := infinity.NewClientMock()
	client.On("GetJSON", mock.Anything, managementVMStatusEndpoint, mock.Anything, mock.Anything).
		Return(errors.New("401 Unauthorized")).Maybe()

	r := &InfinityManagerReadyResource{InfinityClient: client}
	_, err := r.waitForManager(context.Background(), 50*time.Millisecond, 5*time.Millisecond, 1)

	require.Error(t, err)
	require.Contains(t, err.Error(), "401 Unauthorized")
}

func TestInfinityManagerReadyWaitPrefersPrimaryVersion(t *testing.T) {
	t.Parallel()

	client := infinity.NewClientMock()
	client.On("GetJSON", mock.Anything, managementVMStatusEndpoint, mock.Anything, mock.Anything).
		Return(nil).Run(func(args mock.Arguments) {
		list := args.Get(3).(*status.ManagementVMListResponse)
		list.Objects = []status.ManagementVM{
			{ID: 2, Primary: false, Version: "38.0"},
			{ID: 1, Primary: true, Version: "39.0"},
		}
	}).Once()

	r := &InfinityManagerReadyResource{InfinityClient: client}
	version, err := r.waitForManager(context.Background(), time.Second, time.Millisecond, 1)

	require.NoError(t, err)
	require.Equal(t, "39.0", version)
}
