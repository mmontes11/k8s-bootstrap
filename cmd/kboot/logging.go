package main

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

// cmdLogger builds the logger of a command from its --log-level flag:
// timestamped, leveled messages on the command stdout, dropped below the
// flag level. Fatal errors do not go through it: they keep the
// "Error: <message>" + exit-1 stderr contract of the former scripts.
func cmdLogger(cmd *cobra.Command) (*slog.Logger, error) {
	levelFlag, err := cmd.Flags().GetString("log-level")
	if err != nil {
		return nil, err
	}
	level, err := parseLogLevel(levelFlag)
	if err != nil {
		return nil, err
	}
	return slog.New(slog.NewTextHandler(cmd.OutOrStdout(), &slog.HandlerOptions{Level: level})), nil
}
