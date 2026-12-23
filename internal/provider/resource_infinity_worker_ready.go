/*
 * SPDX-FileCopyrightText: 2025 Pexip AS
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int32validator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int32default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int32planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/pexip/go-infinity-sdk/v42/status"

	"github.com/pexip/terraform-provider-infinity/internal/provider/validators"
)

const (
	workerReadyDefaultTimeout              = "15m"
	workerReadyDefaultPollInterval         = "10s"
	workerReadyDefaultConsecutiveSuccesses = 1

	// workerSyncStatusSynced is the sync_status a Conferencing Node reports
	// once it has its configuration from the Manager.
	workerSyncStatusSynced = "SYNCED"

	// workerStatusPageSize is the page size used when listing worker VM status.
	workerStatusPageSize = 100
)

var (
	_ resource.Resource              = (*InfinityWorkerReadyResource)(nil)
	_ resource.ResourceWithConfigure = (*InfinityWorkerReadyResource)(nil)
)

// InfinityWorkerReadyResource is a utility resource that blocks during create
// until a Conferencing Node has synced its configuration with the Manager. It
// does not manage any object on the Manager.
type InfinityWorkerReadyResource struct {
	InfinityClient InfinityClient
}

type InfinityWorkerReadyResourceModel struct {
	ID                   types.String `tfsdk:"id"`
	WorkerVMID           types.Int32  `tfsdk:"worker_vm_id"`
	Triggers             types.Map    `tfsdk:"triggers"`
	Timeout              types.String `tfsdk:"timeout"`
	PollInterval         types.String `tfsdk:"poll_interval"`
	ConsecutiveSuccesses types.Int32  `tfsdk:"consecutive_successes"`
	Name                 types.String `tfsdk:"name"`
	Version              types.String `tfsdk:"version"`
}

// workerReadyStatus is what a successful readiness check reports.
type workerReadyStatus struct {
	Name    string
	Version string
}

func (r *InfinityWorkerReadyResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_worker_ready"
}

func (r *InfinityWorkerReadyResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *InfinityWorkerReadyResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Waits until a Conferencing Node has synced its configuration with the Manager. " +
			"Use it after deploying the node's VM, and add it to `depends_on` on anything that needs the node to be running. " +
			"The wait only runs when the resource is created. Changing `worker_vm_id` or `triggers` (for example, to the compute instance ID) makes Terraform replace the resource and wait again. " +
			"Readiness is checked by polling the Manager's `status/v1/worker_vm/` API endpoint with the provider's connection settings until the node reports a `sync_status` of `SYNCED`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The time the Conferencing Node was confirmed ready, in RFC 3339 format.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"worker_vm_id": schema.Int32Attribute{
				Required:            true,
				MarkdownDescription: "The resource ID of the Conferencing Node to wait for, usually `infinity_worker_vm.<name>.resource_id`. Changing it replaces the resource.",
				Validators: []validator.Int32{
					int32validator.AtLeast(1),
				},
				PlanModifiers: []planmodifier.Int32{
					int32planmodifier.RequiresReplace(),
				},
			},
			"triggers": schema.MapAttribute{
				ElementType:         types.StringType,
				Optional:            true,
				MarkdownDescription: "Arbitrary map of values. Changing any value replaces the resource, so Terraform waits for the Conferencing Node again. Typically set to the ID of the node's compute instance.",
				PlanModifiers: []planmodifier.Map{
					mapplanmodifier.RequiresReplace(),
				},
			},
			"timeout": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(workerReadyDefaultTimeout),
				MarkdownDescription: "Maximum time to wait for the Conferencing Node to sync, as a Go duration string (for example `30m`). Defaults to `" + workerReadyDefaultTimeout + "`.",
				Validators: []validator.String{
					validators.PositiveDuration(),
				},
			},
			"poll_interval": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(workerReadyDefaultPollInterval),
				MarkdownDescription: "Time to wait between readiness checks, as a Go duration string (for example `5s`). Defaults to `" + workerReadyDefaultPollInterval + "`.",
				Validators: []validator.String{
					validators.PositiveDuration(),
				},
			},
			"consecutive_successes": schema.Int32Attribute{
				Optional:            true,
				Computed:            true,
				Default:             int32default.StaticInt32(workerReadyDefaultConsecutiveSuccesses),
				MarkdownDescription: fmt.Sprintf("Number of checks in a row that must report `SYNCED` before the Conferencing Node counts as ready. Minimum `1`. Defaults to `%d`.", workerReadyDefaultConsecutiveSuccesses),
				Validators: []validator.Int32{
					int32validator.AtLeast(1),
				},
			},
			"name": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The name of the Conferencing Node, as reported by the Manager when it was confirmed ready.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"version": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The software version the Conferencing Node reported when it was confirmed ready.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *InfinityWorkerReadyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	plan := &InfinityWorkerReadyResourceModel{}
	resp.Diagnostics.Append(req.Plan.Get(ctx, plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if r.InfinityClient == nil {
		resp.Diagnostics.AddError(
			"Provider Not Configured",
			"The Infinity provider has not been configured, so the Conferencing Node cannot be checked. Make sure the provider's address, username and password are set.",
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
	workerVMID := int(plan.WorkerVMID.ValueInt32())
	required := int(plan.ConsecutiveSuccesses.ValueInt32())

	result, err := r.waitForWorker(ctx, workerVMID, timeout, pollInterval, required)
	if err != nil {
		resp.Diagnostics.AddError(
			"Conferencing Node Not Ready",
			fmt.Sprintf("Conferencing Node %d did not sync with the Manager within %s: %s", workerVMID, timeout, err),
		)
		return
	}

	plan.ID = types.StringValue(time.Now().UTC().Format(time.RFC3339))
	plan.Name = types.StringValue(result.Name)
	plan.Version = types.StringValue(result.Version)

	tflog.Info(ctx, "Conferencing Node is synced", map[string]interface{}{
		"worker_vm_id": workerVMID, "name": result.Name, "version": result.Version,
	})
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// waitForWorker polls the Manager until the Conferencing Node reports SYNCED
// `required` times in a row or the timeout expires.
func (r *InfinityWorkerReadyResource) waitForWorker(ctx context.Context, workerVMID int, timeout, pollInterval time.Duration, required int) (workerReadyStatus, error) {
	return pollUntilReady(ctx, "Conferencing Node", timeout, pollInterval, required, func(ctx context.Context) (workerReadyStatus, error) {
		return r.checkWorker(ctx, workerVMID)
	})
}

// checkWorker looks up the node's status on the Manager and returns an error
// unless it is SYNCED.
func (r *InfinityWorkerReadyResource) checkWorker(ctx context.Context, workerVMID int) (workerReadyStatus, error) {
	vm, err := r.findWorkerStatus(ctx, workerVMID)
	if err != nil {
		return workerReadyStatus{}, err
	}
	if vm == nil {
		return workerReadyStatus{}, fmt.Errorf("the Manager has no status for node %d yet", workerVMID)
	}
	if vm.SyncStatus != workerSyncStatusSynced {
		return workerReadyStatus{}, fmt.Errorf("node %d (%s) has sync status %q", workerVMID, vm.Name, vm.SyncStatus)
	}
	return workerReadyStatus{Name: vm.Name, Version: vm.Version}, nil
}

// findWorkerStatus returns the status entry whose configuration ID matches
// workerVMID, or nil if the Manager has no status for it yet. Status entries
// have their own IDs, so they are matched on configuration_id.
func (r *InfinityWorkerReadyResource) findWorkerStatus(ctx context.Context, workerVMID int) (*status.WorkerVM, error) {
	opts := &status.ListOptions{Limit: workerStatusPageSize}
	for {
		page, err := r.InfinityClient.Status().ListWorkerVMs(ctx, opts)
		if err != nil {
			return nil, err
		}
		for i := range page.Objects {
			if page.Objects[i].ConfigurationID == workerVMID {
				return &page.Objects[i], nil
			}
		}
		opts.Offset += len(page.Objects)
		if len(page.Objects) == 0 || page.Meta.Next == "" || opts.Offset >= page.Meta.TotalCount {
			return nil, nil
		}
	}
}

func (r *InfinityWorkerReadyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	// Nothing to refresh: this resource only records that the node was synced
	// when it was created. Keeping state as-is means a later plan never blocks
	// or fails because the node is briefly unavailable.
	state := &InfinityWorkerReadyResourceModel{}
	resp.Diagnostics.Append(req.State.Get(ctx, state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *InfinityWorkerReadyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	// Only timeout, poll_interval and consecutive_successes can change in
	// place; they apply to the next wait, so just store the new values.
	plan := &InfinityWorkerReadyResourceModel{}
	state := &InfinityWorkerReadyResourceModel{}
	resp.Diagnostics.Append(req.Plan.Get(ctx, plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID
	plan.Name = state.Name
	plan.Version = state.Version
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *InfinityWorkerReadyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	// Nothing to delete on the Manager; Terraform removes the resource from state.
}
