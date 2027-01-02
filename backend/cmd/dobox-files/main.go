package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strconv"

	"docode/internal/workspaces/fileops"
)

func operation(root *os.Root, args []string) (any, error) {
	switch len(args) {
	case 1:
		switch args[0] {
		case "run":
			return fileops.RunCommand(root, os.Stdin)
		case "git":
			return fileops.GitStatus(root)
		}
	case 2:
		switch args[0] {
		case "git-diff":
			return fileops.GitDiff(root, args[1])
		case "snapshot":
			return fileops.Result{}, fileops.Snapshot(root, args[1])
		case "changes":
			return fileops.Changes(root, args[1])
		default:
			return fileops.Run(root, args[0], args[1], os.Stdin), nil
		}
	case 3:
		switch args[0] {
		case "names":
			if args[1] == "--query" {
				return fileops.FindNames(root, args[2])
			}
		case "search":
			return fileops.Search(root, args[1], args[2])
		case "find-text":
			return fileops.FindText(root, args[1], args[2])
		case "move":
			return fileops.Move(root, args[1], args[2]), nil
		}
	case 4:
		if args[0] == "upload" {
			length, err := strconv.ParseInt(args[3], 10, 64)
			if err != nil {
				length = -1
			}
			return fileops.Upload(root, args[1], args[2] == "1", length, os.Stdin), nil
		}
	}
	return fileops.Result{Error: "Unknown file operation."}, nil
}

func main() {
	var result any = fileops.Result{Error: "The workspace is unavailable."}
	if root, err := os.OpenRoot("/workspace"); err == nil {
		defer root.Close()
		if len(os.Args) == 2 && os.Args[1] == "objectary" {
			if fileops.Objectary(root, os.Stdin, os.Stdout) != nil {
				os.Exit(1)
			}
			return
		}
		if len(os.Args) == 4 && os.Args[1] == "download" && os.Args[2] == "--path" {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				_, _ = io.Copy(io.Discard, os.Stdin)
				cancel()
			}()
			if err := fileops.Download(ctx, root, os.Args[3], os.Stdout); err != nil {
				os.Exit(1)
			}
			return
		}
		result, err = operation(root, os.Args[1:])
		if err != nil {
			result = fileops.Result{Error: err.Error()}
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		os.Exit(1)
	}
}
