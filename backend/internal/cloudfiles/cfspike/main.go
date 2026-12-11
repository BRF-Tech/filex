// Command cfspike is the Files On-Demand spike (filex Roadmap #431): a
// tiny Cloud Files provider that serves a local "server" folder into a sync
// root, plus one subcommand per platform operation, so a script on a
// GitHub Windows runner can drive Explorer-shaped checks against it from
// another process. It is not part of filex; it lives next to the package it
// exercises and is copied with it into the public lab repository.
//
//	cfspike info
//	cfspike register   -id ID -root DIR -name NAME [-low]
//	cfspike registered -id ID
//	cfspike unregister -id ID [-root DIR -low]
//	cfspike winrt-stress -id ID -root DIR [-n N] [-keep-mta=false]
//	cfspike serve      -root DIR -src DIR [-populate one|batch|create] [-ready FILE] [-stop FILE] [-log FILE] [-delay DUR] [-for DUR]
//	cfspike state      PATH...
//	cfspike hydrate|dehydrate|pin|unpin PATH
//	cfspike insync     PATH true|false
//	cfspike create     -dir DIR -name NAME [-size N] [-folder]
package main

import (
	"encoding/json"
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: cfspike info|register|registered|unregister|winrt-stress|serve|state|hydrate|dehydrate|pin|unpin|insync|create ...")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "cfspike:", err)
		os.Exit(1)
	}
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}
