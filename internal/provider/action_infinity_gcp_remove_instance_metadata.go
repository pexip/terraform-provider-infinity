/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/googleapis/gax-go/v2/apierror"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"google.golang.org/api/option"
)

// gcpMetadataUpdateAttempts is how many times the metadata update is tried
// when another change to the instance metadata wins the race (HTTP 412).
const gcpMetadataUpdateAttempts = 3

// pexipBootstrapMetadataKeys are the metadata keys that hold a node's
// bootstrap configuration. An instance only ever has one of them: the
// Management Node uses management_node_config and a Conferencing Node uses
// conferencing_node_config.
var pexipBootstrapMetadataKeys = []string{"management_node_config", "conferencing_node_config"}

var (
	_ action.Action              = (*InfinityGCPRemoveInstanceMetadataAction)(nil)
	_ action.ActionWithConfigure = (*InfinityGCPRemoveInstanceMetadataAction)(nil)
)

// gcpInstanceMetadataClient is the subset of the Compute Engine API used by
// the action, so tests can replace it.
type gcpInstanceMetadataClient interface {
	GetMetadata(ctx context.Context, project, zone, instance string) (*computepb.Metadata, error)
	SetMetadata(ctx context.Context, project, zone, instance string, metadata *computepb.Metadata) error
	Close() error
}

type gcpInstanceMetadataClientFactory func(ctx context.Context, credentials string) (gcpInstanceMetadataClient, error)

// InfinityGCPRemoveInstanceMetadataAction removes metadata keys from a Google
// Compute Engine instance. It is used to delete the management_node_config key,
// which contains the Management Node's bootstrap secrets, once the node has
// booted.
type InfinityGCPRemoveInstanceMetadataAction struct {
	// newClient creates the Compute Engine client. Tests override it.
	newClient gcpInstanceMetadataClientFactory
}

type InfinityGCPRemoveInstanceMetadataActionModel struct {
	Project  types.String `tfsdk:"project"`
	Zone     types.String `tfsdk:"zone"`
	Instance types.String `tfsdk:"instance"`
	Keys     types.List   `tfsdk:"keys"`
}

func (a *InfinityGCPRemoveInstanceMetadataAction) Metadata(ctx context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_gcp_remove_instance_metadata"
}

func (a *InfinityGCPRemoveInstanceMetadataAction) Configure(ctx context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	// The action talks to Google Cloud, not the Infinity Manager, so it
	// doesn't need the provider's Infinity client.
	a.newClient = newGCPInstanceMetadataClient
	if p, ok := req.ProviderData.(*PexipProvider); ok && p.gcpMetadataClientFactory != nil {
		a.newClient = p.gcpMetadataClientFactory
	}
}

func (a *InfinityGCPRemoveInstanceMetadataAction) Schema(ctx context.Context, req action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Removes metadata keys from a Google Compute Engine instance. " +
			"Use it to delete a node's bootstrap configuration once the node has booted: `management_node_config` on a Management Node or `conferencing_node_config` on a Conferencing Node. " +
			"If `keys` isn't set, the action removes whichever of those two keys is on the instance, so the same configuration works for both node types. " +
			"Keys that aren't present are ignored, so the action is safe to run more than once. " +
			"Authenticates to Google Cloud with the `GOOGLE_CREDENTIALS` environment variable (a path to a JSON key file, or the JSON itself) if set, otherwise Application Default Credentials. The identity needs the `compute.instances.get` and `compute.instances.setMetadata` permissions on the instance.",
		Attributes: map[string]schema.Attribute{
			"project": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The ID of the Google Cloud project that contains the instance.",
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"zone": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The zone of the instance, for example `europe-west1-b`.",
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"instance": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The name of the instance.",
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"keys": schema.ListAttribute{
				ElementType:         types.StringType,
				Optional:            true,
				MarkdownDescription: "The metadata keys to remove. If not set, defaults to the Pexip bootstrap keys, `management_node_config` and `conferencing_node_config`; whichever is present is removed.",
				Validators: []validator.List{
					listvalidator.SizeAtLeast(1),
					listvalidator.UniqueValues(),
					listvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
		},
	}
}

func (a *InfinityGCPRemoveInstanceMetadataAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var data InfinityGCPRemoveInstanceMetadataActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var keys []string
	if data.Keys.IsNull() {
		keys = append(keys, pexipBootstrapMetadataKeys...)
	} else {
		resp.Diagnostics.Append(data.Keys.ElementsAs(ctx, &keys, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	project := data.Project.ValueString()
	zone := data.Zone.ValueString()
	instance := data.Instance.ValueString()

	credentials := os.Getenv("GOOGLE_CREDENTIALS")

	newClient := a.newClient
	if newClient == nil {
		newClient = newGCPInstanceMetadataClient
	}
	client, err := newClient(ctx, credentials)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Creating Google Compute Engine Client",
			fmt.Sprintf("Could not create a Google Compute Engine client: %s", err),
		)
		return
	}
	defer func() {
		if cerr := client.Close(); cerr != nil {
			tflog.Warn(ctx, "Failed to close Google Compute Engine client", map[string]interface{}{"error": cerr.Error()})
		}
	}()

	removed, err := removeGCPInstanceMetadataKeys(ctx, client, project, zone, instance, keys)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Removing Instance Metadata",
			fmt.Sprintf("Could not remove metadata keys %v from instance %q (project %q, zone %q): %s", keys, instance, project, zone, err),
		)
		return
	}

	msg := fmt.Sprintf("No metadata keys to remove from instance %q", instance)
	if len(removed) > 0 {
		msg = fmt.Sprintf("Removed metadata keys %v from instance %q", removed, instance)
	}
	tflog.Info(ctx, msg)
	resp.SendProgress(action.InvokeProgressEvent{Message: msg})
}

// removeGCPInstanceMetadataKeys removes keys from the instance metadata and
// returns the keys that were actually present. It uses the metadata
// fingerprint for optimistic locking and retries if the metadata changed
// between reading and writing it.
func removeGCPInstanceMetadataKeys(ctx context.Context, client gcpInstanceMetadataClient, project, zone, instance string, keys []string) ([]string, error) {
	remove := make(map[string]bool, len(keys))
	for _, k := range keys {
		remove[k] = true
	}

	var err error
	for attempt := 1; attempt <= gcpMetadataUpdateAttempts; attempt++ {
		var metadata *computepb.Metadata
		metadata, err = client.GetMetadata(ctx, project, zone, instance)
		if err != nil {
			return nil, fmt.Errorf("reading instance metadata: %w", err)
		}

		var removed []string
		kept := make([]*computepb.Items, 0, len(metadata.GetItems()))
		for _, item := range metadata.GetItems() {
			if remove[item.GetKey()] {
				removed = append(removed, item.GetKey())
				continue
			}
			kept = append(kept, item)
		}

		if len(removed) == 0 {
			return nil, nil
		}

		err = client.SetMetadata(ctx, project, zone, instance, &computepb.Metadata{
			Fingerprint: metadata.Fingerprint,
			Items:       kept,
		})
		if err == nil {
			return removed, nil
		}
		if !isGCPPreconditionFailed(err) {
			return nil, fmt.Errorf("updating instance metadata: %w", err)
		}
		tflog.Debug(ctx, "Instance metadata changed while it was being updated; retrying", map[string]interface{}{"attempt": attempt})
	}
	return nil, fmt.Errorf("updating instance metadata: metadata kept changing after %d attempts: %w", gcpMetadataUpdateAttempts, err)
}

func isGCPPreconditionFailed(err error) bool {
	var apiErr *apierror.APIError
	return errors.As(err, &apiErr) && apiErr.HTTPCode() == http.StatusPreconditionFailed
}

// computeInstanceMetadataClient implements gcpInstanceMetadataClient with the
// Compute Engine REST API.
type computeInstanceMetadataClient struct {
	instances *compute.InstancesClient
}

func newGCPInstanceMetadataClient(ctx context.Context, credentials string) (gcpInstanceMetadataClient, error) {
	var opts []option.ClientOption
	if credentials != "" {
		credsJSON, err := loadGCPCredentialsJSON(credentials)
		if err != nil {
			return nil, err
		}
		credType, err := gcpCredentialsType(credsJSON)
		if err != nil {
			return nil, err
		}
		opts = append(opts, option.WithAuthCredentialsJSON(credType, credsJSON))
	}

	instances, err := compute.NewInstancesRESTClient(ctx, opts...)
	if err != nil {
		return nil, err
	}
	return &computeInstanceMetadataClient{instances: instances}, nil
}

func (c *computeInstanceMetadataClient) GetMetadata(ctx context.Context, project, zone, instance string) (*computepb.Metadata, error) {
	inst, err := c.instances.Get(ctx, &computepb.GetInstanceRequest{
		Project:  project,
		Zone:     zone,
		Instance: instance,
	})
	if err != nil {
		return nil, err
	}
	return inst.GetMetadata(), nil
}

func (c *computeInstanceMetadataClient) SetMetadata(ctx context.Context, project, zone, instance string, metadata *computepb.Metadata) error {
	op, err := c.instances.SetMetadata(ctx, &computepb.SetMetadataInstanceRequest{
		Project:          project,
		Zone:             zone,
		Instance:         instance,
		MetadataResource: metadata,
	})
	if err != nil {
		return err
	}
	return op.Wait(ctx)
}

func (c *computeInstanceMetadataClient) Close() error {
	return c.instances.Close()
}

// loadGCPCredentialsJSON accepts either JSON credentials or a path to a file
// containing them, matching the google provider's GOOGLE_CREDENTIALS handling.
func loadGCPCredentialsJSON(credentials string) ([]byte, error) {
	trimmed := strings.TrimSpace(credentials)
	if strings.HasPrefix(trimmed, "{") {
		return []byte(trimmed), nil
	}
	b, err := os.ReadFile(trimmed) // #nosec G304 G703 -- the path is supplied by the user running Terraform
	if err != nil {
		return nil, fmt.Errorf("credentials are not JSON and could not be read as a file: %w", err)
	}
	return b, nil
}

// gcpCredentialsType returns the credential type declared in the JSON, and
// only allows the standard Google credential types.
func gcpCredentialsType(credsJSON []byte) (option.CredentialsType, error) {
	var f struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(credsJSON, &f); err != nil {
		return "", fmt.Errorf("credentials are not valid JSON: %w", err)
	}
	switch option.CredentialsType(f.Type) {
	case option.ServiceAccount, option.AuthorizedUser, option.ImpersonatedServiceAccount, option.ExternalAccount:
		return option.CredentialsType(f.Type), nil
	default:
		return "", fmt.Errorf("unsupported credentials type %q; expected one of %q, %q, %q or %q",
			f.Type, option.ServiceAccount, option.AuthorizedUser, option.ImpersonatedServiceAccount, option.ExternalAccount)
	}
}
