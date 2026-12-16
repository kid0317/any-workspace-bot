package main

import (
	"flag"
	"fmt"
	"io"
)

func parseGroupMode(args []string) (string, string, error) {
	fs := flag.NewFlagSet("group-mode", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	app := fs.String("app-id", "", "exact local App ID")
	mode := fs.String("mode", "", "all or mention_only; stop service before changing")
	if fs.Parse(args) != nil || len(fs.Args()) != 0 || *app == "" || (*mode != "all" && *mode != "mention_only") {
		return "", "", fmt.Errorf("expected app group-mode --app-id ID --mode all|mention_only (stop service first)")
	}
	return *app, *mode, nil
}
