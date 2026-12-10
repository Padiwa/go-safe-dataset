package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/xolo/go-safe-dataset/internal/record"
)

func validateCmd() *Command {
	c := &Command{
		Name:    "validate",
		Summary: "check a JSONL file (JSON, fields, labels, duplicates)",
		Usage: `Usage: go-safe-dataset validate [options] [FILE...]

Checks every line: valid JSON, an object, text field present and not empty,
label present and allowed, required fields present. Also reports empty lines,
duplicates and texts with conflicting labels.
Exit code 1 when an error is found.

Options:
  --text-field F      text field (default: text)
  --label-field F     label field (default: label)
  --labels a,b        allowed labels (default: safe,insecure; "any" = all)
  --no-label          the label is not required
  --require a,b       other required fields
  --allow-dups        do not report duplicates
  --max-report N      maximum number of problems printed (default: 20, 0 = all)
  -o FILE             write only valid records (no duplicates, no conflicts)
                      to FILE: use it to repair a dataset
`,
	}
	c.Run = func(args []string) error {
		fs := newFlagSet(c)
		textField := fs.String("text-field", "text", "")
		labelField := fs.String("label-field", "label", "")
		var labels listFlag
		fs.Var(&labels, "labels", "")
		noLabel := fs.Bool("no-label", false, "")
		var require listFlag
		fs.Var(&require, "require", "")
		allowDups := fs.Bool("allow-dups", false, "")
		maxReport := fs.Int("max-report", 20, "")
		out := fs.String("o", "", "")
		pos, err := parse(c, fs, args)
		if err != nil {
			return err
		}
		if len(labels) == 0 {
			labels = listFlag{"safe", "insecure"}
		}
		allowed := map[string]bool{}
		for _, l := range labels {
			if strings.EqualFold(l, "any") {
				allowed = nil
				break
			}
			allowed[l] = true
		}
		inputs, err := expandInputs(pos)
		if err != nil {
			return err
		}
		v := &validator{
			textField: *textField, labelField: *labelField, allowed: allowed,
			requireLabel: !*noLabel, require: require, checkDups: !*allowDups,
			maxReport: *maxReport, seen: map[string]*firstSeen{},
		}
		var valid []*record.Record
		var validKeys []string
		for _, path := range inputs {
			if err := v.file(path, func(key string, rec *record.Record) {
				valid = append(valid, rec)
				validKeys = append(validKeys, key)
			}); err != nil {
				return err
			}
		}
		v.summary()

		if *out != "" {
			dst, err := record.CreateOutput(*out, inputs)
			if err != nil {
				return err
			}
			defer dst.Close()
			w := record.NewWriter(dst)
			for i, rec := range valid {
				if fsn := v.seen[validKeys[i]]; fsn != nil && fsn.conflict {
					continue
				}
				if err := w.Write(rec); err != nil {
					return err
				}
			}
			if err := w.Flush(); err != nil {
				return err
			}
			infof("%d valid records written to %s", w.Count(), *out)
		}
		if v.errors > 0 {
			return ErrFailed
		}
		return nil
	}
	return c
}

type firstSeen struct {
	where    string
	label    string
	conflict bool
}

type validator struct {
	textField, labelField string
	allowed               map[string]bool
	requireLabel          bool
	require               []string
	checkDups             bool
	maxReport             int

	seen                 map[string]*firstSeen
	records, valid       int
	errors, warnings     int
	reported             int
	labels               counter
	dups, conflicts, emp int
}

func (v *validator) report(severity, where, msg string) {
	if severity == "error" {
		v.errors++
	} else {
		v.warnings++
	}
	if v.maxReport == 0 || v.reported < v.maxReport {
		fmt.Fprintf(os.Stderr, "%s: %s: %s\n", where, severity, msg)
	} else if v.reported == v.maxReport {
		fmt.Fprintln(os.Stderr, "... (more problems hidden, see --max-report)")
	}
	v.reported++
}

func (v *validator) file(path string, keep func(key string, rec *record.Record)) error {
	in, err := record.OpenInput(path)
	if err != nil {
		return err
	}
	defer in.Close()
	r := record.NewReader(in, in.Name)
	r.ReportEmpty = true
	if v.labels == nil {
		v.labels = counter{}
	}
	for {
		rec, err := r.Next()
		if err == io.EOF {
			return nil
		}
		where := fmt.Sprintf("%s:%d", in.Name, r.Line())
		var le *record.LineError
		if errors.As(err, &le) {
			if errors.Is(err, record.ErrEmptyLine) {
				v.emp++
				v.report("warning", where, "empty line")
			} else {
				v.records++
				v.report("error", where, le.Err.Error())
			}
			continue
		}
		if err != nil {
			return err
		}
		v.records++
		ok := true
		text, isStr := rec.String(v.textField)
		switch {
		case !rec.Has(v.textField):
			v.report("error", where, fmt.Sprintf("field %q missing", v.textField))
			ok = false
		case rec.KindOf(v.textField) != record.KindString:
			v.report("error", where, fmt.Sprintf("field %q is not a string", v.textField))
			ok = false
		case !isStr || strings.TrimSpace(text) == "":
			v.report("error", where, fmt.Sprintf("field %q is empty", v.textField))
			ok = false
		}
		label, hasLabel := rec.String(v.labelField)
		if v.requireLabel {
			switch {
			case !hasLabel:
				v.report("error", where, fmt.Sprintf("field %q missing or invalid", v.labelField))
				ok = false
			case v.allowed != nil && !v.allowed[label]:
				v.report("error", where, fmt.Sprintf("label %q not allowed", label))
				ok = false
			}
		}
		for _, f := range v.require {
			if k := rec.KindOf(f); k == record.KindMissing || k == record.KindNull {
				v.report("error", where, fmt.Sprintf("required field %q missing", f))
				ok = false
			}
		}
		if !ok {
			continue
		}
		key := record.DedupKey(text)
		if prev, dup := v.seen[key]; dup {
			if prev.label != label {
				if !prev.conflict {
					v.conflicts++
				}
				prev.conflict = true
				v.report("error", where, fmt.Sprintf("same text as %s with another label (%q / %q)", prev.where, prev.label, label))
			} else if v.checkDups {
				v.dups++
				v.report("warning", where, fmt.Sprintf("duplicate of %s", prev.where))
			}
			continue
		}
		v.seen[key] = &firstSeen{where: where, label: label}
		v.valid++
		v.labels[label]++
		keep(key, rec)
	}
}

func (v *validator) summary() {
	fmt.Fprintf(os.Stderr, "\n%d records, %d valid and unique", v.records, v.valid)
	if len(v.labels) > 0 && v.requireLabel {
		fmt.Fprintf(os.Stderr, "  [%s]", v.labels.format())
	}
	fmt.Fprintf(os.Stderr, "\n%d errors, %d warnings\n", v.errors, v.warnings)
	if v.conflicts > 0 {
		fmt.Fprintf(os.Stderr, "  %d texts with conflicting labels (left out of -o)\n", v.conflicts)
	}
	if v.dups > 0 {
		fmt.Fprintf(os.Stderr, "  %d duplicates (left out of -o)\n", v.dups)
	}
	if v.emp > 0 {
		fmt.Fprintf(os.Stderr, "  %d empty lines\n", v.emp)
	}
	if v.errors == 0 {
		fmt.Fprintln(os.Stderr, "OK")
	}
}
