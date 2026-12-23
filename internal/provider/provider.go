/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/pexip/go-infinity-sdk/v42"
	"github.com/pexip/go-infinity-sdk/v42/command"
	"github.com/pexip/go-infinity-sdk/v42/config"
	"github.com/pexip/go-infinity-sdk/v42/history"
	"github.com/pexip/go-infinity-sdk/v42/status"

	"github.com/pexip/terraform-provider-infinity/internal/provider/validators"
	"github.com/pexip/terraform-provider-infinity/internal/version"
)

var (
	_ provider.Provider            = (*PexipProvider)(nil)
	_ provider.ProviderWithActions = (*PexipProvider)(nil)
)

type PexipProviderModel struct {
	Address  types.String `tfsdk:"address"`
	Username types.String `tfsdk:"username"`
	Password types.String `tfsdk:"password"`
	Insecure types.Bool   `tfsdk:"insecure"`
}

type PexipProvider struct {
	Address string
	Mutex   *sync.Mutex
	client  InfinityClient

	// gcpMetadataClientFactory overrides the Google Compute Engine client used
	// by the GCP actions. It is only set in tests.
	gcpMetadataClientFactory gcpInstanceMetadataClientFactory
}

type InfinityClient interface {
	// PatchJSON performs a PATCH request with JSON body and unmarshals the JSON response
	PatchJSON(ctx context.Context, endpoint string, body interface{}, result interface{}) error
	Config() *config.Service
	Status() *status.Service
	History() *history.Service
	Command() *command.Service
}

func New() provider.Provider {
	return &PexipProvider{
		Mutex: &sync.Mutex{},
	}
}

func newTestProvider(client InfinityClient) provider.Provider {
	return &PexipProvider{
		Mutex:  &sync.Mutex{},
		client: client,
	}
}

func (p *PexipProvider) Metadata(ctx context.Context, req provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = providerTypeName
	resp.Version = version.Version().String()
}

func (p *PexipProvider) Schema(ctx context.Context, req provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The Pexip Terraform provider exposes data sources and resources to deploy Pexip Infinity.",
		Attributes: map[string]schema.Attribute{
			"address": schema.StringAttribute{
				Optional: true,
				Validators: []validator.String{
					validators.URL(true),
				},
				MarkdownDescription: "URL of the Infinity Manager API, e.g. https://infinity.example.com. Can also be set via the `INFINITY_ADDRESS` environment variable.",
			},
			"username": schema.StringAttribute{
				Optional: true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(4),
				},
				MarkdownDescription: "Pexip Infinity Manager username for authentication. Can also be set via the `INFINITY_USERNAME` environment variable.",
			},
			"password": schema.StringAttribute{
				Optional:  true,
				Sensitive: true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(4),
				},
				MarkdownDescription: "Pexip Infinity Manager password for authentication. Can also be set via the `INFINITY_PASSWORD` environment variable.",
			},
			"insecure": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Trust self-signed or otherwise invalid certificates. Defaults to `false`. Can also be set via the `INFINITY_INSECURE` environment variable.",
			},
		},
	}
}

func (p *PexipProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var data PexipProviderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// If any values are unknown (e.g. referencing resources not yet created),
	// return early so Terraform can defer provider configuration until apply.
	if data.Address.IsUnknown() || data.Username.IsUnknown() || data.Password.IsUnknown() || data.Insecure.IsUnknown() {
		return
	}

	address := data.Address.ValueString()
	addressFromEnv := false
	if data.Address.IsNull() {
		address = os.Getenv("INFINITY_ADDRESS")
		addressFromEnv = true
	}

	username := data.Username.ValueString()
	usernameFromEnv := false
	if data.Username.IsNull() {
		username = os.Getenv("INFINITY_USERNAME")
		usernameFromEnv = true
	}

	password := data.Password.ValueString()
	passwordFromEnv := false
	if data.Password.IsNull() {
		password = os.Getenv("INFINITY_PASSWORD")
		passwordFromEnv = true
	}

	insecure := data.Insecure.ValueBool()
	if data.Insecure.IsNull() {
		if val := os.Getenv("INFINITY_INSECURE"); val != "" {
			var err error
			insecure, err = strconv.ParseBool(val)
			if err != nil {
				resp.Diagnostics.AddAttributeError(path.Root("insecure"), "Invalid INFINITY_INSECURE value",
					fmt.Sprintf("Cannot parse INFINITY_INSECURE=%q as a boolean: %s", val, err))
				return
			}
		}
	}

	if address == "" {
		resp.Diagnostics.AddAttributeError(path.Root("address"), "Missing address",
			"Expected address to be set in provider config or via the INFINITY_ADDRESS environment variable.")
	}
	if username == "" {
		resp.Diagnostics.AddAttributeError(path.Root("username"), "Missing username",
			"Expected username to be set in provider config or via the INFINITY_USERNAME environment variable.")
	}
	if password == "" {
		resp.Diagnostics.AddAttributeError(path.Root("password"), "Missing password",
			"Expected password to be set in provider config or via the INFINITY_PASSWORD environment variable.")
	}
	if resp.Diagnostics.HasError() {
		return
	}

	// Validate env var-derived values using the same rules as the schema validators,
	// since schema validators only run for values set in provider config.
	if addressFromEnv {
		u, err := url.ParseRequestURI(address)
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("address"), "Invalid INFINITY_ADDRESS value",
				fmt.Sprintf("Cannot parse INFINITY_ADDRESS=%q as a URL: %s", address, err))
		} else if u.Scheme != "https" {
			resp.Diagnostics.AddAttributeError(path.Root("address"), "Invalid INFINITY_ADDRESS value",
				fmt.Sprintf("INFINITY_ADDRESS=%q must be an HTTPS URL, but scheme is %q", address, u.Scheme))
		}
	}
	if usernameFromEnv && len(username) < 4 {
		resp.Diagnostics.AddAttributeError(path.Root("username"), "Invalid INFINITY_USERNAME value",
			fmt.Sprintf("INFINITY_USERNAME must be at least 4 characters, got %d", len(username)))
	}
	if passwordFromEnv && len(password) < 4 {
		resp.Diagnostics.AddAttributeError(path.Root("password"), "Invalid INFINITY_PASSWORD value",
			fmt.Sprintf("INFINITY_PASSWORD must be at least 4 characters, got %d", len(password)))
	}
	if resp.Diagnostics.HasError() {
		return
	}

	if p.client == nil {
		var err error
		userAgent := fmt.Sprintf("terraform-provider-infinity/%s", version.Version().String())

		p.client, err = infinity.New(
			infinity.WithBaseURL(address),
			infinity.WithBasicAuth(username, password),
			infinity.WithUserAgent(userAgent),
			infinity.WithMaxRetries(2),
			infinity.WithTransport(&http.Transport{
				TLSClientConfig: &tls.Config{
					InsecureSkipVerify: insecure, // #nosec G402 -- This is intentionally configurable for testing environments
					MinVersion:         tls.VersionTLS12,
				},
				MaxIdleConns:        30,
				MaxIdleConnsPerHost: 5,
				IdleConnTimeout:     60 * time.Second,
			}),
		)
		if err != nil {
			resp.Diagnostics.AddError(
				"Failed to create Infinity SDK client",
				fmt.Sprintf("Could not create Infinity SDK client: %s", err),
			)
			return
		}
	}

	// Pass the configured provider to resources, data sources, and actions.
	resp.DataSourceData = p
	resp.ResourceData = p
	resp.ActionData = p
}

func (p *PexipProvider) Resources(ctx context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		func() resource.Resource { return &InfinitySSHPasswordHashResource{} },
		func() resource.Resource { return &InfinityWebPasswordHashResource{} },
		func() resource.Resource { return &InfinityDnsServerResource{} },
		func() resource.Resource { return &InfinityNtpServerResource{} },
		func() resource.Resource { return &InfinitySystemLocationResource{} },
		func() resource.Resource { return &InfinityTeamsProxyResource{} },
		func() resource.Resource { return &InfinityEventSinkResource{} },
		func() resource.Resource { return &InfinityPolicyServerResource{} },
		func() resource.Resource { return &InfinitySIPProxyResource{} },
		func() resource.Resource { return &InfinitySTUNServerResource{} },
		func() resource.Resource { return &InfinityTURNServerResource{} },
		func() resource.Resource { return &InfinityHTTPProxyResource{} },
		func() resource.Resource { return &InfinityMSSIPProxyResource{} },
		func() resource.Resource { return &InfinityRoleResource{} },
		func() resource.Resource { return &InfinityUserGroupResource{} },
		func() resource.Resource { return &InfinityEndUserResource{} },
		func() resource.Resource { return &InfinityLdapSyncSourceResource{} },
		func() resource.Resource { return &InfinityConferenceResource{} },
		func() resource.Resource { return &InfinityConferenceAliasResource{} },
		func() resource.Resource { return &InfinityDeviceResource{} },
		func() resource.Resource { return &InfinityIvrThemeResource{} },
		func() resource.Resource { return &InfinityGatewayRoutingRuleResource{} },
		func() resource.Resource { return &InfinityADFSAuthServerResource{} },
		func() resource.Resource { return &InfinityIdentityProviderResource{} },
		func() resource.Resource { return &InfinityAutomaticParticipantResource{} },
		func() resource.Resource { return &InfinityCACertificateResource{} },
		func() resource.Resource { return &InfinitySSHAuthorizedKeyResource{} },
		func() resource.Resource { return &InfinitySystemTuneableResource{} },
		func() resource.Resource { return &InfinityWorkerVMResource{} },
		func() resource.Resource { return &InfinityTLSCertificateResource{} },
		func() resource.Resource { return &InfinityLicenceResource{} },
		func() resource.Resource { return &InfinityStaticRouteResource{} },
		func() resource.Resource { return &InfinityRegistrationResource{} },
		func() resource.Resource { return &InfinityGlobalConfigurationResource{} },
		func() resource.Resource { return &InfinityGMSAccessTokenResource{} },
		func() resource.Resource { return &InfinityGMSGatewayTokenResource{} },
		func() resource.Resource { return &InfinityMediaLibraryEntryResource{} },
		func() resource.Resource { return &InfinityAuthenticationResource{} },
		func() resource.Resource { return &InfinityUserGroupEntityMappingResource{} },
		func() resource.Resource { return &InfinityLogLevelResource{} },
		func() resource.Resource { return &InfinityMediaLibraryPlaylistResource{} },
		func() resource.Resource { return &InfinityMediaLibraryPlaylistEntryResource{} },
		func() resource.Resource { return &InfinityManagementVMResource{} },
		func() resource.Resource { return &InfinityMsExchangeConnectorResource{} },
		func() resource.Resource { return &InfinitySnmpNetworkManagementSystemResource{} },
		func() resource.Resource { return &InfinitySMTPServerResource{} },
		func() resource.Resource { return &InfinitySoftwareBundleResource{} },
		func() resource.Resource { return &InfinitySoftwareBundleRevisionResource{} },
		func() resource.Resource { return &InfinityIdentityProviderGroupResource{} },
		func() resource.Resource { return &InfinityIdentityProviderAttributeResource{} },
		func() resource.Resource { return &InfinitySIPCredentialResource{} },
		func() resource.Resource { return &InfinityH323GatekeeperResource{} },
		func() resource.Resource { return &InfinityLdapRoleResource{} },
		func() resource.Resource { return &InfinitySyslogServerResource{} },
		func() resource.Resource { return &InfinityRoleMappingResource{} },
		func() resource.Resource { return &InfinityOAuth2ClientResource{} },
		func() resource.Resource { return &InfinityDiagnosticGraphResource{} },
		func() resource.Resource { return &InfinityAzureTenantResource{} },
		func() resource.Resource { return &InfinityWebappBrandingResource{} },
		func() resource.Resource { return &InfinityBreakInAllowListAddressResource{} },
		func() resource.Resource { return &InfinityMjxEndpointResource{} },
		func() resource.Resource { return &InfinityMjxEndpointGroupResource{} },
		func() resource.Resource { return &InfinityLdapSyncFieldResource{} },
		func() resource.Resource { return &InfinityMediaProcessingServerResource{} },
		func() resource.Resource { return &InfinityScheduledScalingResource{} },
		func() resource.Resource { return &InfinityWebappAliasResource{} },
		func() resource.Resource { return &InfinityMjxIntegrationResource{} },
		func() resource.Resource { return &InfinityMjxGraphDeploymentResource{} },
		func() resource.Resource { return &InfinityMjxGoogleDeploymentResource{} },
		func() resource.Resource { return &InfinityMjxExchangeDeploymentResource{} },
		func() resource.Resource { return &InfinityMjxExchangeAutodiscoverURLResource{} },
		func() resource.Resource { return &InfinityExternalWebappHostResource{} },
		func() resource.Resource { return &InfinityMjxMeetingProcessingRuleResource{} },
		func() resource.Resource { return &InfinityAutobackupResource{} },
	}
}

func (p *PexipProvider) DataSources(ctx context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		func() datasource.DataSource {
			return &InfinityManagerConfigDataSource{}
		},
		func() datasource.DataSource {
			return &InfinityPermissionDataSource{}
		},
		func() datasource.DataSource {
			return &InfinitySoftwareBundleRevisionDataSource{}
		},
	}
}

func (p *PexipProvider) Actions(ctx context.Context) []func() action.Action {
	return []func() action.Action{
		func() action.Action { return &InfinityDeleteDefaultMgrTLSCertificateAction{} },
		func() action.Action { return &InfinityGCPRemoveInstanceMetadataAction{} },
	}
}
