package cli

import (
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/xolo/go-safe-dataset/internal/record"
)

func splitCmd() *Command {
	c := &Command{
		Name:    "split",
		Summary: "split into train / val / test, stratified and reproducible",
		Usage: `Usage: go-safe-dataset split [options] FILE...

Splits a dataset into several parts. The split is:
  - stratified: each part keeps the proportion of each label;
  - reproducible: same seed, same result;
  - leak-free: identical texts (ignoring case and whitespace) always go to
    the same part.

Options:
  -o DIR              output directory (required)
  --ratios R          parts and proportions (default: train=0.8,test=0.2),
                      e.g. train=0.8,val=0.1,test=0.1
  --name NAME         file prefix (default: name of the first input file);
                      writes DIR/NAME_<part>.jsonl
  --stratify F        stratification field (default: label; "" = none)
  --text-field F      text field used to group duplicates (default: text)
  --seed N            seed (default: 42)
  --force             overwrite existing files
  --skip-invalid      skip invalid JSON lines

Example:
  go-safe-dataset split --ratios train=0.8,val=0.1,test=0.1 -o out/ multi.jsonl
`,
	}
	c.Run = func(args []string) error {
		fs := newFlagSet(c)
		outDir := fs.String("o", "", "")
		ratiosFlag := fs.String("ratios", "train=0.8,test=0.2", "")
		name := fs.String("name", "", "")
		stratify := fs.String("stratify", "label", "")
		textField := fs.String("text-field", "text", "")
		seed := fs.Uint64("seed", 42, "")
		force := fs.Bool("force", false, "")
		ro := &readOpts{}
		fs.BoolVar(&ro.skipInvalid, "skip-invalid", false, "")
		pos, err := parse(c, fs, args)
		if err != nil {
			return err
		}
		if *outDir == "" {
			return usageError(c, "-o DIR is required")
		}
		parts, err := parseRatios(*ratiosFlag)
		if err != nil {
			return usageError(c, "%v", err)
		}
		inputs, err := expandInputs(pos)
		if err != nil {
			return err
		}
		if *name == "" {
			if inputs[0] == record.Stdin {
				*name = "dataset"
			} else {
				*name = strings.TrimSuffix(filepath.Base(inputs[0]), filepath.Ext(inputs[0]))
			}
		}
		all, err := ro.readAll(inputs)
		if err != nil {
			return err
		}
		recs := make([]*record.Record, len(all))
		for i, s := range all {
			recs[i] = s.rec
		}
		assigned := splitRecords(recs, parts, *stratify, *textField, *seed)

		if err := os.MkdirAll(*outDir, 0o755); err != nil {
			return err
		}
		for i, p := range parts {
			path := filepath.Join(*outDir, fmt.Sprintf("%s_%s.jsonl", *name, p.name))
			if _, err := os.Stat(path); err == nil && !*force {
				return fmt.Errorf("%s already exists (use --force)", path)
			}
			dst, err := record.CreateOutput(path, inputs)
			if err != nil {
				return err
			}
			w := record.NewWriter(dst)
			dist := counter{}
			for _, rec := range assigned[i] {
				if *stratify != "" {
					v, _ := rec.String(*stratify)
					dist[v]++
				}
				if err := w.Write(rec); err != nil {
					dst.Close()
					return err
				}
			}
			if err := w.Flush(); err != nil {
				dst.Close()
				return err
			}
			if err := dst.Close(); err != nil {
				return err
			}
			pct := 0.0
			if len(recs) > 0 {
				pct = 100 * float64(w.Count()) / float64(len(recs))
			}
			infof("%-28s %6d (%4.1f%%)  [%s]", path, w.Count(), pct, dist.format())
		}
		return nil
	}
	return c
}

type part struct {
	name  string
	ratio float64
}

func parseRatios(s string) ([]part, error) {
	var parts []part
	sum := 0.0
	seen := map[string]bool{}
	for _, it := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(it), "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("--ratios: invalid entry %q (expected name=proportion)", it)
		}
		r, err := strconv.ParseFloat(v, 64)
		if err != nil || r <= 0 {
			return nil, fmt.Errorf("--ratios: invalid proportion %q", v)
		}
		if seen[k] {
			return nil, fmt.Errorf("--ratios: duplicate part %q", k)
		}
		seen[k] = true
		parts = append(parts, part{name: k, ratio: r})
		sum += r
	}
	if len(parts) < 2 {
		return nil, fmt.Errorf("--ratios: at least two parts are needed")
	}
	for i := range parts {
		parts[i].ratio /= sum
	}
	return parts, nil
}

// splitRecords assigns records to parts. Records sharing the same normalized
// text form one group, assigned as a whole; groups are stratified by the value
// of the stratify field of their first record.
func splitRecords(recs []*record.Record, parts []part, stratify, textField string, seed uint64) [][]*record.Record {
	type group struct{ recs []*record.Record }
	groupIdx := map[string]int{}
	var groups []*group
	for _, r := range recs {
		t, _ := r.String(textField)
		k := record.DedupKey(t)
		if k == "" { // no text: never grouped
			groups = append(groups, &group{recs: []*record.Record{r}})
			continue
		}
		if i, ok := groupIdx[k]; ok {
			groups[i].recs = append(groups[i].recs, r)
			continue
		}
		groupIdx[k] = len(groups)
		groups = append(groups, &group{recs: []*record.Record{r}})
	}

	strata := map[string][]*group{}
	for _, g := range groups {
		v := ""
		if stratify != "" {
			v, _ = g.recs[0].String(stratify)
		}
		strata[v] = append(strata[v], g)
	}
	names := make([]string, 0, len(strata))
	for k := range strata {
		names = append(names, k)
	}
	sort.Strings(names)

	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	out := make([][]*record.Record, len(parts))
	for _, name := range names {
		gs := strata[name]
		rng.Shuffle(len(gs), func(i, j int) { gs[i], gs[j] = gs[j], gs[i] })
		n := len(gs)
		cum := 0.0
		start := 0
		for i, p := range parts {
			cum += p.ratio
			end := int(math.Round(cum * float64(n)))
			if i == len(parts)-1 {
				end = n
			}
			for _, g := range gs[start:end] {
				out[i] = append(out[i], g.recs...)
			}
			start = end
		}
	}
	// Shuffle each part so labels are interleaved.
	for i := range out {
		rng.Shuffle(len(out[i]), func(a, b int) { out[i][a], out[i][b] = out[i][b], out[i][a] })
	}
	return out
}
