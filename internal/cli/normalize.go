package cli

import (
	"fmt"
	"strings"

	"github.com/xolo/go-safe-dataset/internal/record"
)

// Fields tried, in order, when --text-field / --label-field are not given.
var (
	textCandidates  = []string{"text", "prompt", "prompt_injections", "content", "input", "sentence", "query", "question", "instruction"}
	labelCandidates = []string{"label", "labels", "type", "class", "target"}
)

func normalizeCmd() *Command {
	c := &Command{
		Name:    "normalize",
		Summary: "map a dataset to the {text, label, ...} schema",
		Usage: `Usage: go-safe-dataset normalize [options] [FILE...]

Reads JSONL (files, globs or standard input) and writes records using the
common schema {"text": ..., "label": ..., ...}.

Options:
  -o FILE               output file (default: standard output)
  --text-field F        source text field (default: first found among
                        text, prompt, prompt_injections, content, input, ...)
  --label-field F       source label field (default: first found among
                        label, labels, type, class, target)
  --label-map MAP       value mapping, case-insensitive:
                        "benign=safe,jailbreak=insecure" or "0=insecure,1=safe"
  --default-label L     label used when the record has no label field
                        (e.g. a dataset made of attacks only)
  --unmapped MODE       value missing from --label-map: error | skip | keep
                        (default: error)
  --set KEY=VALUE       add a constant field (repeatable),
                        e.g. --set source=hf:jackhhao --set lang=fr
                        (json: prefix for a typed value: --set w=json:1)
  --keep a,b            extra source fields to keep (repeatable)
  --keep-all            keep every other source field
  --text-out N          output text field name (default: text)
  --label-out N         output label field name (default: label)
  --no-trim             do not trim spaces around the text
  --keep-empty          keep empty texts (skipped by default)
  --skip-invalid        skip invalid JSON lines instead of failing

Examples:
  # jackhhao/jailbreak-classification
  go-safe-dataset normalize --text-field prompt --label-field type \
      --label-map benign=safe,jailbreak=insecure \
      --set source=hf:jackhhao/jailbreak-classification train.jsonl
  # yanismiraoui/prompt_injections (attacks only, no label)
  go-safe-dataset normalize --default-label insecure prompt_injections.jsonl
`,
	}
	c.Run = func(args []string) error {
		fs := newFlagSet(c)
		out := fs.String("o", "", "")
		textField := fs.String("text-field", "", "")
		labelField := fs.String("label-field", "", "")
		labelMap := fs.String("label-map", "", "")
		defaultLabel := fs.String("default-label", "", "")
		unmapped := fs.String("unmapped", "error", "")
		var sets repeatFlag
		fs.Var(&sets, "set", "")
		var keep listFlag
		fs.Var(&keep, "keep", "")
		keepAll := fs.Bool("keep-all", false, "")
		textOut := fs.String("text-out", "text", "")
		labelOut := fs.String("label-out", "label", "")
		noTrim := fs.Bool("no-trim", false, "")
		keepEmpty := fs.Bool("keep-empty", false, "")
		ro := &readOpts{}
		fs.BoolVar(&ro.skipInvalid, "skip-invalid", false, "")
		pos, err := parse(c, fs, args)
		if err != nil {
			return err
		}

		mapping, err := parseLabelMap(*labelMap)
		if err != nil {
			return usageError(c, "%v", err)
		}
		switch *unmapped {
		case "error", "skip", "keep":
		default:
			return usageError(c, "--unmapped must be error, skip or keep")
		}
		pairs, err := parsePairs(sets)
		if err != nil {
			return usageError(c, "--set: %v", err)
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

		n := &normalizer{
			textField: *textField, labelField: *labelField,
			mapping: mapping, defaultLabel: *defaultLabel, unmapped: *unmapped,
			keep: keep, keepAll: *keepAll, sets: pairs,
			textOut: *textOut, labelOut: *labelOut,
			trim: !*noTrim, keepEmpty: *keepEmpty,
			resolved: map[string][2]string{},
		}
		var (
			empty, noLabel, dropped int
			unmappedVals            = counter{}
			labels                  = counter{}
			lineInFile              = map[string]int{}
		)
		err = ro.each(inputs, func(src string, rec *record.Record) error {
			lineInFile[src]++
			res, err := n.apply(src, rec)
			if err != nil {
				return fmt.Errorf("%s (record %d): %w", src, lineInFile[src], err)
			}
			switch res.status {
			case statusEmpty:
				empty++
				return nil
			case statusNoLabel:
				noLabel++
				return nil
			case statusUnmapped:
				unmappedVals[res.raw]++
				dropped++
				return nil
			}
			if res.status == statusKeptUnmapped {
				unmappedVals[res.raw]++
			}
			if l, ok := res.rec.String(n.labelOut); ok {
				labels[l]++
			}
			return w.Write(res.rec)
		})
		if err != nil {
			return err
		}
		if err := w.Flush(); err != nil {
			return err
		}
		infof("%d records written  [%s]", w.Count(), labels.format())
		if empty > 0 {
			infof("  %d empty texts skipped", empty)
		}
		if noLabel > 0 {
			infof("  %d records without label skipped (see --default-label)", noLabel)
		}
		if len(unmappedVals) > 0 {
			verb := "skipped"
			if *unmapped == "keep" {
				verb = "kept as is"
			}
			infof("  label values missing from --label-map, %s: %s", verb, unmappedVals.format())
		}
		if ro.skipped > 0 {
			infof("  %d invalid lines skipped", ro.skipped)
		}
		return nil
	}
	return c
}

func parseLabelMap(s string) (map[string]string, error) {
	m := map[string]string{}
	if strings.TrimSpace(s) == "" {
		return m, nil
	}
	for _, p := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(p, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" || v == "" {
			return nil, fmt.Errorf("--label-map: invalid entry %q (expected source=target)", p)
		}
		m[strings.ToLower(k)] = v
	}
	return m, nil
}

type normStatus int

const (
	statusOK normStatus = iota
	statusEmpty
	statusNoLabel
	statusUnmapped
	statusKeptUnmapped
)

type normResult struct {
	rec    *record.Record
	status normStatus
	raw    string
}

type normalizer struct {
	textField, labelField string
	mapping               map[string]string
	defaultLabel          string
	unmapped              string
	keep                  []string
	keepAll               bool
	sets                  [][2]string
	textOut, labelOut     string
	trim, keepEmpty       bool
	// per input file: resolved text and label field names
	resolved map[string][2]string
}

func firstPresent(rec *record.Record, candidates []string) string {
	for _, c := range candidates {
		if rec.Has(c) {
			return c
		}
	}
	return ""
}

func (n *normalizer) fields(src string, rec *record.Record) (string, string, error) {
	if f, ok := n.resolved[src]; ok {
		return f[0], f[1], nil
	}
	tf, lf := n.textField, n.labelField
	if tf == "" {
		if tf = firstPresent(rec, textCandidates); tf == "" {
			return "", "", fmt.Errorf("text field not found (fields: %s), use --text-field", strings.Join(rec.Keys(), ", "))
		}
	}
	if lf == "" {
		lf = firstPresent(rec, labelCandidates)
		if lf == "" && n.defaultLabel == "" {
			return "", "", fmt.Errorf("label field not found (fields: %s), use --label-field or --default-label", strings.Join(rec.Keys(), ", "))
		}
	}
	if n.textField == "" || (n.labelField == "" && lf != "") {
		infof("%s: text=%q label=%q", src, tf, lf)
	}
	n.resolved[src] = [2]string{tf, lf}
	return tf, lf, nil
}

func (n *normalizer) apply(src string, rec *record.Record) (normResult, error) {
	tf, lf, err := n.fields(src, rec)
	if err != nil {
		return normResult{}, err
	}
	text, ok := rec.String(tf)
	if !ok && rec.KindOf(tf) != record.KindMissing && rec.KindOf(tf) != record.KindNull {
		return normResult{}, fmt.Errorf("field %q is not a string", tf)
	}
	if n.trim {
		text = strings.TrimSpace(text)
	}
	if text == "" && !n.keepEmpty {
		return normResult{status: statusEmpty}, nil
	}

	status := statusOK
	var label string
	raw, has := "", false
	if lf != "" {
		raw, has = rec.String(lf)
	}
	switch {
	case !has && n.defaultLabel != "":
		label = n.defaultLabel
	case !has:
		return normResult{status: statusNoLabel}, nil
	case len(n.mapping) == 0:
		label = raw
	default:
		if v, ok := n.mapping[strings.ToLower(strings.TrimSpace(raw))]; ok {
			label = v
		} else {
			switch n.unmapped {
			case "error":
				return normResult{}, fmt.Errorf("label value %q missing from --label-map (see --unmapped)", raw)
			case "skip":
				return normResult{status: statusUnmapped, raw: raw}, nil
			default:
				label = raw
				status = statusKeptUnmapped
			}
		}
	}

	out := record.New()
	out.SetString(n.textOut, text)
	out.SetString(n.labelOut, label)
	copyField := func(k string) {
		if k == tf || k == lf || out.Has(k) {
			return
		}
		if v, ok := rec.Raw(k); ok {
			out.SetRaw(k, v)
		}
	}
	for _, k := range n.keep {
		copyField(k)
	}
	if n.keepAll {
		for _, k := range rec.Keys() {
			copyField(k)
		}
	}
	for _, p := range n.sets {
		out.SetRaw(p[0], record.ParseValue(p[1]))
	}
	return normResult{rec: out, status: status, raw: raw}, nil
}
