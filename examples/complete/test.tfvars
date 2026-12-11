# One deterministic server parameter keeps the optional server_configuration path covered; the
# functional test asserts its value through the Azure API. Teardown retries the transient
# ServerIsBusy error (see configureDestroyRetries in tests/testimpl/test_impl.go).
server_configuration = {
  "log_connections" = "on"
}

instance_resource          = 3
location                   = "northeurope"
zone                       = "1"
time_to_wait_after_destroy = "120s"

action_group = {
  name       = "test-action"
  short_name = "Test"
}
# Two sample metric alerts for testing
metric_alerts = {
  "test_cpu_percent" = {
    description = "CPU usage over 70% (test alert)"
    frequency   = "PT1M"
    severity    = 3
    enabled     = true
    criteria = [
      {
        metric_namespace = "Microsoft.DBforPostgreSQL/flexibleServers"
        metric_name      = "cpu_percent"
        aggregation      = "Average"
        operator         = "GreaterThan"
        threshold        = 70
      }
    ]
  }

  "test_active_connections" = {
    description = "Active connections > 100 (test alert)"
    frequency   = "PT1M"
    severity    = 3
    enabled     = true
    criteria = [
      {
        metric_namespace = "Microsoft.DBforPostgreSQL/flexibleServers"
        metric_name      = "active_connections"
        aggregation      = "Average"
        operator         = "GreaterThan"
        threshold        = 100
      }
    ]
  }
}
