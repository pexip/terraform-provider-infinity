/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/pexip/go-infinity-sdk/v42/config"
)

var _ datasource.DataSourceWithConfigValidators = (*InfinitySoftwareBundleRevisionDataSource)(nil)

type InfinitySoftwareBundleRevisionDataSource struct {
	InfinityClient InfinityClient
}

type InfinitySoftwareBundleRevisionDataSourceModel struct {
	ID         types.String `tfsdk:"id"`
	ResourceID types.Int32  `tfsdk:"resource_id"`
	BundleType types.String `tfsdk:"bundle_type"`
	Core       types.Bool   `tfsdk:"core"`
	Revision   types.String `tfsdk:"revision"`
	Version    types.String `tfsdk:"version"`
}

func (d *InfinitySoftwareBundleRevisionDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_software_bundle_revision"
}

func (d *InfinitySoftwareBundleRevisionDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	p, ok := req.ProviderData.(*PexipProvider)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected DataSource Configure Type",
			fmt.Sprintf("Expected *PexipProvider, got: %T. Please report this issue to the provider developers", req.ProviderData),
		)
		return
	}
	d.InfinityClient = p.client
}

func (d *InfinitySoftwareBundleRevisionDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Resource URI for the software bundle revision. Use this as `selected_revision` in `infinity_software_bundle`.",
			},
			"resource_id": schema.Int32Attribute{
				Computed:            true,
				MarkdownDescription: "The resource integer identifier for the software bundle revision.",
			},
			"bundle_type": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Filter by software bundle type (for example `webapp3`).",
			},
			"core": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Filter by whether the revision is the core revision shipped with Infinity.",
			},
			"revision": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Filter by software bundle revision (for example `43-16.0`).",
			},
			"version": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Filter by software bundle version (for example `16.0.0.86149.3.0`).",
			},
		},
		MarkdownDescription: "Looks up a single software bundle revision in Infinity. All configured filters must match, and exactly one revision must match them.",
	}
}

func (d *InfinitySoftwareBundleRevisionDataSource) ConfigValidators(ctx context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.AtLeastOneOf(
			path.MatchRoot("bundle_type"),
			path.MatchRoot("core"),
			path.MatchRoot("revision"),
			path.MatchRoot("version"),
		),
	}
}

// matches reports whether the revision matches every filter set in the model.
func (m *InfinitySoftwareBundleRevisionDataSourceModel) matches(rev config.SoftwareBundleRevision) bool {
	if !m.BundleType.IsNull() && m.BundleType.ValueString() != rev.BundleType {
		return false
	}
	if !m.Core.IsNull() && m.Core.ValueBool() != rev.Core {
		return false
	}
	if !m.Revision.IsNull() && m.Revision.ValueString() != rev.Revision {
		return false
	}
	if !m.Version.IsNull() && m.Version.ValueString() != rev.Version {
		return false
	}
	return true
}

func (d *InfinitySoftwareBundleRevisionDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state InfinitySoftwareBundleRevisionDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	revisions, err := listSoftwareBundleRevisions(ctx, d.InfinityClient)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Listing Infinity software bundle revisions",
			fmt.Sprintf("Could not list software bundle revisions: %s", err),
		)
		return
	}

	var matched []config.SoftwareBundleRevision
	for _, rev := range revisions {
		if state.matches(rev) {
			matched = append(matched, rev)
		}
	}

	switch len(matched) {
	case 0:
		resp.Diagnostics.AddError(
			"Software Bundle Revision Not Found",
			"No software bundle revision matches the configured filters.",
		)
		return
	case 1:
	default:
		sort.Slice(matched, func(i, j int) bool { return matched[i].ID < matched[j].ID })
		found := make([]string, 0, len(matched))
		for _, rev := range matched {
			found = append(found, fmt.Sprintf("%s (bundle_type %s, revision %s, core %t)", rev.ResourceURI, rev.BundleType, rev.Revision, rev.Core))
		}
		resp.Diagnostics.AddError(
			"Multiple Software Bundle Revisions Found",
			fmt.Sprintf("%d software bundle revisions match the configured filters; add filters so that exactly one matches:\n%s", len(matched), strings.Join(found, "\n")),
		)
		return
	}

	rev := matched[0]
	state.ID = types.StringValue(rev.ResourceURI)
	state.ResourceID = types.Int32Value(int32(rev.ID)) // #nosec G115 -- API values are expected to be within int32 range
	state.BundleType = types.StringValue(rev.BundleType)
	state.Core = types.BoolValue(rev.Core)
	state.Revision = types.StringValue(rev.Revision)
	state.Version = types.StringValue(rev.Version)

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
