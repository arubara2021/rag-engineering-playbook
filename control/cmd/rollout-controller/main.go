// rollout-controller drives a staged index rollout through control-api.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"ragplatform/internal/httputil"
	"ragplatform/internal/servicehost"
)

func main() {
	controlURL := flag.String("control-url", servicehost.Env("CONTROL_URL", "http://127.0.0.1:8083"), "control-api base URL")
	action := flag.String("action", "status", "plan | advance | rollback | status")
	target := flag.Int("target", 0, "target index version (plan action)")
	ringsFlag := flag.String("rings", "", "comma-separated ring percentages, e.g. 1,10,50,100")
	rollbackSeconds := flag.Int("rollback-seconds", 60, "automatic rollback window")
	flag.Parse()

	client := httputil.NewJSONClient("control-api", *controlURL, 30*time.Second)
	var result any
	var err error

	switch *action {
	case "status":
		var view map[string]any
		err = client.GetJSON(context.Background(), "/v1/rollout", &view)
		result = view
	case "plan":
		rings, parseErr := parseRings(*ringsFlag)
		if parseErr != nil {
			log.Fatalf("invalid -rings: %v", parseErr)
		}
		body := map[string]any{
			"target_index_version": *target,
			"rollback_seconds":     *rollbackSeconds,
		}
		if len(rings) > 0 {
			body["rings"] = rings
		}
		var view map[string]any
		err = client.PostJSON(context.Background(), "/v1/rollout", body, &view)
		result = view
	case "advance":
		var view map[string]any
		err = client.PostJSON(context.Background(), "/v1/rollout/advance", map[string]any{}, &view)
		result = view
	case "rollback":
		var view map[string]any
		err = client.PostJSON(context.Background(), "/v1/rollout/rollback", map[string]any{}, &view)
		result = view
	default:
		log.Fatalf("unknown action %q (want plan|advance|rollback|status)", *action)
	}
	if err != nil {
		log.Fatalf("rollout-controller: %v", err)
	}
	raw, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		log.Fatalf("encode response: %v", err)
	}
	fmt.Println(string(raw))
}

func parseRings(raw string) ([]float64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	rings := make([]float64, 0, len(parts))
	for _, part := range parts {
		value, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if err != nil {
			return nil, fmt.Errorf("parse %q: %w", part, err)
		}
		rings = append(rings, value)
	}
	return rings, nil
}
