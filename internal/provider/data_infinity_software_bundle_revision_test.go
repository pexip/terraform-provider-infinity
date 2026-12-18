/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/pexip/go-infinity-sdk/v42"
	"github.com/pexip/go-infinity-sdk/v42/config"
	"github.com/stretchr/testify/mock"

	"github.com/pexip/terraform-provider-infinity/internal/test"
)

const softwareBundleRevisionDataSourceProvider = `
provider "infinity" {
  address  = "https://dev-manager.dev.pexip.network"
  username = "admin"
  password = "admin"
  insecure = true
}
`

func mockSoftwareBundleRevisionListClient() *infinity.ClientMock {
	client := infinity.NewClientMock()
	client.On("GetJSON", mock.Anything, "configuration/v1/software_bundle_revision/", mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		result := args.Get(3).(*config.SoftwareBundleRevisionListResponse)
		result.Objects = nil
		for _, rev := range newSoftwareBundleTestRevisions() {
			result.Objects = append(result.Objects, *rev)
		}
	}).Maybe()
	return client
}

func TestInfinitySoftwareBundleRevisionDataSource(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	client := mockSoftwareBundleRevisionListClient()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(client),
		Steps: []resource.TestStep{
			// Full config: every filter set
			{
				Config: test.LoadTestFolder(t, "data_infinity_software_bundle_revision_full"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("data.infinity_software_bundle_revision.software_bundle_revision-test", "id", "/api/admin/configuration/v1/software_bundle_revision/7/"),
					resource.TestCheckResourceAttr("data.infinity_software_bundle_revision.software_bundle_revision-test", "resource_id", "7"),
					resource.TestCheckResourceAttr("data.infinity_software_bundle_revision.software_bundle_revision-test", "bundle_type", "webapp3"),
					resource.TestCheckResourceAttr("data.infinity_software_bundle_revision.software_bundle_revision-test", "core", "false"),
					resource.TestCheckResourceAttr("data.infinity_software_bundle_revision.software_bundle_revision-test", "revision", "43-16.0"),
					resource.TestCheckResourceAttr("data.infinity_software_bundle_revision.software_bundle_revision-test", "version", "16.0.0.86149.3.0"),
				),
			},
			// Min config: core webapp3 revision
			{
				Config: test.LoadTestFolder(t, "data_infinity_software_bundle_revision_min"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("data.infinity_software_bundle_revision.software_bundle_revision-test", "id", "/api/admin/configuration/v1/software_bundle_revision/2/"),
					resource.TestCheckResourceAttr("data.infinity_software_bundle_revision.software_bundle_revision-test", "resource_id", "2"),
					resource.TestCheckResourceAttr("data.infinity_software_bundle_revision.software_bundle_revision-test", "bundle_type", "webapp3"),
					resource.TestCheckResourceAttr("data.infinity_software_bundle_revision.software_bundle_revision-test", "core", "true"),
					resource.TestCheckResourceAttr("data.infinity_software_bundle_revision.software_bundle_revision-test", "revision", "43-15.0"),
					resource.TestCheckResourceAttr("data.infinity_software_bundle_revision.software_bundle_revision-test", "version", "15.0.0.86304.0.0"),
				),
			},
		},
	})
}

func TestInfinitySoftwareBundleRevisionDataSourceErrors(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	client := mockSoftwareBundleRevisionListClient()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(client),
		Steps: []resource.TestStep{
			{
				Config: softwareBundleRevisionDataSourceProvider + `
data "infinity_software_bundle_revision" "test" {}
`,
				ExpectError: regexp.MustCompile(`Missing Attribute Configuration`),
			},
			{
				Config: softwareBundleRevisionDataSourceProvider + `
data "infinity_software_bundle_revision" "test" {
  bundle_type = "pexrtc"
}
`,
				ExpectError: regexp.MustCompile(`No software bundle revision matches the configured filters`),
			},
			{
				Config: softwareBundleRevisionDataSourceProvider + `
data "infinity_software_bundle_revision" "test" {
  bundle_type = "webapp3"
}
`,
				ExpectError: regexp.MustCompile(`(?s)2 software bundle revisions match.*software_bundle_revision/2/.*software_bundle_revision/7/`),
			},
		},
	})
}
