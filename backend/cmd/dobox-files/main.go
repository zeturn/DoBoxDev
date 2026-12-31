package main

import (
	"encoding/json"
	"os"

	"docode/internal/workspaces/fileops"
)

func main() {
	result := fileops.Result{Error: "The workspace is unavailable."}
	if len(os.Args) == 3 {
		if root, err := os.OpenRoot("/workspace"); err == nil {
			defer root.Close()
			result = fileops.Run(root, os.Args[1], os.Args[2], os.Stdin)
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		os.Exit(1)
	}
}
