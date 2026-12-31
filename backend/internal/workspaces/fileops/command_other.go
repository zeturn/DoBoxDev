//go:build !linux

package fileops

import (
	"io"
	"os"
)

func RunCommand(_ *os.Root, _ io.Reader) (CommandResult, error) {
	return CommandResult{}, userError("Running commands requires Linux.")
}
