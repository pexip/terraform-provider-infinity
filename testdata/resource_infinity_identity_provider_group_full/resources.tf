/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

locals {
  uuid = "6f1c9a2e-3b4d-4e5f-8a7b-9c0d1e2f3a4b"
}

resource "infinity_identity_provider" "tf-test-identity-provider" {
  name                           = "tf-test-identity-provider-for-group"
  uuid                           = local.uuid
  assertion_consumer_service_url = "https://test.com/oidcconsumer/${local.uuid}"
  idp_type                       = "oidc"
  sso_url                        = "https://idp.example.com/authorize"
  idp_entity_id                  = "https://idp.example.com"
  oidc_flow                      = "implicit"
  oidc_client_id                 = "tf-test-client-id"
  oidc_jwks_url                  = "https://idp.example.com/.well-known/jwks.json"
}

resource "infinity_identity_provider_group" "tf-test-identity-provider-group" {
  name        = "tf-test-identity-provider-group-full"
  description = "Test Identity Provider Group Description"
  identity_provider = [
    infinity_identity_provider.tf-test-identity-provider.id,
  ]
}
