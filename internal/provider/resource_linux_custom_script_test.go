package provider

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestLinuxCustomScript(t *testing.T) {
	f := newFakeEC(t)
	config := func(id, args string) string {
		return providerBlock(f) + fmt.Sprintf(`
resource "endpointcentral_custom_group" "pilot" {
 name = "linux-pilot"
}
resource "endpointcentral_linux_custom_script" "audit" {
 name = "debian-audit"
 script_id = %q
 arguments = %q
 frequency = "every_refresh"
 logging = true
 retries = 0
 deploy_immediately = true
 target = {
 workgroup_id = "10000000000326019"
 workgroup_name = "WORKGROUP"
 include_group_ids = [endpointcentral_custom_group.pilot.id]
 }
}`, id, args)
	}
	const addr = "endpointcentral_linux_custom_script.audit"
	const id = "52501000000401500"
	var first string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if len(f.liveConfigs()) != 0 {
				return fmt.Errorf("Linux deployment still present")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: strings.Replace(config(id, "prepare"), "[endpointcentral_custom_group.pilot.id]", "[]", 1), PlanOnly: true, ExpectError: regexp.MustCompile("include_group_ids")},
			{Config: config("52501000000401316", "prepare"), ExpectError: regexp.MustCompile("not in the Script Repository")},
			{Config: config(id, "prepare"), Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrWith(addr, "id", func(v string) error { first = v; return nil }),
				resource.TestCheckResourceAttr(addr, "script_name", "linux-setup.sh"),
				func(*terraform.State) error {
					c, err := onlyConfig(f)
					if err != nil {
						return err
					}
					if c.Body["platform"] != "linux" || c.Body["configDetails"].([]any)[0].(map[string]any)["configName"] != "CUSTOMSCRIPT_LINUX" || scriptDetail(c)["execFrequency"] != "everyRefresh" || c.Immediate != 1 || c.Body["enableRetry"] != false {
						return fmt.Errorf("unexpected Linux configuration")
					}
					return nil
				})},
			{Config: config(id, "prepare"), PlanOnly: true},
			{Config: config(id, "audit server"), Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrPtr(addr, "id", &first),
				resource.TestCheckResourceAttr(addr, "arguments", "audit server"),
				resource.TestCheckResourceAttr(addr, "logging", "true"),
				resource.TestCheckResourceAttr(addr, "retries", "0"),
				func(*terraform.State) error {
					if c, err := onlyConfig(f); err != nil || c.Immediate != 2 {
						return fmt.Errorf("the change did not carry immediate=true")
					}
					return nil
				})},
			{ResourceName: addr, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"description", "logging", "deploy_immediately"}},
		},
	})
}

// mainTarget returns the type and the selected values of the configuration's
// main target, and its refine target.
func mainTarget(c *fakeConfig) (string, []any, any) {
	td, _ := c.Body["targetData"].(map[string]any)
	all, _ := td["allTargets"].([]any)
	if len(all) != 1 {
		return "", nil, nil
	}
	e, _ := all[0].(map[string]any)
	main, _ := e["mainTarget"].(map[string]any)
	vals, _ := main["selectedValues"].([]any)
	return fmt.Sprint(main["targetType"]), vals, e["computerRefineTarget"]
}

// A static custom group as the main target, and a change between the two
// target forms in place.
func TestLinuxCustomScript_customGroupTarget(t *testing.T) {
	f := newFakeEC(t)
	config := func(target string) string {
		return providerBlock(f) + fmt.Sprintf(`
resource "endpointcentral_custom_group" "pilot" {
 name = "linux-pilot"
}
resource "endpointcentral_linux_custom_script" "pilot" {
 name = "linux-pilot"
 script_id = "52501000000401500"
 frequency = "every_refresh"
 arguments = "remediate"
 logging = true
 retries = 0
 target = {
%s
 }
}`, target)
	}
	const (
		addr      = "endpointcentral_linux_custom_script.pilot"
		custom    = `custom_group_ids = [endpointcentral_custom_group.pilot.id]`
		workgroup = `workgroup_id = "10000000000326019"
 workgroup_name = "WORKGROUP"`
		include = `include_group_ids = [endpointcentral_custom_group.pilot.id]`
	)
	invalid := func(target, message string) resource.TestStep {
		return resource.TestStep{Config: config(target), PlanOnly: true, ExpectError: regexp.MustCompile(message)}
	}
	var first, group string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			// Both forms together, in every combination.
			invalid(custom+"\n"+workgroup+"\n"+include, `(?s)Invalid Attribute Combination.*custom_group_ids`),
			invalid(custom+"\n"+include, `(?s)Invalid Attribute Combination.*custom_group_ids`),
			invalid(custom+"\n"+`workgroup_name = "WORKGROUP"`, `(?s)Invalid Attribute Combination.*custom_group_ids`),
			invalid(custom+"\n"+`exclude_group_ids = ["301"]`, `(?s)Invalid Attribute Combination.*custom_group_ids`),
			// No target, and incomplete forms.
			invalid("", `(?s)Invalid Attribute Combination.*No attribute specified`),
			invalid(`custom_group_ids = []`, `(?s)custom_group_ids.*at least 1`),
			invalid(workgroup, `(?s)Invalid Attribute Combination.*include_group_ids`),
			invalid(`workgroup_id = "10000000000326019"`+"\n"+include, `(?s)Invalid Attribute Combination.*workgroup_name`),
			invalid(include, `Invalid Attribute Combination`),
			invalid(`custom_group_ids = ["pilot"]`, `custom_group_ids`),

			{Config: config(custom), Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrWith(addr, "id", func(v string) error { first = v; return nil }),
				resource.TestCheckResourceAttrWith("endpointcentral_custom_group.pilot", "id", func(v string) error { group = v; return nil }),
				resource.TestCheckResourceAttr(addr, "target.custom_group_ids.#", "1"),
				resource.TestCheckResourceAttrPair(addr, "target.custom_group_ids.0", "endpointcentral_custom_group.pilot", "id"),
				resource.TestCheckNoResourceAttr(addr, "target.workgroup_id"),
				resource.TestCheckNoResourceAttr(addr, "target.workgroup_name"),
				resource.TestCheckNoResourceAttr(addr, "target.include_group_ids.#"),
				resource.TestCheckNoResourceAttr(addr, "target.exclude_group_ids.#"),
				func(*terraform.State) error {
					c, err := onlyConfig(f)
					if err != nil {
						return err
					}
					typ, vals, refine := mainTarget(c)
					want := []any{map[string]any{"idValue": group, "label": "linux-pilot"}}
					if r, ok := refine.(map[string]any); typ != "3" || !reflect.DeepEqual(vals, want) || !ok || len(r) != 0 {
						return fmt.Errorf("unexpected target: type %q, values %v, refine %v", typ, vals, refine)
					}
					return nil
				})},
			{Config: config(custom), PlanOnly: true},
			{ResourceName: addr, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"description", "logging", "deploy_immediately"}},
			// To the workgroup form and back, in place.
			{Config: config(workgroup + "\n" + include), Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrPtr(addr, "id", &first),
				resource.TestCheckResourceAttr(addr, "target.workgroup_name", "WORKGROUP"),
				resource.TestCheckResourceAttr(addr, "target.include_group_ids.#", "1"),
				resource.TestCheckNoResourceAttr(addr, "target.custom_group_ids.#"),
				func(*terraform.State) error {
					c, err := onlyConfig(f)
					if err != nil {
						return err
					}
					if typ, _, _ := mainTarget(c); typ != "4" {
						return fmt.Errorf("main target type %q, want the workgroup", typ)
					}
					return nil
				})},
			{Config: config(workgroup + "\n" + include), PlanOnly: true},
			{Config: config(custom), Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrPtr(addr, "id", &first),
				resource.TestCheckResourceAttr(addr, "target.custom_group_ids.#", "1"),
				resource.TestCheckNoResourceAttr(addr, "target.workgroup_id"),
				resource.TestCheckNoResourceAttr(addr, "target.include_group_ids.#"),
			)},
			{Config: config(custom), PlanOnly: true},
		},
	})
}
