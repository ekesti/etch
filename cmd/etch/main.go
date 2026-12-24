// Command etch is the pure-Go CLI toolchain for Etch desktop applications.
//
// Add it as a project-scoped Go tool so every developer and CI runner shares
// the exact CLI version pinned in go.mod:
//
//	go get -tool ekesti.dev/etch/cmd/etch
//	go tool etch dev --live
//	go tool etch build --bundle
package main

import (
	"os"

	"ekesti.dev/etch/internal/logging"
)

func main() {
	if hasNoColorArg(os.Args[1:]) {
		logging.DisableColor()
	}
	os.Exit(executeCLI(os.Args[1:], os.Stdout, os.Stderr))
}
