// Command backwatch-agent runs inside the network, reads Proxmox Backup Server
// read-only, and pushes metadata-only reports to the backwatch server over
// outbound HTTPS. See agent/LICENSE (MIT).
//
// Hito 0: this is a compilable skeleton. Real logic lands in Hito 1.
package main

import (
	"fmt"
	"os"

	"github.com/backwatch/backwatch/shared/report"
)

// version is overridden at build time via -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Printf("backwatch-agent %s (report schema v%d)\n", version, report.Version)
		return
	}
	fmt.Printf("backwatch-agent %s — not implemented yet (Hito 1)\n", version)
}
