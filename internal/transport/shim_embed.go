package transport

import (
	"embed"
	"os"
	"path/filepath"
)

//go:embed shims/*
var embeddedShims embed.FS

// lookupShimBinary returns the compiled flow-shim bytes for the target Linux arch.
func lookupShimBinary(arch string) ([]byte, error) {
	name := "shims/flow-shim-linux-" + arch
	if data, err := embeddedShims.ReadFile(name); err == nil && len(data) > 1024 {
		return data, nil
	}
	// Fallback: look for a sibling `flow-shim` binary next to `flow`.
	if exe, err := os.Executable(); err == nil {
		cand := filepath.Join(filepath.Dir(exe), "flow-shim")
		if data, err := os.ReadFile(cand); err == nil && len(data) > 1024 {
			return data, nil
		}
	}
	return nil, os.ErrNotExist
}
