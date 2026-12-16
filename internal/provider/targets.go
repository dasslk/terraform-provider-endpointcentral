package provider

import (
	"context"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/dasslk/terraform-provider-endpointcentral/internal/client"
)

// Group targets: computers in a workgroup, narrowed to custom groups. This is
// how the console stores targets of APD tasks and configurations, e.g.
// WORKGROUP → include "All Mac machines", exclude "test-lab".
//
// Linux script configurations have a second form: custom groups as the main
// target, with no workgroup and no filters. The console applies the filters
// to dynamic groups only, so a static group has to be targeted this way.

// groupTargetAttrTypes is the target of APD tasks and macOS scripts.
var groupTargetAttrTypes = map[string]attr.Type{
	"workgroup_id":      types.StringType,
	"workgroup_name":    types.StringType,
	"include_group_ids": types.SetType{ElemType: types.StringType},
	"exclude_group_ids": types.SetType{ElemType: types.StringType},
}

// linuxTargetAttrTypes is the target of Linux scripts: either form.
var linuxTargetAttrTypes = map[string]attr.Type{
	"workgroup_id":      types.StringType,
	"workgroup_name":    types.StringType,
	"include_group_ids": types.SetType{ElemType: types.StringType},
	"exclude_group_ids": types.SetType{ElemType: types.StringType},
	"custom_group_ids":  types.SetType{ElemType: types.StringType},
}

// groupTargetModel is a target of either attribute set. CustomGroups stays
// null where the schema has no custom_group_ids.
type groupTargetModel struct {
	WorkgroupID   types.String
	WorkgroupName types.String
	Include       types.Set
	Exclude       types.Set
	CustomGroups  types.Set
}

// groupTargetFromObject reads a target of either attribute set. A null or
// unknown object gives a model of nulls.
func groupTargetFromObject(obj types.Object) groupTargetModel {
	attrs := obj.Attributes()
	str := func(name string) types.String {
		if v, ok := attrs[name].(types.String); ok {
			return v
		}
		return types.StringNull()
	}
	set := func(name string) types.Set {
		if v, ok := attrs[name].(types.Set); ok {
			return v
		}
		return types.SetNull(types.StringType)
	}
	return groupTargetModel{
		WorkgroupID: str("workgroup_id"), WorkgroupName: str("workgroup_name"),
		Include: set("include_group_ids"), Exclude: set("exclude_group_ids"),
		CustomGroups: set("custom_group_ids"),
	}
}

func groupTargetSchema(description string, modifiers ...planmodifier.Object) schema.SingleNestedAttribute {
	groupIDs := func(desc string) schema.SetAttribute {
		return schema.SetAttribute{
			ElementType: types.StringType, Optional: true, MarkdownDescription: desc,
			Validators: []validator.Set{setvalidator.ValueStringsAre(numericIDValidator)},
		}
	}
	return schema.SingleNestedAttribute{
		Required:            true,
		MarkdownDescription: description,
		PlanModifiers:       modifiers,
		Attributes: map[string]schema.Attribute{
			"workgroup_id": schema.StringAttribute{
				Required: true, MarkdownDescription: "Workgroup ID (visible on an imported task or configuration).",
				Validators: []validator.String{numericIDValidator},
			},
			"workgroup_name": schema.StringAttribute{
				Required: true, MarkdownDescription: "Workgroup name, e.g. `WORKGROUP`. The API requires the name with the ID.",
			},
			"include_group_ids": groupIDs("Custom group IDs whose computers are targeted."),
			"exclude_group_ids": groupIDs("Custom group IDs whose computers are left out, e.g. macOS VMs."),
		},
	}
}

// linuxScriptTargetSchema is the target of a Linux script: custom groups as
// the main target, or a workgroup narrowed to custom groups. Exactly one of
// the two forms is set.
func linuxScriptTargetSchema() schema.SingleNestedAttribute {
	sibling := func(name string) path.Expression { return path.MatchRelative().AtParent().AtName(name) }
	t := groupTargetSchema("Linux computers: either the custom groups in `custom_group_ids`, or the workgroup form " +
		"(`workgroup_id`, `workgroup_name` and `include_group_ids`, optionally `exclude_group_ids`). Set exactly one " +
		"of the two forms. " +
		"Endpoint Central applies the include and exclude filters of the workgroup form to dynamic custom groups only. " +
		"A static custom group used as a filter matches no computer and leaves the configuration without a target: " +
		"target static groups with `custom_group_ids`.")
	t.Attributes["custom_group_ids"] = schema.SetAttribute{
		Optional: true, ElementType: types.StringType,
		MarkdownDescription: "Custom group IDs targeted directly, static or dynamic. At least one. " +
			"Conflicts with the workgroup form.",
		Validators: []validator.Set{
			setvalidator.SizeAtLeast(1), setvalidator.ValueStringsAre(numericIDValidator),
			setvalidator.ExactlyOneOf(sibling("workgroup_id")),
			setvalidator.ConflictsWith(sibling("workgroup_name"), sibling("include_group_ids"), sibling("exclude_group_ids")),
		},
	}
	t.Attributes["workgroup_id"] = schema.StringAttribute{
		Optional: true, MarkdownDescription: "Workgroup ID (visible on an imported configuration). Workgroup form.",
		Validators: []validator.String{numericIDValidator,
			stringvalidator.AlsoRequires(sibling("workgroup_name"), sibling("include_group_ids"))},
	}
	t.Attributes["workgroup_name"] = schema.StringAttribute{
		Optional: true, MarkdownDescription: "Workgroup name, e.g. `WORKGROUP`. The API requires the name with the ID. Workgroup form.",
		Validators: []validator.String{stringvalidator.AlsoRequires(sibling("workgroup_id"))},
	}
	t.Attributes["include_group_ids"] = schema.SetAttribute{
		Optional: true, ElementType: types.StringType,
		MarkdownDescription: "Dynamic custom group IDs whose computers are targeted within the workgroup. At least one. Workgroup form.",
		Validators: []validator.Set{setvalidator.SizeAtLeast(1), setvalidator.ValueStringsAre(numericIDValidator),
			setvalidator.AlsoRequires(sibling("workgroup_id"))},
	}
	t.Attributes["exclude_group_ids"] = schema.SetAttribute{
		Optional: true, ElementType: types.StringType,
		MarkdownDescription: "Dynamic custom group IDs to exclude. Workgroup form.",
		Validators: []validator.Set{setvalidator.ValueStringsAre(numericIDValidator),
			setvalidator.AlsoRequires(sibling("workgroup_id"))},
	}
	return t
}

// buildGroupTarget turns the target into the console's targetData. The API
// requires each target's name with its ID, so the group names are looked up.
func buildGroupTarget(ctx context.Context, c *client.Client, obj types.Object) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	if obj.IsNull() || obj.IsUnknown() {
		diags.AddAttributeError(path.Root("target"), "Invalid target", "The target is not known.")
		return nil, diags
	}
	t := groupTargetFromObject(obj)
	groups, err := c.ListCustomGroups(ctx, true)
	if err != nil {
		diags.AddError("Error listing custom groups for target labels", err.Error())
		return nil, diags
	}
	// selected gives the groups of a set with their names, sorted by ID.
	selected := func(s types.Set) ([]any, error) {
		var ids []string
		diags.Append(s.ElementsAs(ctx, &ids, false)...)
		slices.Sort(ids)
		vals := []any{}
		for _, id := range ids {
			i := slices.IndexFunc(groups, func(g client.CustomGroupSummary) bool { return g.GroupID.String() == id })
			if i < 0 {
				return nil, fmt.Errorf("custom group %s not found", id)
			}
			vals = append(vals, map[string]any{"idValue": id, "label": groups[i].GroupName})
		}
		return vals, nil
	}
	invalid := func(err error) (map[string]any, diag.Diagnostics) {
		diags.AddAttributeError(path.Root("target"), "Invalid target", err.Error())
		return nil, diags
	}

	// Custom groups as the main target, as the console writes them.
	if len(t.CustomGroups.Elements()) > 0 {
		if !t.WorkgroupID.IsNull() || !t.WorkgroupName.IsNull() || len(t.Include.Elements())+len(t.Exclude.Elements()) > 0 {
			return invalid(fmt.Errorf("custom_group_ids cannot be combined with a workgroup or group filters"))
		}
		vals, err := selected(t.CustomGroups)
		if err != nil {
			return invalid(err)
		}
		return map[string]any{"allTargets": []any{map[string]any{
			"mainTarget":           map[string]any{"targetType": client.TargetCodeCustomGroup, "selectedValues": vals},
			"computerRefineTarget": map[string]any{},
		}}}, diags
	}

	refineTarget := map[string]any{}
	for _, part := range []struct {
		key string
		set types.Set
	}{{"includeTargets", t.Include}, {"excludeTargets", t.Exclude}} {
		vals, err := selected(part.set)
		if err != nil {
			return invalid(err)
		}
		if len(vals) > 0 {
			refineTarget[part.key] = []any{map[string]any{"targetType": client.TargetCodeCustomGroupRefine, "selectedValues": vals}}
		}
	}
	entry := map[string]any{"mainTarget": map[string]any{"targetType": client.TargetCodeWorkgroup,
		"selectedValues": []any{map[string]any{"idValue": t.WorkgroupID.ValueString(), "label": t.WorkgroupName.ValueString()}}}}
	if len(refineTarget) > 0 {
		entry["computerRefineTarget"] = refineTarget
	}
	return map[string]any{"allTargets": []any{entry}}, diags
}

// readGroupTarget reads the console's targetData into a target with the
// attributes of prior. It returns false for targets of another shape (left as
// they are in the state): custom groups as the main target are read only
// where prior has custom_group_ids. Empty group lists stay unset when they
// were unset before.
func readGroupTarget(ctx context.Context, targetData any, prior types.Object, diags *diag.Diagnostics) (types.Object, bool) {
	attrTypes := prior.AttributeTypes(ctx)
	if len(attrTypes) == 0 {
		attrTypes = groupTargetAttrTypes
	}
	_, hasCustomGroups := attrTypes["custom_group_ids"]
	td, _ := targetData.(map[string]any)
	all, _ := td["allTargets"].([]any)
	if len(all) != 1 {
		return prior, false
	}
	e, _ := all[0].(map[string]any)
	main, _ := e["mainTarget"].(map[string]any)
	vals, _ := main["selectedValues"].([]any)
	ids := func(key string) []string {
		rt, _ := e["computerRefineTarget"].(map[string]any)
		list, _ := rt[key].([]any)
		out := []string{}
		for _, sel := range list {
			s, _ := sel.(map[string]any)
			sv, _ := s["selectedValues"].([]any)
			for _, v := range sv {
				vm, _ := v.(map[string]any)
				out = append(out, fmt.Sprint(vm["idValue"]))
			}
		}
		return out
	}
	include, exclude := ids("includeTargets"), ids("excludeTargets")
	values := map[string]attr.Value{
		"workgroup_id":      types.StringNull(),
		"workgroup_name":    types.StringNull(),
		"include_group_ids": types.SetNull(types.StringType),
		"exclude_group_ids": types.SetNull(types.StringType),
	}
	if hasCustomGroups {
		values["custom_group_ids"] = types.SetNull(types.StringType)
	}

	switch fmt.Sprint(main["targetType"]) {
	case client.TargetCodeCustomGroup:
		// Filters on a custom group target are not a form the provider writes.
		if !hasCustomGroups || len(vals) == 0 || len(include)+len(exclude) > 0 {
			return prior, false
		}
		groups := []string{}
		for _, v := range vals {
			vm, _ := v.(map[string]any)
			groups = append(groups, fmt.Sprint(vm["idValue"]))
		}
		values["custom_group_ids"] = strSet(ctx, groups, diags)
	case client.TargetCodeWorkgroup:
		if len(vals) != 1 {
			return prior, false
		}
		wg, _ := vals[0].(map[string]any)
		was := groupTargetFromObject(prior)
		groupSet := func(ids []string, before types.Set) types.Set {
			if len(ids) == 0 && before.IsNull() {
				return types.SetNull(types.StringType)
			}
			return strSet(ctx, ids, diags)
		}
		values["workgroup_id"] = types.StringValue(fmt.Sprint(wg["idValue"]))
		values["workgroup_name"] = types.StringValue(fmt.Sprint(wg["label"]))
		values["include_group_ids"] = groupSet(include, was.Include)
		values["exclude_group_ids"] = groupSet(exclude, was.Exclude)
	default:
		return prior, false
	}
	obj, d := types.ObjectValue(attrTypes, values)
	diags.Append(d...)
	return obj, !d.HasError()
}
