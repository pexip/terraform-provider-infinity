/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/pexip/go-infinity-sdk/v42"
	"github.com/pexip/go-infinity-sdk/v42/config"
	"github.com/pexip/go-infinity-sdk/v42/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const softwareBundleRevisionURIFormat = "/api/admin/configuration/v1/software_bundle_revision/%d/"

// softwareBundleSimRevisions describes the revision Infinity creates when a bundle of each type is uploaded.
var softwareBundleSimRevisions = map[string][2]string{
	"webapp3": {"43-16.0", "16.0.0.86149.3.0"},
	"webapp2": {"43-1.16", "1.16.0.86149.3.0"},
	"pexrtc":  {"43-44.0", "44.0.0.86149.3.0"},
}

type softwareBundleSimBundle struct {
	id         int
	bundleType string
	selected   string
}

// softwareBundleSim simulates Infinity's software bundle endpoints. Uploading a bundle replaces
// any non-core revision of the same type with a new one that has the next ID. The bundle type
// is taken from the uploaded filename.
type softwareBundleSim struct {
	mu        sync.Mutex
	nextID    int
	revisions map[int]config.SoftwareBundleRevision
	bundles   map[int]*softwareBundleSimBundle
	uploads   int
	patches   []string

	// uploadDelay slows uploads down so concurrent uploads overlap.
	uploadDelay time.Duration
	// extraRevisionOnUpload simulates an unrelated upload finishing at the same time.
	extraRevisionOnUpload bool
	// failRestoreOnce makes the first PATCH that restores the webapp3 core revision fail with this error.
	failRestoreOnce error
}

func newSoftwareBundleSim() *softwareBundleSim {
	s := &softwareBundleSim{
		nextID:    7,
		revisions: map[int]config.SoftwareBundleRevision{},
		bundles:   map[int]*softwareBundleSimBundle{},
	}
	for id, core := range map[int][3]string{
		1: {"pexrtc", "43-43.0", "43.0.0.86304.0.0"},
		2: {"webapp3", "43-15.0", "15.0.0.86304.0.0"},
		3: {"webapp2", "43-1.15", "1.15.0.86304.0.0"},
	} {
		uri := fmt.Sprintf(softwareBundleRevisionURIFormat, id)
		s.revisions[id] = config.SoftwareBundleRevision{ID: id, BundleType: core[0], Core: true, Revision: core[1], Version: core[2], ResourceURI: uri}
		s.bundles[id] = &softwareBundleSimBundle{id: id, bundleType: core[0], selected: uri}
	}
	return s
}

func softwareBundleTypeFromFilename(filename string) string {
	for _, bundleType := range []string{"pexrtc", "webapp2"} {
		if strings.Contains(filename, bundleType) {
			return bundleType
		}
	}
	return "webapp3"
}

// addRevision adds a new revision of the bundle type, replacing any non-core revision of that type.
// The caller must hold s.mu.
func (s *softwareBundleSim) addRevision(bundleType string) {
	for id, rev := range s.revisions {
		if !rev.Core && rev.BundleType == bundleType {
			delete(s.revisions, id)
		}
	}
	meta := softwareBundleSimRevisions[bundleType]
	s.revisions[s.nextID] = config.SoftwareBundleRevision{
		ID:          s.nextID,
		BundleType:  bundleType,
		Revision:    meta[0],
		Version:     meta[1],
		ResourceURI: fmt.Sprintf(softwareBundleRevisionURIFormat, s.nextID),
	}
	s.nextID++
}

// upload simulates uploading a bundle, from Terraform or outside it.
func (s *softwareBundleSim) upload(filename string) {
	time.Sleep(s.uploadDelay)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.uploads++
	s.addRevision(softwareBundleTypeFromFilename(filename))
	if s.extraRevisionOnUpload {
		s.addRevision("webapp2")
	}
}

func (s *softwareBundleSim) selected(bundleID int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bundles[bundleID].selected
}

// bundle returns the API representation of a bundle. The caller must hold s.mu.
func (s *softwareBundleSim) bundle(id int) config.SoftwareBundle {
	b := s.bundles[id]
	var revID int
	_, _ = fmt.Sscanf(b.selected, softwareBundleRevisionURIFormat, &revID)
	rev := s.revisions[revID]
	return config.SoftwareBundle{ID: id, BundleType: b.bundleType, SelectedRevision: &rev, ResourceURI: fmt.Sprintf("/api/admin/configuration/v1/software_bundle/%d/", id)}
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
		s.upload(args.Get(4).(string))
	}).Maybe()

	client.On("GetJSON", mock.Anything, "configuration/v1/software_bundle/", mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		s.mu.Lock()
		defer s.mu.Unlock()
		result := args.Get(3).(*config.SoftwareBundleListResponse)
		result.Objects = nil
		for id := range s.bundles {
			result.Objects = append(result.Objects, s.bundle(id))
		}
	}).Maybe()

	isBundleDetail := mock.MatchedBy(func(endpoint string) bool {
		return strings.HasPrefix(endpoint, "configuration/v1/software_bundle/") && endpoint != "configuration/v1/software_bundle/"
	})
	bundleID := func(endpoint string) int {
		var id int
		_, _ = fmt.Sscanf(endpoint, "configuration/v1/software_bundle/%d/", &id)
		return id
	}

	client.On("GetJSON", mock.Anything, isBundleDetail, mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		s.mu.Lock()
		defer s.mu.Unlock()
		*args.Get(3).(*config.SoftwareBundle) = s.bundle(bundleID(args.Get(1).(string)))
	}).Maybe()

	if s.failRestoreOnce != nil {
		// Registered before the general PATCH expectation so it is matched first, once.
		client.On("PatchJSON", mock.Anything, "configuration/v1/software_bundle/2/", mock.MatchedBy(func(req *config.SoftwareBundleUpdateRequest) bool {
			return req.SelectedRevision == fmt.Sprintf(softwareBundleRevisionURIFormat, 2)
		}), nil).Return(s.failRestoreOnce).Once()
	}

	client.On("PatchJSON", mock.Anything, isBundleDetail, mock.Anything, nil).Return(nil).Run(func(args mock.Arguments) {
		s.mu.Lock()
		defer s.mu.Unlock()
		uri := args.Get(2).(*config.SoftwareBundleUpdateRequest).SelectedRevision
		s.patches = append(s.patches, uri)
		s.bundles[bundleID(args.Get(1).(string))].selected = uri
	}).Maybe()

	return client
}

const softwareBundleSimProvider = `
provider "infinity" {
  address  = "https://dev-manager.dev.pexip.network"
  username = "admin"
  password = "admin"
  insecure = true
}
`

// writeSoftwareBundleFile creates a placeholder bundle file and returns its path.
func writeSoftwareBundleFile(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte("tf-test software bundle"), 0600))
	return path
}

// softwareBundleSimConfig uploads packageFile and selects it. With an empty bundleType the
// bundle's bundle_type references the revision; otherwise it is set to bundleType.
func softwareBundleSimConfig(t *testing.T, packageFile, bundleType string) string {
	t.Helper()
	bundleTypeExpr := "infinity_software_bundle_revision.bundle.bundle_type"
	if bundleType != "" {
		bundleTypeExpr = fmt.Sprintf("%q", bundleType)
	}
	return softwareBundleSimProvider + fmt.Sprintf(`
resource "infinity_software_bundle_revision" "bundle" {
  package = %q
}

resource "infinity_software_bundle" "bundle" {
  bundle_type       = %s
  selected_revision = infinity_software_bundle_revision.bundle.id
}
`, writeSoftwareBundleFile(t, packageFile), bundleTypeExpr)
}

func revisionURI(id int) string {
	return fmt.Sprintf(softwareBundleRevisionURIFormat, id)
}

// TestInfinitySoftwareBundleRevisionReuploadedOutsideTerraform checks that when the same bundle is
// uploaded again outside Terraform, the revision is reported as deleted and uploaded again (so the
// drift is visible), and the bundle resource is updated in place rather than replaced.
func TestInfinitySoftwareBundleRevisionReuploadedOutsideTerraform(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	sim := newSoftwareBundleSim()
	cfg := softwareBundleSimConfig(t, "tf-test-webapp3-reupload.bundle", "webapp3")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(sim.client()),
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("infinity_software_bundle_revision.bundle", "id", revisionURI(7)),
					resource.TestCheckResourceAttr("infinity_software_bundle.bundle", "selected_revision", revisionURI(7)),
				),
			},
			{
				// The same bundle is uploaded outside Terraform (revision 7 becomes 8), and the
				// bundle's selection is changed back to the core revision.
				PreConfig: func() {
					sim.upload("webapp3.bundle")
					sim.mu.Lock()
					sim.bundles[2].selected = revisionURI(2)
					sim.mu.Unlock()
				},
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("infinity_software_bundle_revision.bundle", plancheck.ResourceActionCreate),
						plancheck.ExpectResourceAction("infinity_software_bundle.bundle", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("infinity_software_bundle_revision.bundle", "id", revisionURI(9)),
					resource.TestCheckResourceAttr("infinity_software_bundle.bundle", "selected_revision", revisionURI(9)),
				),
			},
		},
	})

	// Terraform uploaded, someone uploaded outside Terraform, then Terraform uploaded again
	assert.Equal(t, 3, sim.uploads)
}

// TestInfinitySoftwareBundleUpdatedInPlaceWhenRevisionReplaced checks that replacing the revision
// (a new package path) updates a bundle with a literal bundle_type in place.
func TestInfinitySoftwareBundleUpdatedInPlaceWhenRevisionReplaced(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	sim := newSoftwareBundleSim()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(sim.client()),
		Steps: []resource.TestStep{
			{
				Config: softwareBundleSimConfig(t, "tf-test-webapp3-a.bundle", "webapp3"),
			},
			{
				Config: softwareBundleSimConfig(t, "tf-test-webapp3-b.bundle", "webapp3"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("infinity_software_bundle_revision.bundle", plancheck.ResourceActionDestroyBeforeCreate),
						plancheck.ExpectResourceAction("infinity_software_bundle.bundle", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.TestCheckResourceAttr("infinity_software_bundle.bundle", "selected_revision", revisionURI(8)),
			},
		},
	})
}

// TestInfinitySoftwareBundleReplacedWhenBundleTypeReferencesRevision documents that a bundle whose
// bundle_type references the revision is replaced when the revision is replaced, because the
// bundle_type is unknown until after the upload.
func TestInfinitySoftwareBundleReplacedWhenBundleTypeReferencesRevision(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	sim := newSoftwareBundleSim()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(sim.client()),
		Steps: []resource.TestStep{
			{
				Config: softwareBundleSimConfig(t, "tf-test-webapp3-a.bundle", ""),
			},
			{
				Config: softwareBundleSimConfig(t, "tf-test-webapp3-b.bundle", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("infinity_software_bundle_revision.bundle", plancheck.ResourceActionDestroyBeforeCreate),
						plancheck.ExpectResourceAction("infinity_software_bundle.bundle", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: resource.TestCheckResourceAttr("infinity_software_bundle.bundle", "selected_revision", revisionURI(8)),
			},
		},
	})
}

// TestInfinitySoftwareBundleTypeChangeReplaces checks that changing bundle_type replaces the
// resource: the old bundle's core revision is restored and the new bundle is selected.
func TestInfinitySoftwareBundleTypeChangeReplaces(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	sim := newSoftwareBundleSim()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(sim.client()),
		Steps: []resource.TestStep{
			{
				Config: softwareBundleSimConfig(t, "tf-test-webapp3.bundle", "webapp3"),
				Check:  resource.TestCheckResourceAttr("infinity_software_bundle.bundle", "id", "/api/admin/configuration/v1/software_bundle/2/"),
			},
			{
				Config: softwareBundleSimConfig(t, "tf-test-webapp2.bundle", "webapp2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("infinity_software_bundle.bundle", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("infinity_software_bundle.bundle", "id", "/api/admin/configuration/v1/software_bundle/3/"),
					resource.TestCheckResourceAttr("infinity_software_bundle.bundle", "bundle_type", "webapp2"),
					resource.TestCheckResourceAttr("infinity_software_bundle.bundle", "selected_revision", revisionURI(8)),
					func(*terraform.State) error {
						if got := sim.selected(2); got != revisionURI(2) {
							return fmt.Errorf("expected webapp3 bundle to be restored to its core revision, got %s", got)
						}
						return nil
					},
				),
			},
		},
	})
}

// TestInfinitySoftwareBundleDestroyKeepsStateOnLookupError checks that a DNS lookup failure while
// restoring the core revision fails the destroy and keeps the resource in state, so the restore
// is retried, instead of silently removing it.
func TestInfinitySoftwareBundleDestroyKeepsStateOnLookupError(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	sim := newSoftwareBundleSim()
	sim.failRestoreOnce = errors.New("failed to perform HTTP request: dial tcp: lookup test-mgr.example.com: no such host")
	cfg := softwareBundleSimConfig(t, "tf-test-webapp3.bundle", "webapp3")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(sim.client()),
		Steps: []resource.TestStep{
			{
				Config: cfg,
			},
			{
				Config:      cfg,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`no\s+such\s+host`),
			},
			{
				// The bundle is still in state, so nothing needs to change
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("infinity_software_bundle.bundle", plancheck.ResourceActionNoop),
					},
				},
			},
		},
	})

	// The final destroy retried the restore successfully
	assert.Equal(t, revisionURI(2), sim.selected(2))
}

// TestInfinitySoftwareBundleRevisionConcurrentUploads checks that two revision resources applied in
// parallel each track the revision created by their own upload.
func TestInfinitySoftwareBundleRevisionConcurrentUploads(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	sim := newSoftwareBundleSim()
	sim.uploadDelay = 300 * time.Millisecond

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(sim.client()),
		Steps: []resource.TestStep{
			{
				Config: softwareBundleSimProvider + fmt.Sprintf(`
resource "infinity_software_bundle_revision" "webapp3" {
  package = %q
}

resource "infinity_software_bundle_revision" "pexrtc" {
  package = %q
}
`, writeSoftwareBundleFile(t, "tf-test-webapp3.bundle"), writeSoftwareBundleFile(t, "tf-test-pexrtc.bundle")),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("infinity_software_bundle_revision.webapp3", "bundle_type", "webapp3"),
					resource.TestCheckResourceAttr("infinity_software_bundle_revision.webapp3", "revision", "43-16.0"),
					resource.TestCheckResourceAttr("infinity_software_bundle_revision.pexrtc", "bundle_type", "pexrtc"),
					resource.TestCheckResourceAttr("infinity_software_bundle_revision.pexrtc", "revision", "43-44.0"),
				),
			},
		},
	})
}

// TestInfinitySoftwareBundleRevisionAmbiguousUpload checks that Create fails, rather than guessing,
// when more than one new revision appears during an upload.
func TestInfinitySoftwareBundleRevisionAmbiguousUpload(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	sim := newSoftwareBundleSim()
	sim.extraRevisionOnUpload = true

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(sim.client()),
		Steps: []resource.TestStep{
			{
				Config: softwareBundleSimProvider + fmt.Sprintf(`
resource "infinity_software_bundle_revision" "webapp3" {
  package = %q
}
`, writeSoftwareBundleFile(t, "tf-test-webapp3.bundle")),
				ExpectError: regexp.MustCompile(`2\s+new\s+software\s+bundle\s+revisions\s+appeared\s+during\s+the\s+upload`),
			},
		},
	})
}

// TestListSoftwareBundleRevisionsPaginates checks that every page of revisions is fetched.
func TestListSoftwareBundleRevisionsPaginates(t *testing.T) {
	t.Parallel()

	const total = 2*softwareBundleRevisionPageSize + 5
	client := infinity.NewClientMock()
	var offsets []string

	client.On("GetJSON", mock.Anything, "configuration/v1/software_bundle_revision/", mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		params := args.Get(2).(*url.Values)
		offsets = append(offsets, params.Get("offset"))
		var offset int
		_, _ = fmt.Sscanf(params.Get("offset"), "%d", &offset)

		result := args.Get(3).(*config.SoftwareBundleRevisionListResponse)
		result.Objects = nil
		for id := offset + 1; id <= total && id <= offset+softwareBundleRevisionPageSize; id++ {
			result.Objects = append(result.Objects, config.SoftwareBundleRevision{ID: id, ResourceURI: revisionURI(id)})
		}
		result.Meta.Next = ""
		if offset+softwareBundleRevisionPageSize < total {
			result.Meta.Next = "next"
		}
	})

	revisions, err := listSoftwareBundleRevisions(t.Context(), client)
	require.NoError(t, err)
	assert.Len(t, revisions, total)
	assert.Equal(t, total, revisions[len(revisions)-1].ID)
	assert.Equal(t, []string{"", "100", "200"}, offsets)
}
