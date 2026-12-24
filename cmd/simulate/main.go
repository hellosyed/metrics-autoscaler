// Command simulate writes the results of the simulation to docs/.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/hellosyed/metrics-autoscaler/internal/sim"
)

func main() {
	for name, content := range sim.Report() {
		path := filepath.Join("docs", name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil { //nolint:gosec // everybody may read it
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("wrote", path)
	}
}
