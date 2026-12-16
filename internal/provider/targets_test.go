package provider

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/dasslk/terraform-provider-endpointcentral/internal/client"
)

// customGroupTargetData is the targetData a tenant returned for a Linux
// configuration (GET /dcapi/configuration/<id>) after its target was changed
// in the console to a static custom group.
const customGroupTargetData = `{
  "isTechMapWithCG": false,
  "isTargetEditable": true,
  "allTargets": [{
    "mainTarget": {
      "selectedValues": [{"isTargetRemoved": "false", "idValue": "52501000000519013", "label": "linux-pilot"}],
      "targetType": "3"
    },
    "computerRefineTarget": {}
  }],
  "isSimpleTarget": false,
  "isTechMapWithRO": false,
  "isUserConfigBasedOnROorWG": "false"
}`

// workgroupTargetData is a workgroup narrowed to custom groups, as a read
// returns it.
const workgroupTargetData = `{
  "isTargetEditable": true,
  "allTargets": [{
    "mainTarget": {
      "selectedValues": [{"isTargetRemoved": "false", "idValue": "10000000000326019", "label": "WORKGROUP"}],
      "targetType": "4"
    },
    "computerRefineTarget": {
      "includeTargets": [{"targetType": "15", "selectedValues": [
        {"idValue": "52501000000519013", "label": "linux-pilot"},
        {"idValue": "52501000000519021", "label": "linux-servers"}]}],
      "excludeTargets": [{"targetType": "15", "selectedValues": [
        {"idValue": "52501000000519035", "label": "linux-lab"}]}]
    }
  }],
  "isSimpleTarget": false
}`

const (
	pilotGroupID   = "52501000000519013"
	serversGroupID = "52501000000519021"
	labGroupID     = "52501000000519035"
)

// targetTestClient is a client for a fake tenant with the fixtures' groups.
func targetTestClient(t *testing.T) *client.Client {
	t.Helper()
	f := newFakeEC(t)
	f.groups[52501000000519013] = &fakeGroup{ID: 52501000000519013, Name: "linux-pilot", Type: 1, Category: 1}
	f.groups[52501000000519021] = &fakeGroup{ID: 52501000000519021, Name: "linux-servers", Type: 1, Category: 2}
	f.groups[52501000000519035] = &fakeGroup{ID: 52501000000519035, Name: "linux-lab", Type: 1, Category: 2}
	return &client.Client{BaseURL: f.URL(), HTTPClient: f.server.Client(), Tokens: client.StaticToken(fakeToken), MaxRetries: -1}
}

func decodeJSON(t *testing.T, s string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func stringSet(ids ...string) types.Set {
	vals := []attr.Value{}
	for _, id := range ids {
		vals = append(vals, types.StringValue(id))
	}
	return types.SetValueMust(types.StringType, vals)
}

var nullStringSet = types.SetNull(types.StringType)

func customGroupTarget(ids ...string) types.Object {
	return types.ObjectValueMust(linuxTargetAttrTypes, map[string]attr.Value{
		"workgroup_id": types.StringNull(), "workgroup_name": types.StringNull(),
		"include_group_ids": nullStringSet, "exclude_group_ids": nullStringSet,
		"custom_group_ids": stringSet(ids...),
	})
}

// workgroupTarget is the fixture's workgroup form with the attributes of
// attrTypes.
func workgroupTarget(attrTypes map[string]attr.Type) types.Object {
	vals := map[string]attr.Value{
		"workgroup_id": types.StringValue("10000000000326019"), "workgroup_name": types.StringValue("WORKGROUP"),
		"include_group_ids": stringSet(serversGroupID, pilotGroupID), "exclude_group_ids": stringSet(labGroupID),
	}
	if _, ok := attrTypes["custom_group_ids"]; ok {
		vals["custom_group_ids"] = nullStringSet
	}
	return types.ObjectValueMust(attrTypes, vals)
}

func mustBuild(t *testing.T, c *client.Client, target types.Object) map[string]any {
	t.Helper()
	got, diags := buildGroupTarget(context.Background(), c, target)
	if diags.HasError() {
		t.Fatalf("buildGroupTarget: %v", diags)
	}
	// As the API receives it.
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	return decodeJSON(t, string(raw))
}

func mustRead(t *testing.T, targetData any, prior types.Object) types.Object {
	t.Helper()
	var diags diag.Diagnostics
	got, ok := readGroupTarget(context.Background(), targetData, prior, &diags)
	if !ok || diags.HasError() {
		t.Fatalf("readGroupTarget: ok=%v, %v", ok, diags)
	}
	return got
}

func wantJSON(t *testing.T, got map[string]any, want string) {
	t.Helper()
	if w := decodeJSON(t, want); !reflect.DeepEqual(got, w) {
		g, _ := json.MarshalIndent(got, "", "  ")
		t.Errorf("payload differs.\ngot:  %s\nwant: %s", g, want)
	}
}

// Custom groups are written as the main target (type 3) with their names and
// an empty refine target, as the console does.
func TestBuildGroupTarget_customGroups(t *testing.T) {
	c := targetTestClient(t)
	wantJSON(t, mustBuild(t, c, customGroupTarget(pilotGroupID)), `{"allTargets": [{
		"mainTarget": {"targetType": "3", "selectedValues": [{"idValue": "52501000000519013", "label": "linux-pilot"}]},
		"computerRefineTarget": {}
	}]}`)
	// Several groups, sorted by ID.
	wantJSON(t, mustBuild(t, c, customGroupTarget(serversGroupID, pilotGroupID)), `{"allTargets": [{
		"mainTarget": {"targetType": "3", "selectedValues": [
			{"idValue": "52501000000519013", "label": "linux-pilot"},
			{"idValue": "52501000000519021", "label": "linux-servers"}]},
		"computerRefineTarget": {}
	}]}`)

	_, diags := buildGroupTarget(context.Background(), c, customGroupTarget("52501000000599999"))
	if !diags.HasError() {
		t.Error("an unknown custom group was accepted")
	}
	// Both forms at once are refused, whatever the schema let through.
	both := workgroupTarget(linuxTargetAttrTypes).Attributes()
	both["custom_group_ids"] = stringSet(pilotGroupID)
	_, diags = buildGroupTarget(context.Background(), c, types.ObjectValueMust(linuxTargetAttrTypes, both))
	if !diags.HasError() {
		t.Error("custom_group_ids with a workgroup was accepted")
	}
}

func TestReadGroupTarget_customGroups(t *testing.T) {
	want := customGroupTarget(pilotGroupID)
	td := decodeJSON(t, customGroupTargetData)
	// On import (no prior target), on a refresh, and after the target was
	// changed in the console from the workgroup form.
	for name, prior := range map[string]types.Object{
		"import":         types.ObjectNull(linuxTargetAttrTypes),
		"refresh":        want,
		"from workgroup": workgroupTarget(linuxTargetAttrTypes),
	} {
		if got := mustRead(t, td, prior); !got.Equal(want) {
			t.Errorf("%s: got %s, want %s", name, got, want)
		}
	}
}

// Where the schema has no custom_group_ids (APD tasks, macOS scripts), a
// custom group main target is another shape and the state is left alone.
func TestReadGroupTarget_customGroupsNotExposed(t *testing.T) {
	td := decodeJSON(t, customGroupTargetData)
	for name, prior := range map[string]types.Object{
		"null":  types.ObjectNull(groupTargetAttrTypes),
		"known": workgroupTarget(groupTargetAttrTypes),
	} {
		var diags diag.Diagnostics
		got, ok := readGroupTarget(context.Background(), td, prior, &diags)
		if ok || diags.HasError() || !got.Equal(prior) {
			t.Errorf("%s: ok=%v diags=%v got %s, want the prior target untouched", name, ok, diags, got)
		}
	}
}

// Shapes the provider does not write are refused rather than half read.
func TestReadGroupTarget_unexpected(t *testing.T) {
	for name, td := range map[string]string{
		"custom group with filters": `{"allTargets": [{
			"mainTarget": {"targetType": "3", "selectedValues": [{"idValue": "52501000000519013", "label": "linux-pilot"}]},
			"computerRefineTarget": {"excludeTargets": [{"targetType": "15", "selectedValues": [{"idValue": "52501000000519035", "label": "linux-lab"}]}]}}]}`,
		"no custom group": `{"allTargets": [{"mainTarget": {"targetType": "3", "selectedValues": []}, "computerRefineTarget": {}}]}`,
		"other type":      `{"allTargets": [{"mainTarget": {"targetType": "1", "selectedValues": [{"idValue": "1", "label": "x"}]}}]}`,
		"two targets":     `{"allTargets": [` + `{"mainTarget": {"targetType": "3", "selectedValues": [{"idValue": "52501000000519013", "label": "linux-pilot"}]}},` + `{"mainTarget": {"targetType": "3", "selectedValues": [{"idValue": "52501000000519021", "label": "linux-servers"}]}}]}`,
	} {
		var diags diag.Diagnostics
		prior := types.ObjectNull(linuxTargetAttrTypes)
		if _, ok := readGroupTarget(context.Background(), decodeJSON(t, td), prior, &diags); ok {
			t.Errorf("%s: read as a target", name)
		}
	}
}

// Build, then read what the tenant stored: the same object.
func TestGroupTarget_roundTrip(t *testing.T) {
	c := targetTestClient(t)
	for name, target := range map[string]types.Object{
		"custom group":         customGroupTarget(pilotGroupID),
		"custom groups":        customGroupTarget(pilotGroupID, serversGroupID),
		"workgroup, Linux":     workgroupTarget(linuxTargetAttrTypes),
		"workgroup, APD/macOS": workgroupTarget(groupTargetAttrTypes),
	} {
		built := mustBuild(t, c, target)
		if got := mustRead(t, built, target); !got.Equal(target) {
			t.Errorf("%s, refresh: got %s, want %s", name, got, target)
		}
		// Import: no prior target.
		if got := mustRead(t, built, types.ObjectNull(target.AttributeTypes(context.Background()))); !got.Equal(target) {
			t.Errorf("%s, import: got %s, want %s", name, got, target)
		}
	}
}

// The workgroup form builds the payload it built before custom_group_ids
// existed, with either attribute set.
func TestBuildGroupTarget_workgroupUnchanged(t *testing.T) {
	c := targetTestClient(t)
	const want = `{"allTargets": [{
		"mainTarget": {"targetType": "4", "selectedValues": [{"idValue": "10000000000326019", "label": "WORKGROUP"}]},
		"computerRefineTarget": {
			"includeTargets": [{"targetType": "15", "selectedValues": [
				{"idValue": "52501000000519013", "label": "linux-pilot"},
				{"idValue": "52501000000519021", "label": "linux-servers"}]}],
			"excludeTargets": [{"targetType": "15", "selectedValues": [
				{"idValue": "52501000000519035", "label": "linux-lab"}]}]
		}
	}]}`
	wantJSON(t, mustBuild(t, c, workgroupTarget(groupTargetAttrTypes)), want)
	wantJSON(t, mustBuild(t, c, workgroupTarget(linuxTargetAttrTypes)), want)

	// Without filters there is no refine target.
	bare := types.ObjectValueMust(groupTargetAttrTypes, map[string]attr.Value{
		"workgroup_id": types.StringValue("10000000000326019"), "workgroup_name": types.StringValue("WORKGROUP"),
		"include_group_ids": nullStringSet, "exclude_group_ids": nullStringSet,
	})
	wantJSON(t, mustBuild(t, c, bare), `{"allTargets": [{
		"mainTarget": {"targetType": "4", "selectedValues": [{"idValue": "10000000000326019", "label": "WORKGROUP"}]}
	}]}`)
}

func TestReadGroupTarget_workgroupUnchanged(t *testing.T) {
	td := decodeJSON(t, workgroupTargetData)
	for name, attrTypes := range map[string]map[string]attr.Type{"APD/macOS": groupTargetAttrTypes, "Linux": linuxTargetAttrTypes} {
		want := workgroupTarget(attrTypes)
		if got := mustRead(t, td, types.ObjectNull(attrTypes)); !got.Equal(want) {
			t.Errorf("%s, import: got %s, want %s", name, got, want)
		}
		if got := mustRead(t, td, want); !got.Equal(want) {
			t.Errorf("%s, refresh: got %s, want %s", name, got, want)
		}
	}
	// A zero object (no attribute types) reads as the APD/macOS target.
	if got := mustRead(t, td, types.Object{}); !got.Equal(workgroupTarget(groupTargetAttrTypes)) {
		t.Errorf("zero prior: got %s", got)
	}

	// Filters that were unset stay unset when the tenant has none; filters
	// that were set are read as empty.
	bare := decodeJSON(t, `{"allTargets": [{"mainTarget": {"targetType": "4",
		"selectedValues": [{"idValue": "10000000000326019", "label": "WORKGROUP"}]}}]}`)
	got := groupTargetFromObject(mustRead(t, bare, types.ObjectNull(groupTargetAttrTypes)))
	if !got.Include.IsNull() || !got.Exclude.IsNull() {
		t.Errorf("unset filters were read as %s and %s", got.Include, got.Exclude)
	}
	got = groupTargetFromObject(mustRead(t, bare, workgroupTarget(groupTargetAttrTypes)))
	if got.Include.IsNull() || len(got.Include.Elements()) != 0 || got.Exclude.IsNull() {
		t.Errorf("removed filters were read as %s and %s", got.Include, got.Exclude)
	}
}

// Only the Linux script exposes custom_group_ids.
func TestGroupTarget_customGroupsOnlyOnLinux(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		r    resource.Resource
		want bool
	}{
		"linux_custom_script":        {NewLinuxCustomScriptResource(), true},
		"mac_custom_script":          {NewMacCustomScriptResource(), false},
		"automated_patch_deployment": {NewAutomatedPatchDeploymentResource(), false},
	} {
		var resp resource.SchemaResponse
		tc.r.Schema(ctx, resource.SchemaRequest{}, &resp)
		target, ok := resp.Schema.Attributes["target"].GetType().(types.ObjectType)
		if !ok {
			t.Fatalf("%s: target is not an object", name)
		}
		if _, has := target.AttrTypes["custom_group_ids"]; has != tc.want {
			t.Errorf("%s: custom_group_ids exposed = %v, want %v", name, has, tc.want)
		}
		wantTypes := groupTargetAttrTypes
		if tc.want {
			wantTypes = linuxTargetAttrTypes
		}
		if !target.Equal(types.ObjectType{AttrTypes: wantTypes}) {
			t.Errorf("%s: the target schema and its attribute types differ", name)
		}
	}
}

// A state written before custom_group_ids existed is accepted by the
// provider as Terraform hands it over (UpgradeResourceState): the new
// attribute is null and the rest is unchanged.
func TestLinuxCustomScript_stateFromEarlierVersion(t *testing.T) {
	ctx := context.Background()
	server, err := testProviderFactories["endpointcentral"]()
	if err != nil {
		t.Fatal(err)
	}
	const state = `{"id": "52501000000401322", "name": "debian-audit", "description": null,
		"script_id": "52501000000401500", "arguments": null, "frequency": "every_refresh", "success_exit_codes": [0],
		"retries": 0, "logging": true, "deploy_immediately": null, "script_name": "linux-setup.sh", "status": "In Progress",
		"target": {"workgroup_id": "10000000000326019", "workgroup_name": "WORKGROUP",
			"include_group_ids": ["52501000000519013"], "exclude_group_ids": null}}`
	resp, err := server.UpgradeResourceState(ctx, &tfprotov6.UpgradeResourceStateRequest{
		TypeName: "endpointcentral_linux_custom_script", Version: 0, RawState: &tfprotov6.RawState{JSON: []byte(state)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Diagnostics) > 0 {
		t.Fatalf("the earlier state was refused: %+v", resp.Diagnostics[0])
	}
	var schemaResp resource.SchemaResponse
	NewLinuxCustomScriptResource().Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	val, err := resp.UpgradedState.Unmarshal(schemaResp.Schema.Type().TerraformType(ctx))
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]tftypes.Value
	if err := val.As(&top); err != nil {
		t.Fatal(err)
	}
	v, err := types.ObjectType{AttrTypes: linuxTargetAttrTypes}.ValueFromTerraform(ctx, top["target"])
	if err != nil {
		t.Fatal(err)
	}
	want := types.ObjectValueMust(linuxTargetAttrTypes, map[string]attr.Value{
		"workgroup_id": types.StringValue("10000000000326019"), "workgroup_name": types.StringValue("WORKGROUP"),
		"include_group_ids": stringSet(pilotGroupID), "exclude_group_ids": nullStringSet, "custom_group_ids": nullStringSet,
	})
	if !v.Equal(want) {
		t.Errorf("got %s, want %s", v, want)
	}
}
