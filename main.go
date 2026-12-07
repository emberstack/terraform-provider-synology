package main

import (
	"context"
	"flag"
	"log"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
)

// version is stamped by release builds with -ldflags "-X main.version=<semver>".
var version = "dev"

func main() {
	var debug bool

	flag.BoolVar(&debug, "debug", false, "run the provider with support for debuggers like delve")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: provider.Address,
		Debug:   debug,
	})

	// Terraform kills the plugin about 2 s after asking it to stop, so logout
	// gets 1.5 s. A session it cannot end expires on DSM's idle timer.
	client.CloseAll(1500 * time.Millisecond)

	if err != nil {
		log.Fatal(err)
	}
}
