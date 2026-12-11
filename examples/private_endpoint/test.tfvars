# Distinct coverage: this example exercises the private endpoint / private DNS path.
# server_configuration is covered by examples/complete, so it stays empty here.
server_configuration = {}

# uncomment when running locally without a service principal
# use_service_principal = false

create_private_endpoint = true

instance_resource          = 3
location                   = "northeurope"
zone                       = "1"
time_to_wait_after_destroy = "180s"
