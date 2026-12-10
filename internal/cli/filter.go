package cli

import (
	"bufio"
	"strings"

	"github.com/xolo/go-safe-dataset/internal/record"
)

const whereHelp = `  --where COND        condition (repeatable, all must hold):
                      field=value, field=v1|v2 or field!=value
                      (case-insensitive)
`

func filterCmd() *Command {
	c := &Command{
		Name:    "filter",
		Summary: "keep the records matching conditions",
		Usage: `Usage: go-safe-dataset filter [options] [FILE...]

Writes as JSONL the records that satisfy every condition.

Options:
  -o FILE             output file (default: standard output)
` + whereHelp + `  --fields a,b        keep only these fields, in this order
  --drop a,b          remove these fields
  --skip-invalid      skip invalid JSON lines

Example:
  go-safe-dataset filter --where lang=fr --where label=insecure multi.jsonl
`,
	}
	c.Run = func(args []string) error {
		fs := newFlagSet(c)
		out := fs.String("o", "", "")
		var where repeatFlag
		fs.Var(&where, "where", "")
		var fields, drop listFlag
		fs.Var(&fields, "fields", "")
		fs.Var(&drop, "drop", "")
		ro := &readOpts{}
		fs.BoolVar(&ro.skipInvalid, "skip-invalid", false, "")
		pos, err := parse(c, fs, args)
		if err != nil {
			return err
		}
		conds, err := parseConditions(where)
		if err != nil {
			return usageError(c, "%v", err)
		}
		inputs, err := expandInputs(pos)
		if err != nil {
			return err
		}
		dst, err := record.CreateOutput(*out, inputs)
		if err != nil {
			return err
		}
		defer dst.Close()
		w := record.NewWriter(dst)
		read := 0
		err = ro.each(inputs, func(_ string, rec *record.Record) error {
			read++
			if !match(rec, conds) {
				return nil
			}
			if len(fields) > 0 {
				sel := record.New()
				for _, f := range fields {
					if v, ok := rec.Raw(f); ok {
						sel.SetRaw(f, v)
					}
				}
				rec = sel
			}
			for _, f := range drop {
				rec.Delete(f)
			}
			return w.Write(rec)
		})
		if err != nil {
			return err
		}
		if err := w.Flush(); err != nil {
			return err
		}
		infof("%d / %d records kept", w.Count(), read)
		return nil
	}
	return c
}

func extractCmd() *Command {
	c := &Command{
		Name:    "extract",
		Summary: "export one field as plain text, one line per record",
		Usage: `Usage: go-safe-dataset extract [options] [FILE...]

Writes the value of one field, one line per record (plain text, handy for
reviewing or for tools such as fastText).

Options:
  -o FILE             output file (default: standard output)
  --field F           field to extract (default: text)
` + whereHelp + `  --newlines MODE     line breaks inside the text: space | escape | keep
                      (default: space)
  --prefix-field F    prefix each line with "__label__<value of F> "
                      (fastText format)
  --skip-invalid      skip invalid JSON lines

Examples:
  go-safe-dataset extract --where label=insecure dataset.jsonl -o insecure.txt
  go-safe-dataset extract --prefix-field label train.jsonl -o train.fasttext
`,
	}
	c.Run = func(args []string) error {
		fs := newFlagSet(c)
		out := fs.String("o", "", "")
		field := fs.String("field", "text", "")
		var where repeatFlag
		fs.Var(&where, "where", "")
		newlines := fs.String("newlines", "space", "")
		prefix := fs.String("prefix-field", "", "")
		ro := &readOpts{}
		fs.BoolVar(&ro.skipInvalid, "skip-invalid", false, "")
		pos, err := parse(c, fs, args)
		if err != nil {
			return err
		}
		conds, err := parseConditions(where)
		if err != nil {
			return usageError(c, "%v", err)
		}
		var nl *strings.Replacer
		switch *newlines {
		case "space":
			nl = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")
		case "escape":
			nl = strings.NewReplacer(`\`, `\\`, "\r", `\r`, "\n", `\n`)
		case "keep":
		default:
			return usageError(c, "--newlines must be space, escape or keep")
		}
		inputs, err := expandInputs(pos)
		if err != nil {
			return err
		}
		dst, err := record.CreateOutput(*out, inputs)
		if err != nil {
			return err
		}
		defer dst.Close()
		bw := bufio.NewWriter(dst)
		n, missing := 0, 0
		err = ro.each(inputs, func(_ string, rec *record.Record) error {
			if !match(rec, conds) {
				return nil
			}
			s, ok := rec.String(*field)
			if !ok {
				missing++
				return nil
			}
			if nl != nil {
				s = nl.Replace(s)
			}
			if *prefix != "" {
				p, _ := rec.String(*prefix)
				bw.WriteString("__label__" + strings.ReplaceAll(p, " ", "_") + " ")
			}
			bw.WriteString(s)
			n++
			return bw.WriteByte('\n')
		})
		if err != nil {
			return err
		}
		if err := bw.Flush(); err != nil {
			return err
		}
		infof("%d lines written", n)
		if missing > 0 {
			warnf("%d records without field %q skipped", missing, *field)
		}
		return nil
	}
	return c
}
