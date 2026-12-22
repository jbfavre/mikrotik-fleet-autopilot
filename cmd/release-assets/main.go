package main

import (
	"fmt"
	"io"
	"os"

	"jb.favre/mikrotik-fleet-autopilot/internal/releaseassets"
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "release-assets: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: release-assets create TAG ARTIFACTS_JSON | check TAG DIRECTORY ASSETS_JSON attest|verify")
	}
	switch args[0] {
	case "create":
		if len(args) != 3 {
			return fmt.Errorf("usage: release-assets create TAG ARTIFACTS_JSON")
		}
		manifest, err := releaseassets.Create(args[1], args[2])
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(stdout, manifest)
		return err
	case "check":
		if len(args) != 5 {
			return fmt.Errorf("usage: release-assets check TAG DIRECTORY ASSETS_JSON attest|verify")
		}
		assetListing, err := os.Open(args[3])
		if err != nil {
			return err
		}
		defer assetListing.Close()
		return releaseassets.Check(args[1], args[2], assetListing, stdin, args[4])
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}
