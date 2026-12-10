// Package cli implements the go-safe-dataset sub-commands.
package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/xolo/go-safe-dataset/internal/inputexpand"
	"github.com/xolo/go-safe-dataset/internal/record"
)

// Command is a sub-command.
type Command struct {
	Name    string
	Summary string
	Usage   string
	Run     func(args []string) error
}

// ErrUsage signals a wrong invocation (exit code 2).
var ErrUsage = errors.New("bad usage")

// ErrFailed signals that the command ran but found problems (exit code 1),
// after it already reported them.
var ErrFailed = errors.New("failed")

// Commands lists every sub-command, in help order.
func Commands() []*Command {
	return []*Command{
		convertCmd(),
		normalizeCmd(),
		validateCmd(),
		statsCmd(),
		filterCmd(),
		mergeCmd(),
		splitCmd(),
		extractCmd(),
		langTagCmd(),
		langSplitCmd(),
	}
}

// newFlagSet creates a flag set whose usage prints the command help.
func newFlagSet(c *Command) *flag.FlagSet {
	fs := flag.NewFlagSet(c.Name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// parse parses flags placed anywhere among positional arguments.
func parse(c *Command, fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprint(os.Stdout, c.Usage)
				return nil, flag.ErrHelp
			}
			fmt.Fprintf(os.Stderr, "%s: %v\n\n%s", c.Name, err, c.Usage)
			return nil, ErrUsage
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		// "--" ends option parsing.
		if len(args) > len(rest) && args[len(args)-len(rest)-1] == "--" {
			pos = append(pos, rest...)
			break
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
	return pos, nil
}

// usageError prints a message and the command usage.
func usageError(c *Command, format string, a ...any) error {
	fmt.Fprintf(os.Stderr, "%s: %s\n\n%s", c.Name, fmt.Sprintf(format, a...), c.Usage)
	return ErrUsage
}

// expandInputs resolves globs; no argument means stdin.
func expandInputs(args []string) ([]string, error) {
	if len(args) == 0 {
		return []string{record.Stdin}, nil
	}
	var out []string
	for _, a := range args {
		if a == record.Stdin {
			out = append(out, a)
			continue
		}
		files, err := inputexpand.Expand([]string{a})
		if err != nil {
			return nil, err
		}
		out = append(out, files...)
	}
	return out, nil
}

// readOpts controls how invalid lines are handled while iterating.
type readOpts struct {
	skipInvalid bool
	skipped     int
}

// each calls fn for every record of every input. Invalid lines stop the
// command unless skipInvalid is set, in which case they are reported on
// stderr and counted.
func (o *readOpts) each(inputs []string, fn func(src string, rec *record.Record) error) error {
	for _, path := range inputs {
		in, err := record.OpenInput(path)
		if err != nil {
			return err
		}
		r := record.NewReader(in, in.Name)
		for {
			rec, err := r.Next()
			if err == io.EOF {
				break
			}
			var le *record.LineError
			if errors.As(err, &le) && o.skipInvalid {
				o.skipped++
				warnf("skipped: %v", le)
				continue
			}
			if err != nil {
				in.Close()
				if errors.As(err, &le) {
					return fmt.Errorf("%w (use --skip-invalid to skip such lines, or the validate command)", err)
				}
				return err
			}
			if err := fn(path, rec); err != nil {
				in.Close()
				return err
			}
		}
		in.Close()
	}
	return nil
}

// readAll loads every record in memory.
func (o *readOpts) readAll(inputs []string) ([]sourced, error) {
	var out []sourced
	err := o.each(inputs, func(src string, rec *record.Record) error {
		out = append(out, sourced{src: src, rec: rec})
		return nil
	})
	return out, err
}

type sourced struct {
	src string
	rec *record.Record
}

func warnf(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "warning: "+format+"\n", a...)
}

func infof(format string, a ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", a...)
}

// listFlag is a repeatable flag that also accepts comma-separated values.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }

func (l *listFlag) Set(v string) error {
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			*l = append(*l, p)
		}
	}
	return nil
}

// repeatFlag is a repeatable flag kept verbatim (no comma split).
type repeatFlag []string

func (r *repeatFlag) String() string { return strings.Join(*r, " ") }

func (r *repeatFlag) Set(v string) error {
	*r = append(*r, v)
	return nil
}

// parsePairs parses "a=b" items.
func parsePairs(items []string) ([][2]string, error) {
	var out [][2]string
	for _, it := range items {
		k, v, ok := strings.Cut(it, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("expected key=value: %q", it)
		}
		out = append(out, [2]string{k, strings.TrimSpace(v)})
	}
	return out, nil
}

// condition is a --where clause: field=v1|v2 or field!=v1|v2.
type condition struct {
	field  string
	values map[string]bool
	negate bool
}

func parseConditions(items []string) ([]condition, error) {
	var out []condition
	for _, it := range items {
		neg := false
		k, v, ok := strings.Cut(it, "!=")
		if ok {
			neg = true
		} else if k, v, ok = strings.Cut(it, "="); !ok {
			return nil, fmt.Errorf("invalid condition %q (expected field=value or field!=value)", it)
		}
		k = strings.TrimSpace(k)
		if k == "" {
			return nil, fmt.Errorf("invalid condition %q: empty field name", it)
		}
		vals := map[string]bool{}
		for _, x := range strings.Split(v, "|") {
			vals[strings.ToLower(strings.TrimSpace(x))] = true
		}
		out = append(out, condition{field: k, values: vals, negate: neg})
	}
	return out, nil
}

// match reports whether rec satisfies every condition (case-insensitive).
func match(rec *record.Record, conds []condition) bool {
	for _, c := range conds {
		s, ok := rec.String(c.field)
		in := ok && c.values[strings.ToLower(s)]
		if in == c.negate {
			return false
		}
	}
	return true
}

// counter is a string counter with sorted output.
type counter map[string]int

func (c counter) sorted() []string {
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if c[keys[i]] != c[keys[j]] {
			return c[keys[i]] > c[keys[j]]
		}
		return keys[i] < keys[j]
	})
	return keys
}

func (c counter) format() string {
	var parts []string
	for _, k := range c.sorted() {
		parts = append(parts, fmt.Sprintf("%s=%d", k, c[k]))
	}
	return strings.Join(parts, " ")
}
