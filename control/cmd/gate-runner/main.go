// gate-runner runs the release gate suite against live services and exits
// non-zero when any gate fails. It is the CI entrypoint for the golden gate.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"ragplatform/control/internal/gates"
	"ragplatform/internal/servicehost"
)

func main() {
	gatewayURL := flag.String("gateway-url", servicehost.Env("GATEWAY_URL", "http://127.0.0.1:8080"), "gateway base URL")
	ingestionURL := flag.String("ingestion-url", servicehost.Env("INGESTION_URL", "http://127.0.0.1:8084"), "ingestion base URL")
	goldenDir := flag.String("golden-dir", servicehost.Env("EVAL_GOLDEN_DIR", "eval/golden"), "directory containing queries.json")
	noIngest := flag.Bool("no-ingest", false, "skip ingesting golden documents before querying")
	tenant := flag.String("tenant", "", "override the tenant id declared in queries.json")
	timeout := flag.Duration("timeout", 30*time.Second, "per-request upstream timeout")
	outPath := flag.String("out", "", "optional path to write the JSON summary")
	flag.Parse()

	runner := gates.NewRunner(*gatewayURL, *ingestionURL, *goldenDir, *timeout)
	runner.Ingest = !*noIngest
	runner.TenantOverride = *tenant

	summary, err := runner.Run(context.Background())
	if err != nil {
		log.Fatalf("gate runner: %v", err)
	}
	raw, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		log.Fatalf("encode summary: %v", err)
	}
	fmt.Println(string(raw))
	if *outPath != "" {
		if err := os.WriteFile(*outPath, raw, 0o644); err != nil {
			log.Fatalf("write summary: %v", err)
		}
	}
	if !summary.Passed {
		os.Exit(1)
	}
}
