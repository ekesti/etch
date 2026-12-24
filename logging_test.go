package etch

import (
	"bytes"
	"encoding/json/v2"
	"log"
	"log/slog"
	"testing"

	"ekesti.dev/etch/internal/os/driver"
)

func TestSetLogger(t *testing.T) {
	t.Setenv("ETCH_LOG", "off")
	appLogger, appOutput := slog.Default(), log.Writer()
	var out bytes.Buffer
	t.Cleanup(func() { SetLogger(nil) })
	SetLogger(slog.New(slog.NewJSONHandler(&out, &slog.HandlerOptions{Level: slog.LevelError})))
	driver.ParsePacingSetting("filtered")
	if out.Len() != 0 {
		t.Fatalf("warning bypassed logger level: %s", &out)
	}

	SetLogger(slog.New(slog.NewJSONHandler(&out, &slog.HandlerOptions{AddSource: true})).With("app", "editor"))
	if slog.Default() != appLogger || log.Writer() != appOutput {
		t.Fatal("SetLogger changed the application's loggers")
	}
	driver.ParsePacingSetting("invalid")
	SetLogger(nil)
	driver.ParsePacingSetting("after reset")

	var record struct {
		Level     string      `json:"level"`
		App       string      `json:"app"`
		Subsystem string      `json:"subsystem"`
		Value     string      `json:"value"`
		Source    slog.Source `json:"source"`
	}
	if err := json.Unmarshal(out.Bytes(), &record); err != nil {
		t.Fatalf("expected one diagnostic, got %q: %v", out.String(), err)
	}
	if record.Source.Function != "ekesti.dev/etch/internal/os/driver.ParsePacingSetting" {
		t.Errorf("source should be the original call site, got %+v", record.Source)
	}
	if record.Level != "WARN" || record.App != "editor" || record.Subsystem != "display" || record.Value != "invalid" {
		t.Errorf("unexpected diagnostic: %+v", record)
	}
}
