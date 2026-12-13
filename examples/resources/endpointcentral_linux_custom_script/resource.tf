resource "endpointcentral_script" "pilot" {
  name     = "linux-pilot.sh"
  platform = "linux"
  content  = "#!/bin/sh\nuname -s\n"
}

resource "endpointcentral_custom_group" "pilot" {
  name = "linux-empty-pilot"
}

resource "endpointcentral_linux_custom_script" "pilot" {
  name      = "linux-pilot"
  script_id = endpointcentral_script.pilot.id
  frequency = "once"
  target = {
    workgroup_id      = "123456789"
    workgroup_name    = "WORKGROUP"
    include_group_ids = [endpointcentral_custom_group.pilot.id]
  }
}
