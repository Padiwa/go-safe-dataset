package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"unicode/utf8"

	"github.com/xolo/go-safe-dataset/internal/record"
)

func statsCmd() *Command {
	c := &Command{
		Name:    "stats",
		Summary: "statistics: counts, labels, languages, duplicates, lengths",
		Usage: `Usage: go-safe-dataset stats [options] [FILE...]

Prints, per file and then in total: number of records, distribution per field
(label by default), duplicates, label conflicts and text length.

Options:
  --by a,b            fields to break down (default: label, plus lang and
                      source when present)
  --text-field F      text field (default: text)
  --label-field F     label field, used to detect conflicts (default: label)
  --json              JSON output (one object per file, then "total")
  --skip-invalid      skip invalid JSON lines
`,
	}
	c.Run = func(args []string) error {
		fs := newFlagSet(c)
		var by listFlag
		fs.Var(&by, "by", "")
		textField := fs.String("text-field", "text", "")
		labelField := fs.String("label-field", "label", "")
		asJSON := fs.Bool("json", false, "")
		ro := &readOpts{}
		fs.BoolVar(&ro.skipInvalid, "skip-invalid", false, "")
		pos, err := parse(c, fs, args)
		if err != nil {
			return err
		}
		inputs, err := expandInputs(pos)
		if err != nil {
			return err
		}
		autoBy := len(by) == 0
		total := newStats("total")
		var all []*stats
		for _, path := range inputs {
			s := newStats(path)
			err := ro.each([]string{path}, func(_ string, rec *record.Record) error {
				fields := []string(by)
				if autoBy {
					fields = []string{*labelField}
					for _, f := range []string{"lang", "source"} {
						if rec.Has(f) {
							fields = append(fields, f)
						}
					}
				}
				s.add(rec, *textField, *labelField, fields)
				total.add(rec, *textField, *labelField, fields)
				return nil
			})
			if err != nil {
				return err
			}
			all = append(all, s)
		}
		if len(all) > 1 {
			all = append(all, total)
		}
		if *asJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			out := make([]any, 0, len(all))
			for _, s := range all {
				out = append(out, s.export())
			}
			return enc.Encode(out)
		}
		for i, s := range all {
			if i > 0 {
				fmt.Println()
			}
			s.print()
		}
		if ro.skipped > 0 {
			fmt.Printf("\n%d invalid lines skipped\n", ro.skipped)
		}
		return nil
	}
	return c
}

type stats struct {
	name                   string
	records                int
	noText                 int
	minLen, maxLen, sumLen int
	order                  []string
	dist                   map[string]counter
	seen                   map[string]string
	dups                   int
	conflicts              map[string]bool
}

func newStats(name string) *stats {
	return &stats{name: name, minLen: -1, dist: map[string]counter{}, seen: map[string]string{}, conflicts: map[string]bool{}}
}

func (s *stats) add(rec *record.Record, textField, labelField string, by []string) {
	s.records++
	for _, f := range by {
		if s.dist[f] == nil {
			s.dist[f] = counter{}
			s.order = append(s.order, f)
		}
		if v, ok := rec.String(f); ok {
			s.dist[f][v]++
		}
	}
	text, ok := rec.String(textField)
	if !ok || text == "" {
		s.noText++
		return
	}
	n := utf8.RuneCountInString(text)
	s.sumLen += n
	if s.minLen < 0 || n < s.minLen {
		s.minLen = n
	}
	if n > s.maxLen {
		s.maxLen = n
	}
	label, _ := rec.String(labelField)
	key := record.DedupKey(text)
	if prev, ok := s.seen[key]; ok {
		s.dups++
		if prev != label {
			s.conflicts[key] = true
		}
		return
	}
	s.seen[key] = label
}

func (s *stats) avg() float64 {
	n := s.records - s.noText
	if n == 0 {
		return 0
	}
	return float64(s.sumLen) / float64(n)
}

// fillAbsent counts records that lack a field ventilated only for some records.
func (s *stats) fillAbsent() {
	for _, f := range s.order {
		sum := 0
		for k, n := range s.dist[f] {
			if k != "(absent)" {
				sum += n
			}
		}
		if missing := s.records - sum; missing > 0 {
			s.dist[f]["(absent)"] = missing
		}
	}
}

func (s *stats) print() {
	s.fillAbsent()
	fmt.Printf("== %s\n", s.name)
	fmt.Printf("records          : %d\n", s.records)
	for _, f := range s.order {
		fmt.Printf("%s :\n", f)
		for _, k := range s.dist[f].sorted() {
			n := s.dist[f][k]
			fmt.Printf("  %-20s %7d  %5.1f%%\n", k, n, 100*float64(n)/float64(s.records))
		}
	}
	fmt.Printf("duplicates       : %d\n", s.dups)
	fmt.Printf("label conflicts  : %d\n", len(s.conflicts))
	if s.noText > 0 {
		fmt.Printf("no text          : %d\n", s.noText)
	}
	if s.minLen >= 0 {
		fmt.Printf("text length      : min %d, avg %.0f, max %d characters\n", s.minLen, s.avg(), s.maxLen)
	}
}

func (s *stats) export() map[string]any {
	s.fillAbsent()
	dist := map[string]map[string]int{}
	for f, c := range s.dist {
		dist[f] = c
	}
	m := map[string]any{
		"name":         s.name,
		"records":      s.records,
		"distribution": dist,
		"duplicates":   s.dups,
		"conflicts":    len(s.conflicts),
		"no_text":      s.noText,
	}
	if s.minLen >= 0 {
		m["length"] = map[string]any{"min": s.minLen, "avg": s.avg(), "max": s.maxLen}
	}
	return m
}
