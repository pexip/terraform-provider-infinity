/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/pexip/go-infinity-sdk/v42"
	"github.com/pexip/go-infinity-sdk/v42/config"
	"github.com/pexip/go-infinity-sdk/v42/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

// softwareBundleSim simulates Infinity's software bundle endpoints: uploading a bundle replaces
// any non-core revision of the same bundle with a new one that has the next ID.
type softwareBundleSim struct {
	mu        sync.Mutex
	nextID    int
	revisions map[int]config.SoftwareBundleRevision
	selected  string
	uploads   int
}

func newSoftwareBundleSim() *softwareBundleSim {
	return &softwareBundleSim{
		nextID: 7,
		revisions: map[int]config.SoftwareBundleRevision{
			2: {ID: 2, BundleType: "webapp3", Core: true, Revision: "43-15.0", Version: "15.0.0.86304.0.0", ResourceURI: "/api/admin/configuration/v1/software_bundle_revision/2/"},
		},
		selected: "/api/admin/configuration/v1/software_bundle_revision/2/",
	}
}

// upload simulates uploading the webapp3 16.0 bundle, from Terraform or outside it.
func (s *softwareBundleSim) upload() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.uploads++
	for id, rev := range s.revisions {
		if !rev.Core {
			delete(s.revisions, id)
		}
	}
	s.revisions[s.nextID] = config.SoftwareBundleRevision{
		ID:          s.nextID,
		BundleType:  "webapp3",
		Revision:    "43-16.0",
		Version:     "16.0.0.86149.3.0",
		ResourceURI: fmt.Sprintf("/api/admin/configuration/v1/software_bundle_revision/%d/", s.nextID),
	}
	s.nextID++
}

func (s *softwareBundleSim) client() *infinity.ClientMock {
	client := infinity.NewClientMock()

	client.On("GetJSON", mock.Anything, "configuration/v1/software_bundle_revision/", mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		s.mu.Lock()
		defer s.mu.Unlock()
		result := args.Get(3).(*config.SoftwareBundleRevisionListResponse)
		result.Objects = nil
		for _, rev := range s.revisions {
			result.Objects = append(result.Objects, rev)
		}
	}).Maybe()

	client.On("GetJSON", mock.Anything, mock.MatchedBy(func(endpoint string) bool {
		return strings.HasPrefix(endpoint, "configuration/v1/software_bundle_revision/") && endpoint != "configuration/v1/software_bundle_revision/"
	}), mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		s.mu.Lock()
		defer s.mu.Unlock()
		var id int
		_, _ = fmt.Sscanf(args.Get(1).(string), "configuration/v1/software_bundle_revision/%d/", &id)
		if rev, ok := s.revisions[id]; ok {
			*args.Get(3).(*config.SoftwareBundleRevision) = rev
		}
	}).Maybe()

	client.On("PostMultipartFormWithTimeout", mock.Anything, "command/v1/platform/software_bundle/", mock.Anything, "package", mock.Anything, mock.Anything, softwareBundleUploadTimeout, nil).Return(&types.PostResponse{}, nil).Run(func(args mock.Arguments) {
		s.upload()
	}).Maybe()

	bundle := func() config.SoftwareBundle {
		var id int
		_, _ = fmt.Sscanf(s.selected, "/api/admin/configuration/v1/software_bundle_revision/%d/", &id)
		rev := s.revisions[id]
		return config.SoftwareBundle{ID: 2, BundleType: "webapp3", SelectedRevision: &rev, ResourceURI: "/api/admin/configuration/v1/software_bundle/2/"}
	}

	client.On("GetJSON", mock.Anything, "configuration/v1/software_bundle/", mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		s.mu.Lock()
		defer s.mu.Unlock()
		args.Get(3).(*config.SoftwareBundleListResponse).Objects = []config.SoftwareBundle{bundle()}
	}).Maybe()

	client.On("GetJSON", mock.Anything, "configuration/v1/software_bundle/2/", mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		s.mu.Lock()
		defer s.mu.Unlock()
		*args.Get(3).(*config.SoftwareBundle) = bundle()
	}).Maybe()

	client.On("PatchJSON", mock.Anything, "configuration/v1/software_bundle/2/", mock.Anything, nil).Return(nil).Run(func(args mock.Arguments) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.selected = args.Get(2).(*config.SoftwareBundleUpdateRequest).SelectedRevision
	}).Maybe()

	return client
}

func softwareBundleReuploadConfig(t *testing.T, packageFile string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), packageFile)
	if err := os.WriteFile(path, []byte("tf-test software bundle"), 0600); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf(`
provider "infinity" {
  address  = "https://dev-manager.dev.pexip.network"
  username = "admin"
  password = "admin"
  insecure = true
}

resource "infinity_software_bundle_revision" "webapp3" {
  package = %q
}

resource "infinity_software_bundle" "webapp3" {
  bundle_type       = infinity_software_bundle_revision.webapp3.bundle_type
  selected_revision = infinity_software_bundle_revision.webapp3.id
}
`, path)
}

// TestInfinitySoftwareBundleRevisionReuploadedOutsideTerraform checks that when the same bundle is
// uploaded again outside Terraform, the revision is reported as deleted and uploaded again (so the
// drift is visible), and the bundle resource is updated in place rather than replaced.
func TestInfinitySoftwareBundleRevisionReuploadedOutsideTerraform(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	sim := newSoftwareBundleSim()
	cfg := softwareBundleReuploadConfig(t, "tf-test-webapp3-reupload.bundle")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(sim.client()),
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("infinity_software_bundle_revision.webapp3", "id", "/api/admin/configuration/v1/software_bundle_revision/7/"),
					resource.TestCheckResourceAttr("infinity_software_bundle.webapp3", "selected_revision", "/api/admin/configuration/v1/software_bundle_revision/7/"),
				),
			},
			{
				// The same bundle is uploaded outside Terraform (revision 7 becomes 8), and the
				// bundle's selection is changed back to the core revision.
				PreConfig: func() {
					sim.upload()
					sim.mu.Lock()
					sim.selected = "/api/admin/configuration/v1/software_bundle_revision/2/"
					sim.mu.Unlock()
				},
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("infinity_software_bundle_revision.webapp3", plancheck.ResourceActionCreate),
						plancheck.ExpectResourceAction("infinity_software_bundle.webapp3", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("infinity_software_bundle_revision.webapp3", "id", "/api/admin/configuration/v1/software_bundle_revision/9/"),
					resource.TestCheckResourceAttr("infinity_software_bundle.webapp3", "selected_revision", "/api/admin/configuration/v1/software_bundle_revision/9/"),
				),
			},
		},
	})

	// Terraform uploaded, someone uploaded outside Terraform, then Terraform uploaded again
	assert.Equal(t, 3, sim.uploads)
}

// TestInfinitySoftwareBundleUpdatedInPlaceWhenRevisionReplaced checks that replacing the revision
// resource (a new package path) updates the bundle in place instead of replacing it, which would
// briefly restore the core revision.
func TestInfinitySoftwareBundleUpdatedInPlaceWhenRevisionReplaced(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	sim := newSoftwareBundleSim()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(sim.client()),
		Steps: []resource.TestStep{
			{
				Config: softwareBundleReuploadConfig(t, "tf-test-webapp3-a.bundle"),
			},
			{
				Config: softwareBundleReuploadConfig(t, "tf-test-webapp3-b.bundle"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("infinity_software_bundle_revision.webapp3", plancheck.ResourceActionDestroyBeforeCreate),
						plancheck.ExpectResourceAction("infinity_software_bundle.webapp3", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("infinity_software_bundle_revision.webapp3", "id", "/api/admin/configuration/v1/software_bundle_revision/8/"),
					resource.TestCheckResourceAttr("infinity_software_bundle.webapp3", "bundle_type", "webapp3"),
					resource.TestCheckResourceAttr("infinity_software_bundle.webapp3", "selected_revision", "/api/admin/configuration/v1/software_bundle_revision/8/"),
				),
			},
		},
	})
}
