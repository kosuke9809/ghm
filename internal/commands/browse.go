package commands

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

func (a *app) browse(ctx context.Context, url string) error {
	fmt.Fprintf(a.io.Err, "Opening %s in your browser.\n", url)
	if a.cfg.Browse != nil {
		return a.cfg.Browse(url)
	}
	name, args := "xdg-open", []string{url}
	switch {
	case os.Getenv("BROWSER") != "":
		name = os.Getenv("BROWSER")
	case runtime.GOOS == "darwin":
		name = "open"
	case runtime.GOOS == "windows":
		name, args = "rundll32", []string{"url.dll,FileProtocolHandler", url}
	}
	return exec.CommandContext(ctx, name, args...).Run()
}
