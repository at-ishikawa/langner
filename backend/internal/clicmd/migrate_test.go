package clicmd

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetupLogger(t *testing.T) {
	tests := []struct {
		name      string
		debugMode bool
		wantLevel slog.Level
	}{
		{
			name:      "debug mode enabled",
			debugMode: true,
			wantLevel: slog.LevelDebug,
		},
		{
			name:      "debug mode disabled",
			debugMode: false,
			wantLevel: slog.LevelInfo,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			SetupLogger(tt.debugMode)
			// Verify the logger was set (no panic)
			logger := slog.Default()
			assert.NotNil(t, logger)
			assert.Equal(t, tt.wantLevel <= slog.LevelDebug, logger.Enabled(nil, slog.LevelDebug))
		})
	}
}

func TestNewMigrateCommand(t *testing.T) {
	cmd := NewMigrateCommand()

	assert.Equal(t, "migrate", cmd.Use)
	assert.Equal(t, "Migration commands", cmd.Short)
	assert.True(t, cmd.HasSubCommands())
}

// import-content was removed (notebooks are updated with `langner notebooks
// push`): migrate's help no longer lists it, and running it fails as an
// unknown command, as it does under the langner-admin root.
func TestNewMigrateCommand_NoImportContent(t *testing.T) {
	run := func(args ...string) (string, error) {
		root := &cobra.Command{Use: "langner-admin", SilenceUsage: true, SilenceErrors: true}
		root.AddCommand(NewMigrateCommand())
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(args)
		err := root.Execute()
		return out.String(), err
	}

	help, err := run("migrate", "--help")
	require.NoError(t, err)
	assert.Contains(t, help, "reset-db")
	assert.Contains(t, help, "seed-e2e")
	assert.NotContains(t, help, "import-content")

	_, err = run("migrate", "import-content")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `unknown command "import-content"`)
}
