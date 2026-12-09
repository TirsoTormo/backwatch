// Command backwatch-server receives agent reports, stores them in SQLite,
// runs the rule engine, sends alerts, and serves the htmx dashboard.
// See server/LICENSE (AGPL-3.0).
//
// Hito 0: this is a compilable skeleton. Real logic lands in Hito 2.
package main

import (
	"fmt"
	"os"

	"github.com/TirsoTormo/backwatch/shared/report"
)

// version is overridden at build time via -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Printf("backwatch-server %s (report schema v%d)\n", version, report.Version)
		return
	}
	fmt.Printf("backwatch-server %s — not implemented yet (Hito 2)\n", version)
}
