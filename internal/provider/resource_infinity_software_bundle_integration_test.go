//go:build integration

/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"crypto/tls"
	"net/http"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/pexip/go-infinity-sdk/v42"
	"github.com/stretchr/testify/require"

	"github.com/pexip/terraform-provider-infinity/internal/log"
	"github.com/pexip/terraform-provider-infinity/internal/test"
)

// TestInfinitySoftwareBundleIntegration uploads a webapp3 software bundle, selects it, and
// restores the core revision. Set INFINITY_SOFTWARE_BUNDLE_PATH to the path of a webapp3
// bundle file; the test is skipped otherwise. Uploads take about a minute each.
func TestInfinitySoftwareBundleIntegration(t *testing.T) {
	bundlePath := os.Getenv("INFINITY_SOFTWARE_BUNDLE_PATH")
	if bundlePath == "" {
		t.Skip("INFINITY_SOFTWARE_BUNDLE_PATH is not set; skipping software bundle integration test")
	}
	t.Setenv("TF_ACC", "1")

	baseTransport := &http.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true, // We need this because default certificate is not trusted
			MinVersion:         tls.VersionTLS12,
		},
		MaxIdleConns:        30,
		MaxIdleConnsPerHost: 5,
		IdleConnTimeout:     60 * time.Second,
	}

	var transport http.RoundTripper = baseTransport
	if os.Getenv("DEBUG_HTTP") != "" {
		transport = &log.LoggingTransport{
			Base: baseTransport,
		}
	}

	client, err := infinity.New(
		infinity.WithBaseURL(test.INFINITY_BASE_URL),
		infinity.WithBasicAuth(test.INFINITY_USERNAME, test.INFINITY_PASSWORD),
		infinity.WithMaxRetries(2),
		infinity.WithTransport(transport),
	)
	require.NoError(t, err)

	// Core revisions ship with Infinity and cannot be created in Terraform, so look up the
	// core webapp3 revision for the min configuration.
	revisions, err := listSoftwareBundleRevisions(t.Context(), client)
	require.NoError(t, err)
	coreRevision := ""
	for _, rev := range revisions {
		if rev.BundleType == "webapp3" && rev.Core {
			coreRevision = rev.ResourceURI
		}
	}
	require.NotEmpty(t, coreRevision, "no core webapp3 software bundle revision found")

	t.Setenv("TF_VAR_software_bundle_path", bundlePath)
	t.Setenv("TF_VAR_software_bundle_core_revision", coreRevision)

	uploadedChecks := resource.ComposeTestCheckFunc(
		resource.TestCheckResourceAttrSet("infinity_software_bundle_revision.software_bundle_revision-test", "id"),
		resource.TestCheckResourceAttrSet("infinity_software_bundle_revision.software_bundle_revision-test", "resource_id"),
		resource.TestCheckResourceAttr("infinity_software_bundle_revision.software_bundle_revision-test", "package", bundlePath),
		resource.TestCheckResourceAttr("infinity_software_bundle_revision.software_bundle_revision-test", "bundle_type", "webapp3"),
		resource.TestCheckResourceAttr("infinity_software_bundle_revision.software_bundle_revision-test", "core", "false"),
		resource.TestCheckResourceAttrSet("infinity_software_bundle_revision.software_bundle_revision-test", "revision"),
		resource.TestCheckResourceAttrSet("infinity_software_bundle_revision.software_bundle_revision-test", "version"),
		resource.TestCheckResourceAttrSet("infinity_software_bundle.software_bundle-test", "id"),
		resource.TestCheckResourceAttrSet("infinity_software_bundle.software_bundle-test", "resource_id"),
		resource.TestCheckResourceAttr("infinity_software_bundle.software_bundle-test", "bundle_type", "webapp3"),
		resource.TestCheckResourceAttrPair("infinity_software_bundle.software_bundle-test", "selected_revision", "infinity_software_bundle_revision.software_bundle_revision-test", "id"),
	)
	coreChecks := resource.ComposeTestCheckFunc(
		resource.TestCheckResourceAttrSet("infinity_software_bundle.software_bundle-test", "id"),
		resource.TestCheckResourceAttrSet("infinity_software_bundle.software_bundle-test", "resource_id"),
		resource.TestCheckResourceAttr("infinity_software_bundle.software_bundle-test", "bundle_type", "webapp3"),
		resource.TestCheckResourceAttr("infinity_software_bundle.software_bundle-test", "selected_revision", coreRevision),
	)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(client),
		Steps: []resource.TestStep{
			// Step 1: Create with full config (upload the bundle and select it)
			{
				Config: test.LoadTestFolder(t, "resource_infinity_software_bundle_full_integration"),
				Check:  uploadedChecks,
			},
			// Step 2: Update to min config (select the core revision; the revision leaves state)
			{
				Config: test.LoadTestFolder(t, "resource_infinity_software_bundle_min_integration"),
				Check:  coreChecks,
			},
			// Step 3: Delete
			{
				Config:       test.LoadTestFolder(t, "resource_infinity_software_bundle_min_integration"),
				ResourceName: "infinity_software_bundle.software_bundle-test",
				Destroy:      true,
			},
			// Step 4: Create with min config
			{
				Config: test.LoadTestFolder(t, "resource_infinity_software_bundle_min_integration"),
				Check:  coreChecks,
			},
			// Step 5: Update to full config (upload the bundle again, which creates a new revision ID)
			{
				Config: test.LoadTestFolder(t, "resource_infinity_software_bundle_full_integration"),
				Check: resource.ComposeTestCheckFunc(
					uploadedChecks,
					resource.TestMatchResourceAttr("infinity_software_bundle_revision.software_bundle_revision-test", "id", regexp.MustCompile(`^/api/admin/configuration/v1/software_bundle_revision/\d+/$`)),
				),
			},
		},
	})
}
