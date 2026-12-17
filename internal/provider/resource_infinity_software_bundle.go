/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"context"
	"fmt"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int32planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/pexip/go-infinity-sdk/v42/config"
)

var (
	_ resource.ResourceWithImportState = (*InfinitySoftwareBundleResource)(nil)
	_ resource.ResourceWithMoveState   = (*InfinitySoftwareBundleResource)(nil)
)

type InfinitySoftwareBundleResource struct {
	InfinityClient InfinityClient
}

type InfinitySoftwareBundleResourceModel struct {
	ID               types.String `tfsdk:"id"`
	ResourceID       types.Int32  `tfsdk:"resource_id"`
	BundleType       types.String `tfsdk:"bundle_type"`
	SelectedRevision types.String `tfsdk:"selected_revision"`
}

func (r *InfinitySoftwareBundleResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_software_bundle"
}

func (r *InfinitySoftwareBundleResource) MoveState(ctx context.Context) []resource.StateMover {
	return legacyTypeNameStateMovers(ctx, r)
}

func (r *InfinitySoftwareBundleResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	p, ok := req.ProviderData.(*PexipProvider)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *PexipProvider, got: %T. Please report this issue to the provider developers", req.ProviderData),
		)
		return
	}

	r.InfinityClient = p.client
}

func (r *InfinitySoftwareBundleResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Resource URI for the software bundle.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"resource_id": schema.Int32Attribute{
				Computed:            true,
				MarkdownDescription: "The resource integer identifier for the software bundle.",
				PlanModifiers: []planmodifier.Int32{
					int32planmodifier.UseStateForUnknown(),
				},
			},
			"bundle_type": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The software bundle type to manage (for example `webapp3`). Infinity has exactly one software bundle per type; it must already exist.",
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(
						func(ctx context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
							// Only replace when the new value is known. An unknown value (for example,
							// from a revision resource being recreated) is resolved in Update.
							resp.RequiresReplace = !req.PlanValue.IsUnknown()
						},
						"Replace the resource when bundle_type changes to a known value.",
						"Replace the resource when `bundle_type` changes to a known value.",
					),
				},
			},
			"selected_revision": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Resource URI of the software bundle revision to use, for example `infinity_software_bundle_revision.example.id`. The revision must have the same `bundle_type`.",
			},
		},
		MarkdownDescription: "Selects the active revision of an Infinity software bundle. Software bundles cannot be created or deleted: this resource manages the existing bundle for `bundle_type`, and destroying it restores the core revision shipped with Infinity.",
	}
}

// findBundleByType returns the software bundle for the given bundle type.
func (r *InfinitySoftwareBundleResource) findBundleByType(ctx context.Context, bundleType string) (*config.SoftwareBundle, error) {
	opts := &config.ListOptions{}
	opts.Limit = 1000

	list, err := r.InfinityClient.Config().ListSoftwareBundles(ctx, opts)
	if err != nil {
		return nil, err
	}

	for i := range list.Objects {
		if list.Objects[i].BundleType == bundleType {
			return &list.Objects[i], nil
		}
	}
	return nil, fmt.Errorf("no software bundle with bundle_type '%s' exists", bundleType)
}

// validateRevision checks that the revision exists and belongs to the bundle type. Infinity
// accepts a revision of a different bundle type without error, so the provider checks it.
func (r *InfinitySoftwareBundleResource) validateRevision(ctx context.Context, bundleType, revisionURI string) error {
	revisionID, err := softwareBundleRevisionIDFromURI(revisionURI)
	if err != nil {
		return err
	}

	revision, err := r.InfinityClient.Config().GetSoftwareBundleRevision(ctx, revisionID)
	if err != nil {
		return fmt.Errorf("could not read software bundle revision %s: %w", revisionURI, err)
	}

	if revision.BundleType != bundleType {
		return fmt.Errorf("software bundle revision %s has bundle_type '%s', but the software bundle has bundle_type '%s'", revisionURI, revision.BundleType, bundleType)
	}
	return nil
}

// selectRevision validates and applies the selected revision to the bundle, then reads it back.
func (r *InfinitySoftwareBundleResource) selectRevision(ctx context.Context, resourceID int, bundleType, revisionURI string) (*InfinitySoftwareBundleResourceModel, error) {
	if err := r.validateRevision(ctx, bundleType, revisionURI); err != nil {
		return nil, err
	}

	updateRequest := &config.SoftwareBundleUpdateRequest{
		SelectedRevision: revisionURI,
	}
	if err := r.InfinityClient.Config().UpdateSoftwareBundle(ctx, resourceID, updateRequest); err != nil {
		return nil, err
	}

	return r.read(ctx, resourceID)
}

func (r *InfinitySoftwareBundleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	plan := &InfinitySoftwareBundleResourceModel{}

	resp.Diagnostics.Append(req.Plan.Get(ctx, plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Software bundles cannot be created; adopt the existing bundle for this type.
	bundle, err := r.findBundleByType(ctx, plan.BundleType.ValueString())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Finding Infinity software bundle",
			fmt.Sprintf("Could not find Infinity software bundle: %s", err),
		)
		return
	}

	model, err := r.selectRevision(ctx, bundle.ID, plan.BundleType.ValueString(), plan.SelectedRevision.ValueString())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Updating Infinity software bundle",
			fmt.Sprintf("Could not select revision for Infinity software bundle '%s': %s", plan.BundleType.ValueString(), err),
		)
		return
	}
	tflog.Trace(ctx, fmt.Sprintf("selected revision %s for Infinity software bundle %s", model.SelectedRevision, model.ID))

	resp.Diagnostics.Append(resp.State.Set(ctx, model)...)
}

func (r *InfinitySoftwareBundleResource) read(ctx context.Context, resourceID int) (*InfinitySoftwareBundleResourceModel, error) {
	var data InfinitySoftwareBundleResourceModel

	srv, err := r.InfinityClient.Config().GetSoftwareBundle(ctx, resourceID)
	if err != nil {
		return nil, err
	}

	if srv.ResourceURI == "" {
		return nil, fmt.Errorf("software bundle with ID %d not found", resourceID)
	}

	data.ID = types.StringValue(srv.ResourceURI)
	data.ResourceID = types.Int32Value(int32(resourceID)) // #nosec G115 -- API values are expected to be within int32 range
	data.BundleType = types.StringValue(srv.BundleType)
	if srv.SelectedRevision != nil {
		data.SelectedRevision = types.StringValue(srv.SelectedRevision.ResourceURI)
	} else {
		data.SelectedRevision = types.StringNull()
	}

	return &data, nil
}

func (r *InfinitySoftwareBundleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	state := &InfinitySoftwareBundleResourceModel{}

	resp.Diagnostics.Append(req.State.Get(ctx, state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resourceID := int(state.ResourceID.ValueInt32())
	state, err := r.read(ctx, resourceID)
	if err != nil {
		if isNotFoundError(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Error Reading Infinity software bundle",
			fmt.Sprintf("Could not read Infinity software bundle: %s", err),
		)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *InfinitySoftwareBundleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	plan := &InfinitySoftwareBundleResourceModel{}
	state := &InfinitySoftwareBundleResourceModel{}

	resp.Diagnostics.Append(req.Plan.Get(ctx, plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resourceID := int(state.ResourceID.ValueInt32())

	// bundle_type only forces replacement when it is known to change at plan time. When it
	// was unknown (for example, the revision resource is being recreated) and turns out to
	// differ, move to the bundle for the new type and restore the core revision on the old one.
	changedType := plan.BundleType.ValueString() != state.BundleType.ValueString()
	if changedType {
		bundle, err := r.findBundleByType(ctx, plan.BundleType.ValueString())
		if err != nil {
			resp.Diagnostics.AddError(
				"Error Finding Infinity software bundle",
				fmt.Sprintf("Could not find Infinity software bundle: %s", err),
			)
			return
		}
		resourceID = bundle.ID
	}

	model, err := r.selectRevision(ctx, resourceID, plan.BundleType.ValueString(), plan.SelectedRevision.ValueString())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Updating Infinity software bundle",
			fmt.Sprintf("Could not select revision for Infinity software bundle with ID %d: %s", resourceID, err),
		)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, model)...)

	if changedType {
		r.restoreCoreRevision(ctx, int(state.ResourceID.ValueInt32()), state.BundleType.ValueString(), &resp.Diagnostics)
	}
}

func (r *InfinitySoftwareBundleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	state := &InfinitySoftwareBundleResourceModel{}

	resp.Diagnostics.Append(req.State.Get(ctx, state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Software bundles cannot be deleted and selected_revision cannot be null, so restore
	// the core revision shipped with Infinity for this bundle type.
	r.restoreCoreRevision(ctx, int(state.ResourceID.ValueInt32()), state.BundleType.ValueString(), &resp.Diagnostics)
}

// restoreCoreRevision selects the core revision shipped with Infinity for the bundle.
func (r *InfinitySoftwareBundleResource) restoreCoreRevision(ctx context.Context, resourceID int, bundleType string, diags *diag.Diagnostics) {
	tflog.Info(ctx, fmt.Sprintf("Restoring core revision for Infinity software bundle %d (%s)", resourceID, bundleType))

	revisions, err := listSoftwareBundleRevisions(ctx, r.InfinityClient)
	if err != nil {
		diags.AddError(
			"Error Listing Infinity software bundle revisions",
			fmt.Sprintf("Could not list software bundle revisions to restore the core revision for '%s': %s", bundleType, err),
		)
		return
	}

	coreURI := ""
	for _, rev := range revisions {
		if rev.BundleType == bundleType && rev.Core {
			coreURI = rev.ResourceURI
			break
		}
	}
	if coreURI == "" {
		diags.AddWarning(
			"Core software bundle revision not found",
			fmt.Sprintf("No core revision exists for software bundle type '%s', so its selected revision was left unchanged.", bundleType),
		)
		return
	}

	updateRequest := &config.SoftwareBundleUpdateRequest{
		SelectedRevision: coreURI,
	}
	err = r.InfinityClient.Config().UpdateSoftwareBundle(ctx, resourceID, updateRequest)
	if err != nil && !isNotFoundError(err) && !isLookupError(err) {
		diags.AddError(
			"Error Restoring Infinity software bundle",
			fmt.Sprintf("Could not restore the core revision for Infinity software bundle with ID %d: %s", resourceID, err),
		)
	}
}

func (r *InfinitySoftwareBundleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resourceID, err := strconv.Atoi(req.ID)
	if err != nil {
		resp.Diagnostics.AddError(
			"Invalid Import ID",
			fmt.Sprintf("Import ID must be a valid integer for the resource ID. Got: %s", req.ID),
		)
		return
	}

	tflog.Trace(ctx, fmt.Sprintf("Importing Infinity software bundle with resource ID: %d", resourceID))

	model, err := r.read(ctx, resourceID)
	if err != nil {
		if isNotFoundError(err) {
			resp.Diagnostics.AddError(
				"Infinity Software Bundle Not Found",
				fmt.Sprintf("Infinity software bundle with resource ID %d not found.", resourceID),
			)
			return
		}
		resp.Diagnostics.AddError(
			"Error Importing Infinity Software Bundle",
			fmt.Sprintf("Could not import Infinity software bundle with resource ID %d: %s", resourceID, err),
		)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, model)...)
}
