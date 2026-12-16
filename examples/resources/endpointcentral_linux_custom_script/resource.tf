resource "endpointcentral_script" "pilot" {
  name     = "linux-pilot.sh"
  platform = "linux"
  content  = "#!/bin/sh\nuname -s\n"
}

# A static custom group, targeted directly.
resource "endpointcentral_custom_group" "pilot" {
  name = "linux-pilot"
}

resource "endpointcentral_linux_custom_script" "pilot" {
  name      = "linux-pilot"
  script_id = endpointcentral_script.pilot.id
  frequency = "every_refresh"
  arguments = "remediate"
  logging   = true
  retries   = 0
  target = {
    custom_group_ids = [endpointcentral_custom_group.pilot.id]
  }
}

# The workgroup form: a workgroup narrowed to dynamic custom groups. Endpoint
# Central applies these filters to dynamic groups only; a static group used
# here matches no computer.
data "endpointcentral_custom_group" "linux_servers" {
  name = "linux-servers" # a dynamic custom group
}

resource "endpointcentral_linux_custom_script" "servers" {
  name      = "linux-servers"
  script_id = endpointcentral_script.pilot.id
  frequency = "once"
  target = {
    workgroup_id      = "123456789"
    workgroup_name    = "WORKGROUP"
    include_group_ids = [data.endpointcentral_custom_group.linux_servers.id]
  }
}
