/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/pexip/go-infinity-sdk/v42"
	"github.com/pexip/go-infinity-sdk/v42/config"
	"github.com/pexip/go-infinity-sdk/v42/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"github.com/pexip/terraform-provider-infinity/internal/test"
)

func TestInfinitySoftwareBundleRevision(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	client := infinity.NewClientMock()

	// Simulated Infinity revision table. Each upload adds a new non-core webapp3 revision
	// with the next ID, replacing any previous upload of the same bundle.
	var mu sync.Mutex
	nextID := 7
	revisions := map[int]config.SoftwareBundleRevision{
		2: {ID: 2, BundleType: "webapp3", Core: true, Revision: "43-15.0", Version: "15.0.0.86304.0.0", ResourceURI: "/api/admin/configuration/v1/software_bundle_revision/2/"},
	}
	var uploads []string

	client.On("GetJSON", mock.Anything, "configuration/v1/software_bundle_revision/", mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		mu.Lock()
		defer mu.Unlock()
		result := args.Get(3).(*config.SoftwareBundleRevisionListResponse)
		result.Objects = nil
		for _, rev := range revisions {
			result.Objects = append(result.Objects, rev)
		}
	}).Maybe()

	client.On("PostMultipartFormWithTimeout", mock.Anything, "command/v1/platform/software_bundle/", mock.Anything, "package", mock.Anything, mock.Anything, softwareBundleUploadTimeout, nil).Return(&types.PostResponse{}, nil).Run(func(args mock.Arguments) {
		mu.Lock()
		defer mu.Unlock()
		filename := args.Get(4).(string)
		uploads = append(uploads, filename)
		for id, rev := range revisions {
			if !rev.Core {
				delete(revisions, id)
			}
		}
		revisions[nextID] = config.SoftwareBundleRevision{
			ID:          nextID,
			BundleType:  "webapp3",
			Revision:    "43-16.0",
			Version:     "16.0.0.86149.3.0",
			ResourceURI: fmt.Sprintf("/api/admin/configuration/v1/software_bundle_revision/%d/", nextID),
		}
		nextID++
	}).Maybe()

	client.On("GetJSON", mock.Anything, mock.MatchedBy(func(endpoint string) bool {
		return strings.HasPrefix(endpoint, "configuration/v1/software_bundle_revision/") && endpoint != "configuration/v1/software_bundle_revision/"
	}), mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		mu.Lock()
		defer mu.Unlock()
		var id int
		_, _ = fmt.Sscanf(args.Get(1).(string), "configuration/v1/software_bundle_revision/%d/", &id)
		if rev, ok := revisions[id]; ok {
			*args.Get(3).(*config.SoftwareBundleRevision) = rev
		}
	}).Maybe()

	testInfinitySoftwareBundleRevision(t, client)

	// Steps 1, 2 (replace), 4 and 5 (replace) each upload the bundle
	assert.Equal(t, []string{"tf-test-webapp3-full.bundle", "tf-test-webapp3-min.bundle", "tf-test-webapp3-min.bundle", "tf-test-webapp3-full.bundle"}, uploads)
}

func testInfinitySoftwareBundleRevision(t *testing.T, client InfinityClient) {
	checks := func(packageFile string) resource.TestCheckFunc {
		return resource.ComposeTestCheckFunc(
			resource.TestCheckResourceAttrSet("infinity_software_bundle_revision.software_bundle_revision-test", "id"),
			resource.TestCheckResourceAttrSet("infinity_software_bundle_revision.software_bundle_revision-test", "resource_id"),
			resource.TestCheckResourceAttrWith("infinity_software_bundle_revision.software_bundle_revision-test", "package", func(value string) error {
				if !strings.HasSuffix(value, packageFile) {
					return fmt.Errorf("expected package to end with %s, got %s", packageFile, value)
				}
				return nil
			}),
			resource.TestCheckResourceAttr("infinity_software_bundle_revision.software_bundle_revision-test", "bundle_type", "webapp3"),
			resource.TestCheckResourceAttr("infinity_software_bundle_revision.software_bundle_revision-test", "core", "false"),
			resource.TestCheckResourceAttr("infinity_software_bundle_revision.software_bundle_revision-test", "revision", "43-16.0"),
			resource.TestCheckResourceAttr("infinity_software_bundle_revision.software_bundle_revision-test", "version", "16.0.0.86149.3.0"),
		)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(client),
		Steps: []resource.TestStep{
			// Step 1: Create with full config
			{
				Config: test.LoadTestFolder(t, "resource_infinity_software_bundle_revision_full"),
				Check:  checks("tf-test-webapp3-full.bundle"),
			},
			// Step 2: Update to min config (a new package replaces the revision)
			{
				Config: test.LoadTestFolder(t, "resource_infinity_software_bundle_revision_min"),
				Check:  checks("tf-test-webapp3-min.bundle"),
			},
			// Step 3: Delete
			{
				Config:       test.LoadTestFolder(t, "resource_infinity_software_bundle_revision_min"),
				ResourceName: "infinity_software_bundle_revision.software_bundle_revision-test",
				Destroy:      true,
			},
			// Step 4: Create with min config
			{
				Config: test.LoadTestFolder(t, "resource_infinity_software_bundle_revision_min"),
				Check:  checks("tf-test-webapp3-min.bundle"),
			},
			// Step 5: Update to full config
			{
				Config: test.LoadTestFolder(t, "resource_infinity_software_bundle_revision_full"),
				Check:  checks("tf-test-webapp3-full.bundle"),
			},
		},
	})
}

func TestSoftwareBundleRevisionIDFromURI(t *testing.T) {
	t.Parallel()

	tests := []struct {
		uri     string
		want    int
		wantErr bool
	}{
		{uri: "/api/admin/configuration/v1/software_bundle_revision/7/", want: 7},
		{uri: "/api/admin/configuration/v1/software_bundle_revision/7", want: 7},
		{uri: "/api/admin/configuration/v1/software_bundle/7/", wantErr: true},
		{uri: "/api/admin/configuration/v1/software_bundle_revision/", wantErr: true},
		{uri: "/api/admin/configuration/v1/software_bundle_revision/abc/", wantErr: true},
		{uri: "7", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.uri, func(t *testing.T) {
			got, err := softwareBundleRevisionIDFromURI(tt.uri)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
