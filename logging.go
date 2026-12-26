package etch

import (
	"log/slog"

	"ekesti.dev/etch/internal/logging"
)

// SetLogger directs Etch runtime diagnostics to logger, which controls its own
// log level. Each record includes a subsystem attribute. Passing nil restores
// Etch's stderr output, filtered by ETCH_LOG (debug, info, warn, error or off;
// default info). SetLogger is safe to call concurrently and does not change
// the process's default loggers.
func SetLogger(logger *slog.Logger) {
	logging.SetLogger(logger)
}
