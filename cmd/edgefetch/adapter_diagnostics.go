package main

import (
	"io"
	"log/slog"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const adapterDiagnosticsFlag = "--adapter-diagnostics"

// enableAdapterDiagnostics logs one JSON line per adapter outcome worth looking at. It writes to stderr in every mode,
// because stdout carries the document (scrape) or the protocol (mcp).
func enableAdapterDiagnostics(stderr io.Writer) {
	log := slog.New(slog.NewJSONHandler(stderr, nil))
	extract.SetAdapterDiagnosticsObserver(func(d extract.AdapterDiagnostic) {
		log.Info("adapter_diagnostic",
			slog.String("adapter", d.AdapterID),
			slog.String("route", d.RouteID),
			slog.String("stage", d.Stage),
			slog.String("outcome", d.Outcome),
			slog.String("host", d.Host))
	})
}

// addonWantsAdapterDiagnostics reads the Home Assistant add-on option. An unreadable file counts as off here: the mode
// setup that follows reports it.
func addonWantsAdapterDiagnostics(optionsPath string) bool {
	opts, found, err := agent.LoadAddonOptions(optionsPath)
	return err == nil && found && opts.AdapterDiagnostics
}

// takeFlag removes every occurrence of flag from args, so commands that reject unknown flags accept it anywhere.
func takeFlag(args []string, flag string) (rest []string, found bool) {
	rest = make([]string, 0, len(args))
	for i, a := range args {
		if i > 0 && a == flag {
			found = true
			continue
		}
		rest = append(rest, a)
	}
	return rest, found
}
