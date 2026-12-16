package provider

import (
	"context"
	"fmt"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/dasslk/terraform-provider-endpointcentral/internal/client"
)

var (
	_ resource.Resource                = &customScriptResource{}
	_ resource.ResourceWithConfigure   = &customScriptResource{}
	_ resource.ResourceWithImportState = &customScriptResource{}
)

func NewMacCustomScriptResource() resource.Resource {
	return &customScriptResource{platform: "mac", label: "Mac", configName: "CUSTOMSCRIPT_OSX"}
}

func NewLinuxCustomScriptResource() resource.Resource {
	return &customScriptResource{platform: "linux", label: "Linux", configName: "CUSTOMSCRIPT_LINUX"}
}

type customScriptResource struct {
	client                      *client.Client
	platform, label, configName string
}

type customScriptModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	ScriptID    types.String `tfsdk:"script_id"`
	Arguments   types.String `tfsdk:"arguments"`
	Frequency   types.String `tfsdk:"frequency"`
	ExitCodes   types.Set    `tfsdk:"success_exit_codes"`
	Retries     types.Int64  `tfsdk:"retries"`
	Logging     types.Bool   `tfsdk:"logging"`
	Immediate   types.Bool   `tfsdk:"deploy_immediately"`
	Target      types.Object `tfsdk:"target"`
	ScriptName  types.String `tfsdk:"script_name"`
	Status      types.String `tfsdk:"status"`
}

// Execution frequencies: the provider's names and the API's.
var scriptFrequencies = map[string]string{"once": "once", "every_startup": "everyStartup", "every_refresh": "everyRefresh"}

func (r *customScriptResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.platform + "_custom_script"
}

func (r *customScriptResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	target := groupTargetSchema("Computers in a workgroup, narrowed to custom groups, e.g. `WORKGROUP` → include " +
		"*All " + r.label + " machines*.")
	warning := ""
	runsOn := "of a workgroup, narrowed to custom groups"
	if r.platform == "linux" {
		target = linuxScriptTargetSchema()
		warning = "Experimental. The Linux console API is only partly verified. Test with an empty custom group first.\n\n"
		runsOn = "of custom groups, or of a workgroup narrowed to dynamic custom groups"
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: warning + "A " + r.label + " custom script configuration: runs a script from the Script Repository on the computers " +
			runsOn + ".\n\n" +
			"Changes are made in place with the console's modify call and reach computers at their next refresh. That call " +
			"needs the `DesktopCentralCloud.Common.CREATE` scope besides the Configurations scopes; without it, creating " +
			"works but changes fail with `INVALID_OAUTHSCOPE`.\n\n" +
			"The script comes from the Script Repository: manage it with the `endpointcentral_script` resource, or find one " +
			"added in the console with the `endpointcentral_script` data source.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true, MarkdownDescription: "Configuration (collection) ID.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Required: true, MarkdownDescription: "Configuration name.",
				Validators: []validator.String{stringvalidator.LengthBetween(1, 250)},
			},
			"description": schema.StringAttribute{
				Optional: true, MarkdownDescription: "Configuration description.",
			},
			"script_id": schema.StringAttribute{
				Required: true, MarkdownDescription: "ID of the script in the Script Repository, e.g. from `endpointcentral_script`.",
				Validators: []validator.String{numericIDValidator},
			},
			"arguments": schema.StringAttribute{
				Optional: true, Sensitive: true,
				MarkdownDescription: "Arguments passed to the script. Sensitive: kept out of plan output, but stored in the " +
					"state and readable by anyone who can open the configuration in Endpoint Central.",
			},
			"frequency": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString("once"),
				MarkdownDescription: "When the script runs: `once` (default), `every_startup` or `every_refresh`. `every_refresh` is verified on Linux.",
				Validators:          []validator.String{stringvalidator.OneOf("once", "every_startup", "every_refresh")},
			},
			"success_exit_codes": successExitCodesAttribute(),
			"retries": schema.Int64Attribute{
				Optional: true, Computed: true, Default: int64default.StaticInt64(2),
				MarkdownDescription: "Retries after a failure, at the next startup or refresh. `0` disables retrying. Default 2.",
				Validators:          []validator.Int64{int64validator.Between(0, 10)},
			},
			"logging": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Keep the script's output in Endpoint Central. Default `false`. On Linux the console does not return this " +
					"setting, so the planned value is kept.",
			},
			"deploy_immediately": schema.BoolAttribute{
				Optional: true,
				MarkdownDescription: "Send the console's `immediate` option with each create and change, instead of waiting " +
					"for the computers' next refresh. Not read back from Endpoint Central.",
			},
			"target":      target,
			"script_name": schema.StringAttribute{Computed: true, MarkdownDescription: "File name of the script."},
			"status":      schema.StringAttribute{Computed: true, MarkdownDescription: "Deployment status, e.g. `In Progress`."},
		},
	}
}

func (r *customScriptResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureResource(req, resp)
}

// body builds the console's create request and returns it with its script
// entry.
func (r *customScriptResource) body(ctx context.Context, m customScriptModel, script *client.Script) (map[string]any, map[string]any, diag.Diagnostics) {
	scriptName := script.Name
	scriptDesc := script.Description
	if scriptDesc == "" {
		scriptDesc = "--"
	}
	var diags diag.Diagnostics
	if r.platform == "linux" {
		t := groupTargetFromObject(m.Target)
		if len(t.CustomGroups.Elements()) == 0 && len(t.Include.Elements()) == 0 {
			diags.AddAttributeError(path.Root("target"), "Missing Linux target groups",
				"Specify at least one custom_group_ids entry, or a workgroup with at least one include_group_ids entry.")
			return nil, nil, diags
		}
	}
	exit := exitCodesString(ctx, m.ExitCodes, &diags)
	target, d := buildGroupTarget(ctx, r.client, m.Target)
	diags.Append(d...)
	if diags.HasError() {
		return nil, nil, diags
	}
	retries := m.Retries.ValueInt64()
	// The console keeps a retry count when retrying is off and switches it with
	// enableRetry; the Linux API rejects a count of 0.
	enableRetry := retries > 0
	if !enableRetry {
		retries = 2
	}
	detail := map[string]any{
		"executionType": "repository", "execFrequency": scriptFrequencies[m.Frequency.ValueString()],
		"enableLogging": m.Logging.ValueBool(), "updateStatus": false, "dependencyFiles": []any{},
		"arguments": m.Arguments.ValueString(), "command": "", "scriptId": m.ScriptID.ValueString(),
		"exitCodes": exit, "execCount": "1", "execExpTime": "",
		"credentialDetails": map[string]any{"credentialID": "-1", "credentialName": "", "credentialUUID": "--"},
		"name":              scriptName, "scriptDescription": scriptDesc, "isMaskScriptArgs": true, "isDynamicArgsPresent": false,
	}
	return map[string]any{
		"platform": r.platform, "configType": "computer", "collectionType": 1,
		"label": m.Name.ValueString(), "description": m.Description.ValueString(),
		"noOfRetries": retries, "enableRetry": enableRetry, "logonStartupMinRetry": 1, "refreshMinRetry": 1,
		"enableNotification": false, "email": "", "notificationDuration": 6, "notificationEnabledDays": 3,
		"enableMobileNotificationForUserIDs": []any{},
		"applyAlways":                        false, "applyAtStartupLogon": false, "applyAtRefresh": false,
		"configDetails": []any{map[string]any{"configName": r.configName, "details": []any{detail}}},
		"targetData":    target,
	}, detail, diags
}

func (r *customScriptResource) findScript(ctx context.Context, id string) (*client.Script, error) {
	scripts, err := r.client.ListScripts(ctx, r.platform)
	if err != nil {
		return nil, fmt.Errorf("listing the Script Repository: %w", err)
	}
	for i := range scripts {
		if scripts[i].ID.String() == id {
			return &scripts[i], nil
		}
	}
	return nil, fmt.Errorf("script %s is not in the Script Repository (%s)", id, r.label)
}

// refresh reads the configuration into the model.
func (r *customScriptResource) refresh(ctx context.Context, m *customScriptModel) diag.Diagnostics {
	var diags diag.Diagnostics
	cfg, err := r.client.GetConfiguration(ctx, m.ID.ValueString())
	if err != nil {
		diags.AddError("Error reading "+r.label+" custom script configuration", err.Error())
		return diags
	}
	str := func(v map[string]any, k string) string {
		switch x := v[k].(type) {
		case string:
			return x
		case nil:
			return ""
		default:
			return fmt.Sprint(x)
		}
	}
	var detail map[string]any
	if cds, _ := cfg["configDetails"].([]any); len(cds) == 1 {
		cd, _ := cds[0].(map[string]any)
		if str(cd, "configName") == r.configName {
			if ds, _ := cd["details"].([]any); len(ds) == 1 {
				detail, _ = ds[0].(map[string]any)
			}
		}
	}
	if detail == nil || str(cfg, "platform") != r.platform {
		diags.AddError("Not a "+r.label+" custom script configuration",
			fmt.Sprintf("Configuration %s is not a "+r.label+" custom script configuration with one script.", m.ID.ValueString()))
		return diags
	}

	m.Name = types.StringValue(str(cfg, "label"))
	if d := cleanDescription(str(cfg, "description")); d != "" || !m.Description.IsNull() {
		m.Description = types.StringValue(d)
	}
	m.ScriptID = types.StringValue(str(detail, "scriptId"))
	m.ScriptName = types.StringValue(str(detail, "name"))
	if a := str(detail, "arguments"); a != "" || !m.Arguments.IsNull() {
		m.Arguments = types.StringValue(a)
	}
	freq := str(detail, "execFrequency")
	for name, api := range scriptFrequencies {
		if api == freq {
			freq = name
		}
	}
	m.Frequency = types.StringValue(freq)
	m.ExitCodes = exitCodesSet(str(detail, "exitCodes"))
	// The Linux console accepts enableLogging but reads it back as false.
	if r.platform != "linux" || m.Logging.IsNull() || m.Logging.IsUnknown() {
		m.Logging = types.BoolValue(detail["enableLogging"] == true)
	}
	retries, _ := strconv.ParseInt(str(cfg, "noOfRetries"), 10, 64)
	if cfg["enableRetry"] == false {
		retries = 0
	}
	m.Retries = types.Int64Value(retries)
	m.Status = types.StringValue(str(cfg, "status"))
	if t, ok := readGroupTarget(ctx, cfg["targetData"], m.Target, &diags); ok {
		m.Target = t
	} else if r.platform == "linux" {
		diags.AddError("Unexpected Linux target", "Cannot read the target of the configuration: it is neither custom groups nor one workgroup with group filters.")
	}
	return diags
}

func (r *customScriptResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan customScriptModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	script, err := r.findScript(ctx, plan.ScriptID.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("script_id"), "Script not found", err.Error())
		return
	}
	body, _, diags := r.body(ctx, plan, script)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, err := r.client.CreateCustomScript(ctx, r.platform, body, plan.Immediate.ValueBool())
	if err != nil {
		resp.Diagnostics.AddError("Error creating "+r.label+" custom script configuration", err.Error())
		return
	}
	plan.ID = types.StringValue(id)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), plan.ID)...)
	resp.Diagnostics.Append(r.refresh(ctx, &plan)...)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	}
}

func (r *customScriptResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state customScriptModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := r.client.GetConfiguration(ctx, state.ID.ValueString()); client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(r.refresh(ctx, &state)...)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
	}
}

// Update changes the configuration in place with the console's modify call.
func (r *customScriptResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state customScriptModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID
	id := state.ID.ValueString()
	current, err := r.client.GetConfiguration(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Error reading "+r.label+" custom script configuration", err.Error())
		return
	}
	script, err := r.findScript(ctx, plan.ScriptID.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("script_id"), "Script not found", err.Error())
		return
	}
	body, detail, diags := r.body(ctx, plan, script)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The modify call identifies the configuration and its script entry.
	body["collectionId"] = id
	body["configType"] = "Computer"
	body["schedulerSettings"] = map[string]any{"enableInstallAfter": false, "enableExpiry": false}
	if cds, _ := current["configDetails"].([]any); len(cds) == 1 && current["platform"] == r.platform {
		cd, _ := cds[0].(map[string]any)
		if ds, _ := cd["details"].([]any); len(ds) == 1 && cd["configName"] == r.configName {
			d, _ := ds[0].(map[string]any)
			if v, ok := d["detailId"]; ok && v != nil && fmt.Sprint(v) != "" {
				detail["detailId"] = fmt.Sprint(v)
			}
		}
	}
	if detail["detailId"] == nil {
		resp.Diagnostics.AddError("Unexpected configuration", "Expected one "+r.label+" script with a detail ID.")
		return
	}
	detail["useCredential"] = 1
	if err := r.client.UpdateConfiguration(ctx, id, body, plan.Immediate.ValueBool()); err != nil {
		resp.Diagnostics.AddError("Error changing "+r.label+" custom script configuration", err.Error())
		return
	}
	resp.Diagnostics.Append(r.refresh(ctx, &plan)...)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	}
}

func (r *customScriptResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state customScriptModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteConfiguration(ctx, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Error deleting "+r.label+" custom script configuration", err.Error())
	}
}

// ImportState takes the configuration (collection) ID.
func (r *customScriptResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !numericID.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid import ID", "Import takes the configuration (collection) ID, e.g. 52501000000401322.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}
