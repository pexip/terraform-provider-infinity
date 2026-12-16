/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/pexip/go-infinity-sdk/v42/config"
	"github.com/pexip/go-infinity-sdk/v42/types"
	"github.com/stretchr/testify/mock"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/pexip/go-infinity-sdk/v42"

	"github.com/pexip/terraform-provider-infinity/internal/test"
)

func TestInfinityIdentityProviderGroup(t *testing.T) {
	t.Parallel()
	_ = os.Setenv("TF_ACC", "1")

	// Create a mock client and set up expectations
	client := infinity.NewClientMock()

	// Related identity provider: hardcoded mock, state built from the create request
	idpURI := "/api/admin/configuration/v1/identity_provider/456/"
	idpState := &config.IdentityProvider{}
	client.On("PostWithResponse", mock.Anything, "configuration/v1/identity_provider/", mock.Anything, mock.Anything).Return(&types.PostResponse{
		Body:        []byte(""),
		ResourceURI: idpURI,
	}, nil).Run(func(args mock.Arguments) {
		createReq := args.Get(2).(*config.IdentityProviderCreateRequest)
		data, _ := json.Marshal(createReq)
		*idpState = config.IdentityProvider{}
		_ = json.Unmarshal(data, idpState)
		idpState.ID = 456
		idpState.ResourceURI = idpURI
	}).Maybe()
	client.On("GetJSON", mock.Anything, "configuration/v1/identity_provider/456/", mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		idp := args.Get(3).(*config.IdentityProvider)
		*idp = *idpState
	}).Maybe()
	client.On("DeleteJSON", mock.Anything, "configuration/v1/identity_provider/456/", mock.Anything).Return(nil).Maybe()

	// Shared state for mocking
	mockState := &config.IdentityProviderGroup{}

	// The API returns full identity provider objects for the group
	toIdentityProviders := func(uris []string) []config.IdentityProvider {
		idps := make([]config.IdentityProvider, 0, len(uris))
		for _, uri := range uris {
			idps = append(idps, config.IdentityProvider{
				ID:          456,
				Name:        idpState.Name,
				ResourceURI: uri,
			})
		}
		return idps
	}

	// Mock the CreateIdentityprovidergroup API call
	createResponse := &types.PostResponse{
		Body:        []byte(""),
		ResourceURI: "/api/admin/configuration/v1/identity_provider_group/123/",
	}
	client.On("PostWithResponse", mock.Anything, "configuration/v1/identity_provider_group/", mock.Anything, mock.Anything).Return(createResponse, nil).Run(func(args mock.Arguments) {
		createReq := args.Get(2).(*config.IdentityProviderGroupCreateRequest)
		*mockState = config.IdentityProviderGroup{
			ID:               123,
			ResourceURI:      "/api/admin/configuration/v1/identity_provider_group/123/",
			Name:             createReq.Name,
			Description:      createReq.Description,
			IdentityProvider: toIdentityProviders(createReq.IdentityProvider),
		}
	})

	// Mock the GetIdentityprovidergroup API call for Read operations
	client.On("GetJSON", mock.Anything, "configuration/v1/identity_provider_group/123/", mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		identity_provider_group := args.Get(3).(*config.IdentityProviderGroup)
		*identity_provider_group = *mockState
	}).Maybe()

	// Mock the UpdateIdentityprovidergroup API call
	client.On("PutJSON", mock.Anything, "configuration/v1/identity_provider_group/123/", mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		updateRequest := args.Get(2).(*config.IdentityProviderGroupUpdateRequest)
		identity_provider_group := args.Get(3).(*config.IdentityProviderGroup)

		// Update mock state based on request
		mockState.Name = updateRequest.Name
		mockState.Description = updateRequest.Description
		mockState.IdentityProvider = toIdentityProviders(updateRequest.IdentityProvider)

		// Return updated state
		*identity_provider_group = *mockState
	}).Maybe()

	// Mock the DeleteIdentityprovidergroup API call
	client.On("DeleteJSON", mock.Anything, mock.MatchedBy(func(path string) bool {
		return path == "configuration/v1/identity_provider_group/123/"
	}), mock.Anything).Return(nil)

	testInfinityIdentityProviderGroup(t, client)
}

func testInfinityIdentityProviderGroup(t *testing.T, client InfinityClient) {
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: getTestProtoV6ProviderFactories(client),
		Steps: []resource.TestStep{
			// Step 1: Create with full config
			{
				Config: test.LoadTestFolder(t, "resource_infinity_identity_provider_group_full"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("infinity_identity_provider_group.tf-test-identity-provider-group", "id"),
					resource.TestCheckResourceAttrSet("infinity_identity_provider_group.tf-test-identity-provider-group", "resource_id"),
					resource.TestCheckResourceAttr("infinity_identity_provider_group.tf-test-identity-provider-group", "name", "tf-test-identity-provider-group-full"),
					resource.TestCheckResourceAttr("infinity_identity_provider_group.tf-test-identity-provider-group", "description", "Test Identity Provider Group Description"),
					resource.TestCheckResourceAttr("infinity_identity_provider_group.tf-test-identity-provider-group", "identity_provider.#", "1"),
					resource.TestCheckTypeSetElemAttrPair("infinity_identity_provider_group.tf-test-identity-provider-group", "identity_provider.*", "infinity_identity_provider.tf-test-identity-provider", "id"),
				),
			},
			// Step 2: Update to min config
			{
				Config: test.LoadTestFolder(t, "resource_infinity_identity_provider_group_min"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("infinity_identity_provider_group.tf-test-identity-provider-group", "id"),
					resource.TestCheckResourceAttrSet("infinity_identity_provider_group.tf-test-identity-provider-group", "resource_id"),
					resource.TestCheckResourceAttr("infinity_identity_provider_group.tf-test-identity-provider-group", "name", "tf-test-identity-provider-group"),
					resource.TestCheckResourceAttr("infinity_identity_provider_group.tf-test-identity-provider-group", "description", ""),
					resource.TestCheckResourceAttr("infinity_identity_provider_group.tf-test-identity-provider-group", "identity_provider.#", "0"),
				),
			},
			// Step 3: Destroy
			{
				Config:  test.LoadTestFolder(t, "resource_infinity_identity_provider_group_min"),
				Destroy: true,
			},
			// Step 4: Create with min config
			{
				Config: test.LoadTestFolder(t, "resource_infinity_identity_provider_group_min"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("infinity_identity_provider_group.tf-test-identity-provider-group", "id"),
					resource.TestCheckResourceAttrSet("infinity_identity_provider_group.tf-test-identity-provider-group", "resource_id"),
					resource.TestCheckResourceAttr("infinity_identity_provider_group.tf-test-identity-provider-group", "name", "tf-test-identity-provider-group"),
					resource.TestCheckResourceAttr("infinity_identity_provider_group.tf-test-identity-provider-group", "description", ""),
					resource.TestCheckResourceAttr("infinity_identity_provider_group.tf-test-identity-provider-group", "identity_provider.#", "0"),
				),
			},
			// Step 5: Update to full config
			{
				Config: test.LoadTestFolder(t, "resource_infinity_identity_provider_group_full"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("infinity_identity_provider_group.tf-test-identity-provider-group", "id"),
					resource.TestCheckResourceAttrSet("infinity_identity_provider_group.tf-test-identity-provider-group", "resource_id"),
					resource.TestCheckResourceAttr("infinity_identity_provider_group.tf-test-identity-provider-group", "name", "tf-test-identity-provider-group-full"),
					resource.TestCheckResourceAttr("infinity_identity_provider_group.tf-test-identity-provider-group", "description", "Test Identity Provider Group Description"),
					resource.TestCheckResourceAttr("infinity_identity_provider_group.tf-test-identity-provider-group", "identity_provider.#", "1"),
					resource.TestCheckTypeSetElemAttrPair("infinity_identity_provider_group.tf-test-identity-provider-group", "identity_provider.*", "infinity_identity_provider.tf-test-identity-provider", "id"),
				),
			},
		},
	})
}
