package testimpl

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/monitor/armmonitor"
	armPostgres "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/postgresql/armpostgresqlflexibleservers"
	"github.com/gruntwork-io/terratest/modules/logger"
	"github.com/gruntwork-io/terratest/modules/terraform"
	"github.com/launchbynttdata/lcaf-component-terratest/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// expectedDiagnosticLogCategories is the full PostgreSQL Flexible Server log category set required
// by ticket 12864. It is kept independent of the module defaults so the test fails if they drift.
var expectedDiagnosticLogCategories = []string{
	"PostgreSQLLogs",
	"PostgreSQLFlexSessions",
	"PostgreSQLFlexQueryStoreRuntime",
	"PostgreSQLFlexQueryStoreWaitStats",
	"PostgreSQLFlexTableStats",
	"PostgreSQLFlexDatabaseXacts",
	"PostgreSQLFlexPGBouncer",
	"PostgreSQLQueryStoreSqlText",
}

// TestComposableComplete is the entry point for the functional (post_deploy_functional) suite.
func TestComposableComplete(t *testing.T, ctx types.TestContext) {
	// Runs after apply and before the framework's deferred teardown, so the options changed here
	// only affect the destroy.
	configureDestroyRetries(ctx)
	verifyPostgresqlServer(t, ctx)
}

const (
	// A flexible server accepts one operation at a time. Deleting its parameters can race other
	// deletes and fail with ServerIsBusy; the destroy is retried for this transient error only.
	destroyBusyServerError = "ServerIsBusy"
	// Retry budget for the destroy: at most destroyMaxRetries retries, destroyRetryDelay apart,
	// i.e. a hard ceiling of roughly 8 minutes of waiting. Any other error is not retried.
	destroyMaxRetries = 8
	destroyRetryDelay = 60 * time.Second
)

// configureDestroyRetries makes the framework's teardown (terraform destroy) retry the transient
// ServerIsBusy error with a bounded delay and deadline. The failure of every attempt is logged
// (the framework's default logger discards output), and if the budget is exhausted the destroy
// still fails the test, so a leftover is never reported as a pass.
func configureDestroyRetries(ctx types.TestContext) {
	options := ctx.TerratestTerraformOptions()
	if options.RetryableTerraformErrors == nil {
		options.RetryableTerraformErrors = map[string]string{}
	}
	options.RetryableTerraformErrors[destroyBusyServerError] =
		"Azure flexible server is busy with another operation; retrying destroy"
	options.MaxRetries = destroyMaxRetries
	options.TimeBetweenRetries = destroyRetryDelay
	options.Parallelism = 1
	options.Logger = logger.Default
}

// TestComposableCompleteReadOnly is the entry point for the readonly
// (post_deploy_functional_readonly) suite. lib.RunNonDestructiveTest requires the name of the
// function it runs to start with "TestComposable". It shares verifyPostgresqlServer with the
// functional suite, which is valid only because that function performs reads and assertions and
// never mutates state.
func TestComposableCompleteReadOnly(t *testing.T, ctx types.TestContext) {
	verifyPostgresqlServer(t, ctx)
}

// verifyPostgresqlServer checks the deployed server and its diagnostic setting through the
// Azure APIs. It must stay read-only: both suites call it.
func verifyPostgresqlServer(t *testing.T, ctx types.TestContext) {
	subscriptionId := os.Getenv("ARM_SUBSCRIPTION_ID")
	if len(subscriptionId) == 0 {
		t.Fatal("ARM_SUBSCRIPTION_ID environment variable is not set")
	}

	credential, err := azidentity.NewDefaultAzureCredential(nil)
	if err != nil {
		t.Fatalf("Unable to get credentials: %v\n", err)
	}

	options := arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud: cloud.AzurePublic,
		},
	}

	armPostgresClient, err := armPostgres.NewServersClient(subscriptionId, credential, &options)
	if err != nil {
		t.Fatalf("Error getting Postgres client: %v", err)
	}

	t.Run("doesPostgresqlServerExist", func(t *testing.T) {
		resourceGroupName := terraform.Output(t, ctx.TerratestTerraformOptions(), "resource_group_name")
		postgresqlName := terraform.Output(t, ctx.TerratestTerraformOptions(), "postgres_name")

		postgresqlServer, err := armPostgresClient.Get(context.Background(), resourceGroupName, postgresqlName, nil)
		if err != nil {
			t.Fatalf("Error getting Postgresql server: %v", err)
		}

		assert.Equal(t, postgresqlName, *postgresqlServer.Name)
	})

	// Server parameters requested in the example's tfvars must be applied on the server, as Azure
	// reports them. Examples that request none (e.g. private_endpoint) skip this check.
	t.Run("postgresqlServerConfigurationApplied", func(t *testing.T) {
		terraformOptions := ctx.TerratestTerraformOptions()
		require.NotEmpty(t, terraformOptions.VarFiles, "no var file configured")
		varFile := filepath.Join(terraformOptions.TerraformDir, terraformOptions.VarFiles[0])
		expected, err := terraform.GetVariableAsMapFromVarFileE(t, varFile, "server_configuration")
		require.NoError(t, err, "failed to read server_configuration from %s", varFile)
		if len(expected) == 0 {
			t.Skip("example sets no server_configuration")
		}

		configurationsClient, err := armPostgres.NewConfigurationsClient(subscriptionId, credential, &options)
		if err != nil {
			t.Fatalf("Error getting Postgres configurations client: %v", err)
		}

		resourceGroupName := terraform.Output(t, terraformOptions, "resource_group_name")
		postgresqlName := terraform.Output(t, terraformOptions, "postgres_name")

		for name, expectedValue := range expected {
			configuration, err := configurationsClient.Get(context.Background(), resourceGroupName, postgresqlName, name, nil)
			if err != nil {
				t.Fatalf("Error getting server configuration %q: %v", name, err)
			}
			if assert.NotNil(t, configuration.Properties) && assert.NotNil(t, configuration.Properties.Value) {
				assert.True(t, strings.EqualFold(expectedValue, *configuration.Properties.Value),
					"server configuration %q: expected %q, got %q", name, expectedValue, *configuration.Properties.Value)
			}
		}
	})

	// Verifies the diagnostic setting as Azure Monitor reports it, rather than re-reading
	// Terraform outputs (which only mirror the requested inputs).
	t.Run("postgresqlDiagnosticSettingConfigured", func(t *testing.T) {
		diagnosticSettingsClient, err := armmonitor.NewDiagnosticSettingsClient(credential, &options)
		if err != nil {
			t.Fatalf("Error creating diagnostic settings client: %v", err)
		}

		serverID := terraform.Output(t, ctx.TerratestTerraformOptions(), "postgres_id")
		diagnosticSettingName := terraform.Output(t, ctx.TerratestTerraformOptions(), "diagnostic_setting_name")
		expectedWorkspaceID := terraform.Output(t, ctx.TerratestTerraformOptions(), "diagnostic_log_analytics_workspace_id")

		require.NotEmpty(t, serverID)
		require.NotEmpty(t, diagnosticSettingName)
		require.NotEmpty(t, expectedWorkspaceID)

		diagnosticSetting, err := diagnosticSettingsClient.Get(context.Background(), serverID, diagnosticSettingName, nil)
		if err != nil {
			t.Fatalf("Error getting diagnostic setting %q for %s: %v", diagnosticSettingName, serverID, err)
		}

		if diagnosticSetting.Properties == nil {
			t.Fatalf("Diagnostic setting %q returned no properties", diagnosticSettingName)
		}

		if assert.NotNil(t, diagnosticSetting.Name) {
			assert.Equal(t, diagnosticSettingName, *diagnosticSetting.Name)
		}

		// Azure may normalise the casing of resource IDs, so compare case-insensitively.
		if assert.NotNil(t, diagnosticSetting.Properties.WorkspaceID) {
			assert.True(t, strings.EqualFold(expectedWorkspaceID, *diagnosticSetting.Properties.WorkspaceID),
				"workspace ID mismatch: expected %s, got %s", expectedWorkspaceID, *diagnosticSetting.Properties.WorkspaceID)
		}

		enabledCategories := map[string]bool{}
		for _, logSetting := range diagnosticSetting.Properties.Logs {
			if logSetting == nil || logSetting.Category == nil || logSetting.Enabled == nil || !*logSetting.Enabled {
				continue
			}
			enabledCategories[strings.ToLower(*logSetting.Category)] = true
		}

		for _, category := range expectedDiagnosticLogCategories {
			assert.True(t, enabledCategories[strings.ToLower(category)],
				"log category %s is not enabled on diagnostic setting %q", category, diagnosticSettingName)
		}
	})
}
