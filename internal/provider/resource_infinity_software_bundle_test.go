/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"os"
	"regexp"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/pexip/go-infinity-sdk/v42"
	"github.com/pexip/go-infinity-sdk/v42/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"github.com/pexip/terraform-provider-infinity/internal/test"
)

func newSoftwareBundleTestRevisions() map[string]*config.SoftwareBundleRevision {
	return map[string]*config.SoftwareBundleRevision{
		"/api/admin/configuration/v1/software_bundle_revision/2/": {ID: 2, BundleType: "webapp3", Core: true, Revision: "43-15.0", Version: "15.0.0.86304.0.0", ResourceURI: "/api/admin/configuration/v1/software_bundle_revision/2/"},
		"/api/admin/configuration/v1/software_bundle_revision/3/": {ID: 3, BundleType: "webapp2", Core: true, Revision: "43-1.15", Version: "1.15.0.86304.0.0", ResourceURI: "/api/admin/configuration/v1/software_bundle_revision/3/"},
		"/api/admin/configuration/v1/software_bundle_revision/7/": {ID: 7, BundleType: "webapp3", Core: false, Revision: "43-16.0", Version: "16.0.0.86149.3.0", ResourceURI: "/api/admin/configuration/v1/software_bundle_revision/7/"},
	}
}

// mockSoftwareBundleClient returns a mock client simulating the webapp3 software bundle (ID 2).
// The returned slice records every selected_revision sent in a PATCH.
func mockSoftwareBundleClient(t *testing.T) (client *infinity.ClientMock, patchesSent *[]string) {
	t.Helper()

	client = infinity.NewClientMock()
	revisions := newSoftwareBundleTestRevisions()

	var mu sync.Mutex
	var patches []string
	bundle := &config.SoftwareBundle{
		ID:               2,
		BundleType:       "webapp3",
		SelectedRevision: revisions["/api/admin/configuration/v1/software_bundle_revision/2/"],
		ResourceURI:      "/api/admin/configuration/v1/software_bundle/2/",
	}

	client.On("GetJSON", mock.Anything, "configuration/v1/software_bundle/", mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		mu.Lock()
		defer mu.Unlock()
		result := args.Get(3).(*config.SoftwareBundleListResponse)
		result.Objects = []config.SoftwareBundle{
			{ID: 1, BundleType: "pexrtc", ResourceURI: "/api/admin/configuration/v1/software_bundle/1/"},
			*bundle,
		}
	}).Maybe()

	client.On("GetJSON", mock.Anything, "configuration/v1/software_bundle/2/", mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		mu.Lock()
		defer mu.Unlock()
		*args.Get(3).(*config.SoftwareBundle) = *bundle
	}).Maybe()

	client.On("PatchJSON", mock.Anything, "configuration/v1/software_bundle/2/", mock.Anything, nil).Return(nil).Run(func(args mock.Arguments) {
		mu.Lock()
		defer mu.Unlock()
		req := args.Get(2).(*config.SoftwareBundleUpdateRequest)
		patches = append(patches, req.SelectedRevision)
		bundle.SelectedRevision = revisions[req.SelectedRevision]
	}).Maybe()

	client.On("GetJSON", mock.Anything, "configuration/v1/software_bundle_revision/", mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		result := args.Get(3).(*config.SoftwareBundleRevisionListResponse)
		result.Objects = nil
		for _, rev := range revisions {
			result.Objects = append(result.Objects, *rev)
		}
	}).Maybe()

	for uri, rev := range revisions {
		rev := rev
		endpoint := uri[len("/api/admin/"):]
		client.On("GetJSON", mock.Anything, endpoint, mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
			*args.Get(3).(*config.SoftwareBundleRevision) = *rev
		}).Maybe()
	}

	return client, &patches
}

func TestInfinitySoftwareBundle(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	client, patches := mockSoftwareBundleClient(t)

	testInfinitySoftwareBundle(t, client)

	assert.Equal(t, []string{
		"/api/admin/configuration/v1/software_bundle_revision/7/", // Step 1: create with full config
		"/api/admin/configuration/v1/software_bundle_revision/2/", // Step 2: update to min config
		"/api/admin/configuration/v1/software_bundle_revision/2/", // Step 3: destroy restores the core revision
		"/api/admin/configuration/v1/software_bundle_revision/2/", // Step 4: create with min config
		"/api/admin/configuration/v1/software_bundle_revision/7/", // Step 5: update to full config
		"/api/admin/configuration/v1/software_bundle_revision/2/", // Final destroy restores the core revision
	}, *patches)
}

func testInfinitySoftwareBundle(t *testing.T, client InfinityClient) {
	checks := func(selectedRevision string) resource.TestCheckFunc {
		return resource.ComposeTestCheckFunc(
			resource.TestCheckResourceAttr("infinity_software_bundle.software_bundle-test", "id", "/api/admin/configuration/v1/software_bundle/2/"),
			resource.TestCheckResourceAttr("infinity_software_bundle.software_bundle-test", "resource_id", "2"),
			resource.TestCheckResourceAttr("infinity_software_bundle.software_bundle-test", "bundle_type", "webapp3"),
			resource.TestCheckResourceAttr("infinity_software_bundle.software_bundle-test", "selected_revision", selectedRevision),
		)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(client),
		Steps: []resource.TestStep{
			// Step 1: Create with full config
			{
				Config: test.LoadTestFolder(t, "resource_infinity_software_bundle_full"),
				Check:  checks("/api/admin/configuration/v1/software_bundle_revision/7/"),
			},
			// Step 2: Update to min config
			{
				Config: test.LoadTestFolder(t, "resource_infinity_software_bundle_min"),
				Check:  checks("/api/admin/configuration/v1/software_bundle_revision/2/"),
			},
			// Step 3: Delete
			{
				Config:       test.LoadTestFolder(t, "resource_infinity_software_bundle_min"),
				ResourceName: "infinity_software_bundle.software_bundle-test",
				Destroy:      true,
			},
			// Step 4: Create with min config
			{
				Config: test.LoadTestFolder(t, "resource_infinity_software_bundle_min"),
				Check:  checks("/api/admin/configuration/v1/software_bundle_revision/2/"),
			},
			// Step 5: Update to full config
			{
				Config: test.LoadTestFolder(t, "resource_infinity_software_bundle_full"),
				Check:  checks("/api/admin/configuration/v1/software_bundle_revision/7/"),
			},
		},
	})
}

// TestInfinitySoftwareBundleRevisionTypeMismatch checks that selecting a revision of a different
// bundle type fails before any PATCH is sent, since Infinity itself accepts the mismatch.
func TestInfinitySoftwareBundleRevisionTypeMismatch(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	client, patches := mockSoftwareBundleClient(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(client),
		Steps: []resource.TestStep{
			{
				Config: test.LoadTestFolder(t, "resource_infinity_software_bundle_min") + `
resource "infinity_software_bundle" "mismatch" {
  bundle_type       = "webapp3"
  selected_revision = "/api/admin/configuration/v1/software_bundle_revision/3/"
}
`,
				ExpectError: regexp.MustCompile(`has\s+bundle_type\s+'webapp2'`),
			},
		},
	})

	assert.NotContains(t, *patches, "/api/admin/configuration/v1/software_bundle_revision/3/")
}
