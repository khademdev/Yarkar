package main

import (
	"fmt"
	"os/exec"
	"runtime"
)

// openBrowser starts the platform's default browser opener for url. It does
// not wait for the browser to exit.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start browser opener: %w", err)
	}
	// Reap the launcher process when it exits; the browser keeps running
	// independently and its exit status is not useful here.
	go func() { _ = cmd.Wait() }()
	return nil
}
