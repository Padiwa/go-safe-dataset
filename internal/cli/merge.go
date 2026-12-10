package cli

import (
	"math/rand/v2"
	"path/filepath"
	"strings"

	"github.com/xolo/go-safe-dataset/internal/record"
)

func mergeCmd() *Command {
	c := &Command{
		Name:    "merge",
		Summary: "merge JSONL files, remove duplicates, resolve label conflicts",
		Usage: `Usage: go-safe-dataset merge [options] FILE...

Concatenates several JSONL files and removes duplicates (texts compared
ignoring case and whitespace). When the same text appears with different
labels, --on-conflict decides.

Options:
  -o FILE               output file (default: standard output)
  --text-field F        field used to detect duplicates (default: text)
  --label-field F       label field (default: label)
  --no-dedup            keep duplicates
  --on-conflict MODE    drop (remove every occurrence, default) |
                        first (keep the first one) | keep (keep all)
  --source-field F      store the input file name in field F when the record
                        has no such field (e.g. --source-field source)
  --shuffle             shuffle the result
  --seed N              shuffle seed (default: 42)
  --skip-invalid        skip invalid JSON lines

Example:
  go-safe-dataset merge --source-field source --shuffle fr/*.jsonl es/*.jsonl -o multi.jsonl
`,
	}
	c.Run = func(args []string) error {
		fs := newFlagSet(c)
		out := fs.String("o", "", "")
		textField := fs.String("text-field", "text", "")
		labelField := fs.String("label-field", "label", "")
		noDedup := fs.Bool("no-dedup", false, "")
		onConflict := fs.String("on-conflict", "drop", "")
		sourceField := fs.String("source-field", "", "")
		shuffle := fs.Bool("shuffle", false, "")
		seed := fs.Uint64("seed", 42, "")
		ro := &readOpts{}
		fs.BoolVar(&ro.skipInvalid, "skip-invalid", false, "")
		pos, err := parse(c, fs, args)
		if err != nil {
			return err
		}
		switch *onConflict {
		case "drop", "first", "keep":
		default:
			return usageError(c, "--on-conflict must be drop, first or keep")
		}
		if len(pos) == 0 {
			return usageError(c, "at least one input file is expected")
		}
		inputs, err := expandInputs(pos)
		if err != nil {
			return err
		}
		all, err := ro.readAll(inputs)
		if err != nil {
			return err
		}

		res := mergeRecords(all, mergeOptions{
			textField: *textField, labelField: *labelField,
			dedup: !*noDedup, onConflict: *onConflict, sourceField: *sourceField,
		})
		if *shuffle {
			rng := rand.New(rand.NewPCG(*seed, *seed^0x9e3779b97f4a7c15))
			rng.Shuffle(len(res.records), func(i, j int) {
				res.records[i], res.records[j] = res.records[j], res.records[i]
			})
		}

		dst, err := record.CreateOutput(*out, inputs)
		if err != nil {
			return err
		}
		defer dst.Close()
		w := record.NewWriter(dst)
		labels := counter{}
		for _, rec := range res.records {
			if l, ok := rec.String(*labelField); ok {
				labels[l]++
			}
			if err := w.Write(rec); err != nil {
				return err
			}
		}
		if err := w.Flush(); err != nil {
			return err
		}
		infof("%d files, %d records read, %d written  [%s]", len(inputs), len(all), w.Count(), labels.format())
		if res.dups > 0 {
			infof("  %d duplicates removed", res.dups)
		}
		if res.conflicts > 0 {
			infof("  %d texts with conflicting labels (--on-conflict %s, %d records removed)", res.conflicts, *onConflict, res.conflictDropped)
		}
		if ro.skipped > 0 {
			infof("  %d invalid lines skipped", ro.skipped)
		}
		return nil
	}
	return c
}

type mergeOptions struct {
	textField, labelField string
	dedup                 bool
	onConflict            string
	sourceField           string
}

type mergeResult struct {
	records                          []*record.Record
	dups, conflicts, conflictDropped int
}

func mergeRecords(all []sourced, o mergeOptions) mergeResult {
	type group struct {
		labels   map[string]bool
		conflict bool
	}
	groups := map[string]*group{}
	keys := make([]string, len(all))
	for i, s := range all {
		text, _ := s.rec.String(o.textField)
		k := record.DedupKey(text)
		keys[i] = k
		label, _ := s.rec.String(o.labelField)
		g := groups[k]
		if g == nil {
			g = &group{labels: map[string]bool{}}
			groups[k] = g
		}
		g.labels[label] = true
		if len(g.labels) > 1 {
			g.conflict = true
		}
	}

	var res mergeResult
	for _, g := range groups {
		if g.conflict {
			res.conflicts++
		}
	}
	emitted := map[string]bool{}
	emittedPair := map[string]bool{}
	for i, s := range all {
		k := keys[i]
		g := groups[k]
		label, _ := s.rec.String(o.labelField)
		if k != "" && g.conflict {
			switch o.onConflict {
			case "drop":
				res.conflictDropped++
				continue
			case "first":
				if emitted[k] {
					res.conflictDropped++
					continue
				}
			case "keep":
				if o.dedup && emittedPair[k+"\x00"+label] {
					res.dups++
					continue
				}
			}
		} else if o.dedup && k != "" && emitted[k] {
			res.dups++
			continue
		}
		emitted[k] = true
		emittedPair[k+"\x00"+label] = true
		rec := s.rec
		if o.sourceField != "" && !rec.Has(o.sourceField) {
			rec = rec.Clone()
			name := s.src
			if name != record.Stdin {
				name = strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
			} else {
				name = "stdin"
			}
			rec.SetString(o.sourceField, name)
		}
		res.records = append(res.records, rec)
	}
	return res
}
