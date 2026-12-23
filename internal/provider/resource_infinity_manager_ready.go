/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int32validator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int32default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/pexip/terraform-provider-infinity/internal/provider/validators"
)

const (
	managerReadyDefaultTimeout              = "15m"
	managerReadyDefaultPollInterval         = "10s"
	managerReadyDefaultConsecutiveSuccesses = 2
)

var (
	_ resource.Resource              = (*InfinityManagerReadyResource)(nil)
	_ resource.ResourceWithConfigure = (*InfinityManagerReadyResource)(nil)
)

// InfinityManagerReadyResource is a utility resource that blocks during create
// until the Infinity Manager API is reachable and accepts the provider's
// credentials. It does not manage any object on the Manager.
type InfinityManagerReadyResource struct {
	InfinityClient InfinityClient
}

type InfinityManagerReadyResourceModel struct {
	ID                   types.String `tfsdk:"id"`
	Triggers             types.Map    `tfsdk:"triggers"`
	Timeout              types.String `tfsdk:"timeout"`
	PollInterval         types.String `tfsdk:"poll_interval"`
	ConsecutiveSuccesses types.Int32  `tfsdk:"consecutive_successes"`
	Version              types.String `tfsdk:"version"`
}

func (r *InfinityManagerReadyResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_manager_ready"
}

func (r *InfinityManagerReadyResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *InfinityManagerReadyResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Waits until the Infinity Manager API is reachable and accepts the provider's credentials. " +
			"Use it after deploying a Management Node, and add it to `depends_on` on the `infinity_*` resources that configure that node. " +
			"The wait only runs when the resource is created. Change `triggers` (for example, to the compute instance ID) to make Terraform replace the resource and wait again. " +
			"Readiness is checked by polling the authenticated `status/v1/management_vm/` API endpoint with the provider's `address`, `username`, `password` and `insecure` settings.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The time the Manager was confirmed ready, in RFC 3339 format.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"triggers": schema.MapAttribute{
				ElementType:         types.StringType,
				Optional:            true,
				MarkdownDescription: "Arbitrary map of values. Changing any value replaces the resource, so Terraform waits for the Manager again. Typically set to the ID of the Management Node's compute instance.",
				PlanModifiers: []planmodifier.Map{
					mapplanmodifier.RequiresReplace(),
				},
			},
			"timeout": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(managerReadyDefaultTimeout),
				MarkdownDescription: "Maximum time to wait for the Manager to become ready, as a Go duration string (for example `30m`). Defaults to `" + managerReadyDefaultTimeout + "`.",
				Validators: []validator.String{
					validators.PositiveDuration(),
				},
			},
			"poll_interval": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(managerReadyDefaultPollInterval),
				MarkdownDescription: "Time to wait between readiness checks, as a Go duration string (for example `5s`). Defaults to `" + managerReadyDefaultPollInterval + "`.",
				Validators: []validator.String{
					validators.PositiveDuration(),
				},
			},
			"consecutive_successes": schema.Int32Attribute{
				Optional:            true,
				Computed:            true,
				Default:             int32default.StaticInt32(managerReadyDefaultConsecutiveSuccesses),
				MarkdownDescription: fmt.Sprintf("Number of successful checks in a row needed before the Manager counts as ready. Waiting for more than one gives the services time to settle after first answering. Minimum `1`. Defaults to `%d`.", managerReadyDefaultConsecutiveSuccesses),
				Validators: []validator.Int32{
					int32validator.AtLeast(1),
				},
			},
			"version": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The software version the primary Management Node reported when it was confirmed ready.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *InfinityManagerReadyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	plan := &InfinityManagerReadyResourceModel{}
	resp.Diagnostics.Append(req.Plan.Get(ctx, plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if r.InfinityClient == nil {
		resp.Diagnostics.AddError(
			"Provider Not Configured",
			"The Infinity provider has not been configured, so the Manager cannot be checked. Make sure the provider's address, username and password are set.",
		)
		return
	}

	timeout, diags := parseDurationAttr(plan.Timeout, path.Root("timeout"))
	resp.Diagnostics.Append(diags...)
	pollInterval, diags := parseDurationAttr(plan.PollInterval, path.Root("poll_interval"))
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	required := int(plan.ConsecutiveSuccesses.ValueInt32())

	version, err := r.waitForManager(ctx, timeout, pollInterval, required)
	if err != nil {
		resp.Diagnostics.AddError(
			"Infinity Manager Not Ready",
			fmt.Sprintf("The Infinity Manager did not become ready within %s: %s", timeout, err),
		)
		return
	}

	plan.ID = types.StringValue(time.Now().UTC().Format(time.RFC3339))
	plan.Version = types.StringValue(version)

	tflog.Info(ctx, "Infinity Manager is ready", map[string]interface{}{"version": version})
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// waitForManager polls the Manager until `required` consecutive checks succeed
// or the timeout expires. It returns the version reported by the primary
// Management Node.
func (r *InfinityManagerReadyResource) waitForManager(ctx context.Context, timeout, pollInterval time.Duration, required int) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var (
		lastErr   error
		successes int
		attempt   int
		version   string
	)

	for {
		attempt++
		v, err := r.checkManager(ctx)
		switch {
		case err == nil:
			successes++
			version = v
			tflog.Debug(ctx, "Infinity Manager readiness check succeeded", map[string]interface{}{
				"attempt": attempt, "successes": successes, "required": required,
			})
			if successes >= required {
				return version, nil
			}
		case ctx.Err() != nil:
			// The deadline expired during the request; report the last real error.
		default:
			successes = 0
			lastErr = err
			tflog.Debug(ctx, "Infinity Manager not ready yet", map[string]interface{}{
				"attempt": attempt, "error": err.Error(),
			})
		}

		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			if lastErr == nil {
				lastErr = errors.New("no successful response received")
			}
			return "", fmt.Errorf("gave up after %d attempts; last error: %w", attempt, lastErr)
		case <-timer.C:
		}
	}
}

// checkManager makes one authenticated request to the Manager and returns the
// version of the primary Management Node, if reported.
func (r *InfinityManagerReadyResource) checkManager(ctx context.Context) (string, error) {
	vms, err := r.InfinityClient.Status().ListManagementVMs(ctx, nil)
	if err != nil {
		return "", err
	}
	for _, vm := range vms.Objects {
		if vm.Primary {
			return vm.Version, nil
		}
	}
	if len(vms.Objects) > 0 {
		return vms.Objects[0].Version, nil
	}
	return "", nil
}

func (r *InfinityManagerReadyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	// Nothing to refresh: this resource only records that the Manager was
	// ready when it was created. Keeping state as-is means a later plan never
	// blocks or fails because the Manager is briefly unavailable.
	state := &InfinityManagerReadyResourceModel{}
	resp.Diagnostics.Append(req.State.Get(ctx, state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *InfinityManagerReadyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	// Only timeout, poll_interval and consecutive_successes can change in
	// place; they apply to the next wait, so just store the new values.
	plan := &InfinityManagerReadyResourceModel{}
	state := &InfinityManagerReadyResourceModel{}
	resp.Diagnostics.Append(req.Plan.Get(ctx, plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID
	plan.Version = state.Version
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *InfinityManagerReadyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	// Nothing to delete on the Manager; Terraform removes the resource from state.
}

func parseDurationAttr(v types.String, p path.Path) (time.Duration, diag.Diagnostics) {
	var diags diag.Diagnostics
	d, err := time.ParseDuration(v.ValueString())
	if err != nil {
		diags.AddAttributeError(p, "Invalid Duration", fmt.Sprintf("Cannot parse %q as a duration: %s", v.ValueString(), err))
	}
	return d, diags
}
