//go:build !darwin

package cli

import "os"

func liveExecutablePath() string { exe, _ := os.Executable(); return exe }
