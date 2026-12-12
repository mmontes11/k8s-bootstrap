package main

import (
	"fmt"
	"io"
	"log"
	"strings"

	"github.com/spf13/cobra"
)

// logLevel is the verbosity of the logger, ordered from most to least verbose.
type logLevel int

const (
	debugLevel logLevel = iota
	infoLevel
	warnLevel
	errorLevel
)

// String returns the level name as it appears in log lines.
func (l logLevel) String() string {
	switch l {
	case debugLevel:
		return "DEBUG"
	case infoLevel:
		return "INFO"
	case warnLevel:
		return "WARN"
	default:
		return "ERROR"
	}
}

// parseLogLevel maps the --log-level flag value to a log level.
func parseLogLevel(value string) (logLevel, error) {
	switch strings.ToLower(value) {
	case "debug":
		return debugLevel, nil
	case "info":
		return infoLevel, nil
	case "warn":
		return warnLevel, nil
	case "error":
		return errorLevel, nil
	default:
		return infoLevel, fmt.Errorf("invalid --log-level %q: must be one of debug, info, warn or error", value)
	}
}

// cmdLogger builds the logger of a command from its --log-level flag:
// timestamped messages on the command stdout, dropped below the flag level.
func cmdLogger(cmd *cobra.Command) (*logger, error) {
	levelFlag, err := cmd.Flags().GetString("log-level")
	if err != nil {
		return nil, err
	}
	level, err := parseLogLevel(levelFlag)
	if err != nil {
		return nil, err
	}
	return newLogger(level, cmd.OutOrStdout()), nil
}

// logger writes timestamped, leveled messages to its writer and drops the
// messages below its level. Fatal errors do not go through it: they keep the
// "Error: <message>" + exit-1 stderr contract of the former scripts.
type logger struct {
	level logLevel
	out   *log.Logger
}

// newLogger returns a logger writing timestamped lines to out, dropping the
// messages below level.
func newLogger(level logLevel, out io.Writer) *logger {
	return &logger{level: level, out: log.New(out, "", log.LstdFlags)}
}

// logf writes the leveled message when the logger level allows it.
func (l *logger) logf(level logLevel, format string, args ...any) {
	if l.level > level {
		return
	}
	l.out.Printf("%s: %s", level, fmt.Sprintf(format, args...))
}

// debugf logs a debug-level message.
func (l *logger) debugf(format string, args ...any) {
	l.logf(debugLevel, format, args...)
}

// infof logs an info-level message.
func (l *logger) infof(format string, args ...any) {
	l.logf(infoLevel, format, args...)
}
