// Command go-safe-dataset is a toolbox to convert, clean, merge and split
// text-classification datasets (JSONL, CSV, Parquet).
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime/debug"

	"github.com/xolo/go-safe-dataset/internal/cli"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = ""

func usage(cmds []*cli.Command) string {
	s := `go-safe-dataset - a toolbox to prepare text-classification datasets

Usage:
  go-safe-dataset <command> [options] [FILE...]

Commands:
`
	for _, c := range cmds {
		s += fmt.Sprintf("  %-12s %s\n", c.Name, c.Summary)
	}
	s += `
  help [cmd]   show this help, or the help of a command
  version      show the version

Commands read JSONL files (or standard input when no file, or "-", is given)
and write to standard output unless -o is given, so they can be piped.
Options can be placed before or after the files.

Run "go-safe-dataset <command> -h" for the details of a command.
`
	return s
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	cmds := cli.Commands()
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage(cmds))
		return 2
	}
	name := args[0]
	switch name {
	case "-h", "--help", "help":
		if name == "help" && len(args) > 1 {
			for _, c := range cmds {
				if c.Name == args[1] {
					fmt.Print(c.Usage)
					return 0
				}
			}
			fmt.Fprintf(os.Stderr, "unknown command: %s\n", args[1])
			return 2
		}
		fmt.Print(usage(cmds))
		return 0
	case "version", "-version", "--version":
		fmt.Println(getVersion())
		return 0
	}
	for _, c := range cmds {
		if c.Name != name {
			continue
		}
		err := c.Run(args[1:])
		switch {
		case err == nil, errors.Is(err, flag.ErrHelp):
			return 0
		case errors.Is(err, cli.ErrUsage):
			return 2
		case errors.Is(err, cli.ErrFailed):
			return 1
		default:
			fmt.Fprintf(os.Stderr, "%s: error: %v\n", c.Name, err)
			return 1
		}
	}
	fmt.Fprintf(os.Stderr, "unknown command: %s\n\n%s", name, usage(cmds))
	return 2
}

func getVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "dev"
}
