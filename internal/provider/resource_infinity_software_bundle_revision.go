/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int32planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/pexip/go-infinity-sdk/v42/config"
)

const softwareBundleRevisionURIPrefix = "/api/admin/configuration/v1/software_bundle_revision/"

var (
	// softwareBundleUploadTimeout bounds a single bundle upload request. Bundles are
	// tens of megabytes, which can exceed the client's default request timeout.
	softwareBundleUploadTimeout = 30 * time.Minute
	// softwareBundleUploadMu serializes uploads. The uploaded revision is identified by the
	// revision IDs that appear after the upload, so two concurrent uploads (for example, two
	// revision resources applied in parallel) could otherwise each pick up the other's revision.
	softwareBundleUploadMu sync.Mutex
	// softwareBundleRevisionPollInterval and softwareBundleRevisionPollTimeout control how
	// long Create waits for Infinity to register the uploaded bundle as a new revision.
	softwareBundleRevisionPollInterval = 5 * time.Second
	softwareBundleRevisionPollTimeout  = 10 * time.Minute
)

var (
	_ resource.ResourceWithImportState = (*InfinitySoftwareBundleRevisionResource)(nil)
	_ resource.ResourceWithMoveState   = (*InfinitySoftwareBundleRevisionResource)(nil)
)

type InfinitySoftwareBundleRevisionResource struct {
	InfinityClient InfinityClient
}

type InfinitySoftwareBundleRevisionResourceModel struct {
	ID         types.String `tfsdk:"id"`
	ResourceID types.Int32  `tfsdk:"resource_id"`
	Package    types.String `tfsdk:"package"`
	BundleType types.String `tfsdk:"bundle_type"`
	Core       types.Bool   `tfsdk:"core"`
	Revision   types.String `tfsdk:"revision"`
	Version    types.String `tfsdk:"version"`
}

func (r *InfinitySoftwareBundleRevisionResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_software_bundle_revision"
}

func (r *InfinitySoftwareBundleRevisionResource) MoveState(ctx context.Context) []resource.StateMover {
	return legacyTypeNameStateMovers(ctx, r)
}

func (r *InfinitySoftwareBundleRevisionResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *InfinitySoftwareBundleRevisionResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Resource URI for the software bundle revision.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"resource_id": schema.Int32Attribute{
				Computed:            true,
				MarkdownDescription: "The resource integer identifier for the software bundle revision.",
				PlanModifiers: []planmodifier.Int32{
					int32planmodifier.UseStateForUnknown(),
				},
			},
			"package": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Path to the software bundle file to upload (e.g., `package = \"path/to/pexip-infinity-webapp3-installer.bundle\"`). Changing this value uploads the bundle again and creates a new revision.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"bundle_type": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The software bundle type, read from the uploaded bundle (for example `webapp3`).",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"core": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "Whether this revision is the core revision shipped with Infinity.",
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.UseStateForUnknown(),
				},
			},
			"revision": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The software bundle revision, read from the uploaded bundle.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"version": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The software bundle version, read from the uploaded bundle.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
		MarkdownDescription: "Uploads a software bundle to Infinity, creating a software bundle revision. Use `infinity_software_bundle` to select the revision.",
	}
}

// softwareBundleRevisionPageSize is the number of revisions requested per page.
const softwareBundleRevisionPageSize = 100

// listSoftwareBundleRevisions returns all software bundle revisions currently known to Infinity,
// following pagination until the last page.
func listSoftwareBundleRevisions(ctx context.Context, client InfinityClient) ([]config.SoftwareBundleRevision, error) {
	var revisions []config.SoftwareBundleRevision
	opts := &config.ListOptions{}
	opts.Limit = softwareBundleRevisionPageSize

	for {
		list, err := client.Config().ListSoftwareBundleRevisions(ctx, opts)
		if err != nil {
			return nil, err
		}
		revisions = append(revisions, list.Objects...)
		if list.Meta.Next == "" || len(list.Objects) == 0 {
			return revisions, nil
		}
		opts.Offset += len(list.Objects)
	}
}

func (r *InfinitySoftwareBundleRevisionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	plan := &InfinitySoftwareBundleRevisionResourceModel{}

	resp.Diagnostics.Append(req.Plan.Get(ctx, plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	packagePath := plan.Package.ValueString()
	packageFile, err := os.Open(packagePath) // #nosec G304 -- File path provided by user in Terraform configuration
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Opening Software Bundle File",
			fmt.Sprintf("Could not open software bundle file at path '%s': %s", packagePath, err),
		)
		return
	}
	defer func() { _ = packageFile.Close() }()

	// The upload endpoint returns 202 Accepted with no body or Location header, so the new
	// revision is identified by comparing the revision IDs before and after the upload. Hold
	// the upload lock from the snapshot until the revision has been read.
	softwareBundleUploadMu.Lock()
	defer softwareBundleUploadMu.Unlock()

	existing, err := listSoftwareBundleRevisions(ctx, r.InfinityClient)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Listing Infinity software bundle revisions",
			fmt.Sprintf("Could not list software bundle revisions before upload: %s", err),
		)
		return
	}
	existingIDs := make(map[int]struct{}, len(existing))
	for _, rev := range existing {
		existingIDs[rev.ID] = struct{}{}
	}

	tflog.Info(ctx, fmt.Sprintf("Uploading software bundle %s", packagePath))
	err = r.InfinityClient.Command().UploadSoftwareBundle(ctx, filepath.Base(packagePath), packageFile, softwareBundleUploadTimeout)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Uploading Infinity software bundle",
			fmt.Sprintf("Could not upload software bundle '%s': %s", packagePath, err),
		)
		return
	}

	resourceID, err := r.waitForNewRevision(ctx, existingIDs)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Finding Uploaded Infinity software bundle revision",
			fmt.Sprintf("Software bundle '%s' was uploaded, but its revision could not be found: %s", packagePath, err),
		)
		return
	}

	model, err := r.read(ctx, resourceID)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Reading Created Infinity software bundle revision",
			fmt.Sprintf("Could not read created Infinity software bundle revision with ID %d: %s", resourceID, err),
		)
		return
	}
	// Package is a local path and is not returned by the API
	model.Package = plan.Package
	tflog.Trace(ctx, fmt.Sprintf("created Infinity software bundle revision with ID: %s, revision: %s", model.ID, model.Revision))

	resp.Diagnostics.Append(resp.State.Set(ctx, model)...)
}

// waitForNewRevision polls the revision list until a revision ID that was not present before
// the upload appears. If more than one appears, it fails rather than guess which one is ours.
func (r *InfinitySoftwareBundleRevisionResource) waitForNewRevision(ctx context.Context, existingIDs map[int]struct{}) (int, error) {
	deadline := time.Now().Add(softwareBundleRevisionPollTimeout)
	for {
		revisions, err := listSoftwareBundleRevisions(ctx, r.InfinityClient)
		if err != nil {
			return 0, err
		}

		var newRevisions []config.SoftwareBundleRevision
		for _, rev := range revisions {
			if _, ok := existingIDs[rev.ID]; !ok {
				newRevisions = append(newRevisions, rev)
			}
		}
		switch len(newRevisions) {
		case 0:
		case 1:
			return newRevisions[0].ID, nil
		default:
			sort.Slice(newRevisions, func(i, j int) bool { return newRevisions[i].ID < newRevisions[j].ID })
			found := make([]string, 0, len(newRevisions))
			for _, rev := range newRevisions {
				found = append(found, fmt.Sprintf("%s (bundle_type %s, revision %s)", rev.ResourceURI, rev.BundleType, rev.Revision))
			}
			return 0, fmt.Errorf("%d new software bundle revisions appeared during the upload, so the uploaded one cannot be identified; another upload may have run at the same time:\n%s", len(newRevisions), strings.Join(found, "\n"))
		}

		if time.Now().After(deadline) {
			return 0, fmt.Errorf("no new software bundle revision appeared within %s", softwareBundleRevisionPollTimeout)
		}

		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(softwareBundleRevisionPollInterval):
		}
	}
}

func (r *InfinitySoftwareBundleRevisionResource) read(ctx context.Context, resourceID int) (*InfinitySoftwareBundleRevisionResourceModel, error) {
	var data InfinitySoftwareBundleRevisionResourceModel

	srv, err := r.InfinityClient.Config().GetSoftwareBundleRevision(ctx, resourceID)
	if err != nil {
		return nil, err
	}

	if srv.ResourceURI == "" {
		return nil, fmt.Errorf("software bundle revision with ID %d not found", resourceID)
	}

	data.ID = types.StringValue(srv.ResourceURI)
	data.ResourceID = types.Int32Value(int32(resourceID)) // #nosec G115 -- API values are expected to be within int32 range
	data.BundleType = types.StringValue(srv.BundleType)
	data.Core = types.BoolValue(srv.Core)
	data.Revision = types.StringValue(srv.Revision)
	data.Version = types.StringValue(srv.Version)

	return &data, nil
}

func (r *InfinitySoftwareBundleRevisionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	state := &InfinitySoftwareBundleRevisionResourceModel{}

	resp.Diagnostics.Append(req.State.Get(ctx, state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	currentPackage := state.Package

	resourceID := int(state.ResourceID.ValueInt32())
	state, err := r.read(ctx, resourceID)
	if err != nil {
		// Uploading the same bundle again replaces the revision with a new ID, so a missing
		// revision means it has been replaced or removed outside Terraform. Report it as
		// deleted so the drift is visible and the bundle is uploaded again.
		if isNotFoundError(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Error Reading Infinity software bundle revision",
			fmt.Sprintf("Could not read Infinity software bundle revision: %s", err),
		)
		return
	}

	state.Package = currentPackage

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *InfinitySoftwareBundleRevisionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	// Every configurable attribute requires replacement, so there is nothing to update in Infinity.
	plan := &InfinitySoftwareBundleRevisionResourceModel{}

	resp.Diagnostics.Append(req.Plan.Get(ctx, plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *InfinitySoftwareBundleRevisionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	state := &InfinitySoftwareBundleRevisionResourceModel{}

	resp.Diagnostics.Append(req.State.Get(ctx, state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Info(ctx, fmt.Sprintf("Removing Infinity software bundle revision %s from state; the Infinity API does not support deleting revisions", state.ID.ValueString()))
	resp.Diagnostics.AddWarning(
		"Software bundle revision not deleted",
		fmt.Sprintf("Infinity does not support deleting software bundle revisions. Revision %s (%s) was removed from Terraform state but remains in Infinity.", state.Revision.ValueString(), state.ID.ValueString()),
	)
}

func (r *InfinitySoftwareBundleRevisionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resourceID, err := strconv.Atoi(req.ID)
	if err != nil {
		resp.Diagnostics.AddError(
			"Invalid Import ID",
			fmt.Sprintf("Import ID must be a valid integer for the resource ID. Got: %s", req.ID),
		)
		return
	}

	tflog.Trace(ctx, fmt.Sprintf("Importing Infinity software bundle revision with resource ID: %d", resourceID))

	model, err := r.read(ctx, resourceID)
	if err != nil {
		if isNotFoundError(err) {
			resp.Diagnostics.AddError(
				"Infinity Software Bundle Revision Not Found",
				fmt.Sprintf("Infinity software bundle revision with resource ID %d not found.", resourceID),
			)
			return
		}
		resp.Diagnostics.AddError(
			"Error Importing Infinity Software Bundle Revision",
			fmt.Sprintf("Could not import Infinity software bundle revision with resource ID %d: %s", resourceID, err),
		)
		return
	}

	// The bundle file path cannot be retrieved from the API
	model.Package = types.StringNull()

	resp.Diagnostics.Append(resp.State.Set(ctx, model)...)
}

// softwareBundleRevisionIDFromURI extracts the integer ID from a software bundle revision resource URI.
func softwareBundleRevisionIDFromURI(uri string) (int, error) {
	idStr := strings.TrimSuffix(strings.TrimPrefix(uri, softwareBundleRevisionURIPrefix), "/")
	if !strings.HasPrefix(uri, softwareBundleRevisionURIPrefix) || idStr == "" || strings.Contains(idStr, "/") {
		return 0, fmt.Errorf("'%s' is not a software bundle revision resource URI (expected %s<id>/)", uri, softwareBundleRevisionURIPrefix)
	}
	id, err := strconv.Atoi(idStr)
	if err != nil {
		return 0, fmt.Errorf("'%s' is not a software bundle revision resource URI: %w", uri, err)
	}
	return id, nil
}
