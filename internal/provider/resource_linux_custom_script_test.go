package provider

import (
	"fmt"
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
