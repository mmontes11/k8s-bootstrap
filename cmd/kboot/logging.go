package kboot

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/spf13/cobra"
)

// parseLogLevel maps the --log-level flag value to a slog level.
func parseLogLevel(value string) (slog.Level, error) {
	switch strings.ToLower(value) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid --log-level %q: must be one of debug, info, warn or error", value)
	}
}

// cmdLogger builds the logger of a command from the --log-level flag value:
// timestamped, leveled messages on the command stdout, dropped below the
// flag level. Errors do not go through it: the commands return them to Cobra,
// which prints "Error: <message>" on stderr and exits 1.
func cmdLogger(cmd *cobra.Command) (*slog.Logger, error) {
	level, err := parseLogLevel(logLevel)
	if err != nil {
		return nil, err
	}
	return slog.New(slog.NewTextHandler(cmd.OutOrStdout(), &slog.HandlerOptions{Level: level})), nil
}
