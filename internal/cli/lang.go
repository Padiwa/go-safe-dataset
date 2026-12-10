package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/xolo/go-safe-dataset/internal/csvsplit"
	"github.com/xolo/go-safe-dataset/internal/inputexpand"
	"github.com/xolo/go-safe-dataset/internal/jsonlsplit"
	"github.com/xolo/go-safe-dataset/internal/langdetect"
	"github.com/xolo/go-safe-dataset/internal/record"
	"github.com/xolo/go-safe-dataset/internal/writer"
)

func langTagCmd() *Command {
	c := &Command{
		Name:    "lang-tag",
		Summary: "detect the language of the text and store it in a field",
		Usage: `Usage: go-safe-dataset lang-tag [options] [FILE...]

Adds the detected language to each record (ISO 639-1 code: fr, en, es, ...),
or "unknown" when the confidence is too low.

Options:
  -o FILE               output file (default: standard output)
  --text-field F        text field (default: text)
  --field F             field to write (default: lang)
  --min-confidence X    confidence threshold between 0 and 1 (default: 0.5)
  --overwrite           replace the value when the field already exists
  --skip-invalid        skip invalid JSON lines

Example:
  go-safe-dataset lang-tag multi.jsonl | go-safe-dataset filter --where lang=fr
`,
	}
	c.Run = func(args []string) error {
		fs := newFlagSet(c)
		out := fs.String("o", "", "")
		textField := fs.String("text-field", "text", "")
		field := fs.String("field", "lang", "")
		minConf := fs.Float64("min-confidence", 0.5, "")
		overwrite := fs.Bool("overwrite", false, "")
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
		dst, err := record.CreateOutput(*out, inputs)
		if err != nil {
			return err
		}
		defer dst.Close()
		w := record.NewWriter(dst)
		det := langdetect.New(*minConf)
		langs := counter{}
		err = ro.each(inputs, func(_ string, rec *record.Record) error {
			if rec.Has(*field) && !*overwrite {
				v, _ := rec.String(*field)
				langs[v]++
				return w.Write(rec)
			}
			lang := "unknown"
			if t, ok := rec.String(*textField); ok && strings.TrimSpace(t) != "" {
				if d := det.Detect(t); !det.IsUnknown(d) {
					lang = d.Code
				}
			}
			langs[lang]++
			rec.SetString(*field, lang)
			return w.Write(rec)
		})
		if err != nil {
			return err
		}
		if err := w.Flush(); err != nil {
			return err
		}
		infof("%d records  [%s]", w.Count(), langs.format())
		return nil
	}
	return c
}

func langSplitCmd() *Command {
	c := &Command{
		Name:    "lang-split",
		Summary: "split CSV / JSONL files into one file per detected language",
		Usage: `Usage: go-safe-dataset lang-split -output-dir DIR [options] [-input PATTERN ...] [FILE...]

Detects the language of the text field of each record (whatlanggo) and writes
one file per language: DIR/<name>.<lang>.<ext>. Records whose language cannot
be determined go to DIR/<name>.unknown.<ext>.

Options:
  -input PATTERN      file or glob (repeatable, commas accepted);
                      files can also be given as arguments
  -output-dir DIR     output directory (required)
  -text-field F       text field (default: inferred, the most "text-like")
  -delimiter D        CSV delimiter: , ; tab | (default: auto-detected)
  -no-header          the CSV has no header
  -min-confidence X   whatlanggo confidence threshold (default: 0.5)
  -format F           csv | jsonl | auto (default: auto)
  -force              overwrite existing files
  -quiet              do not print the per-file breakdown
`,
	}
	c.Run = func(args []string) error {
		fs := newFlagSet(c)
		var inputs listFlag
		fs.Var(&inputs, "input", "")
		outputDir := fs.String("output-dir", "", "")
		textField := fs.String("text-field", "", "")
		delimFlag := fs.String("delimiter", "", "")
		noHeader := fs.Bool("no-header", false, "")
		minConfidence := fs.Float64("min-confidence", 0.5, "")
		force := fs.Bool("force", false, "")
		formatFlag := fs.String("format", "auto", "")
		quiet := fs.Bool("quiet", false, "")
		pos, err := parse(c, fs, args)
		if err != nil {
			return err
		}
		inputs = append(inputs, pos...)
		if *outputDir == "" || len(inputs) == 0 {
			return usageError(c, "-output-dir and at least one input are required")
		}
		delim, err := parseDelim(*delimFlag)
		if err != nil {
			return usageError(c, "%v", err)
		}
		files, err := inputexpand.Expand(inputs)
		if err != nil {
			return err
		}
		if len(files) == 0 {
			return fmt.Errorf("no file to process")
		}

		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		det := langdetect.New(*minConfidence)
		total := writer.Stats{PerLanguage: map[string]int{}}

		for _, path := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			format := pickFormat(path, *formatFlag)
			base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
			fo, err := writer.NewFanOut(*outputDir, base, format, *force)
			if err != nil {
				return err
			}
			count := 0
			if format == writer.FormatJSONL {
				err = langSplitJSONL(ctx, path, fo, det, *textField, &count)
			} else {
				err = langSplitCSV(ctx, path, fo, det, *textField, delim, *noHeader, &count)
			}
			if err != nil {
				_ = fo.Close()
				return fmt.Errorf("%s: %w", path, err)
			}
			if err := fo.Close(); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			st := fo.Stats()
			total.Total += st.Total
			total.Unknown += st.Unknown
			for k, v := range st.PerLanguage {
				total.PerLanguage[k] += v
			}
			if !*quiet {
				fmt.Printf("%s -> %d records\n", path, count)
				for _, lang := range langKeys(st.PerLanguage) {
					fmt.Printf("  %s: %d\n", lang, st.PerLanguage[lang])
				}
			}
		}
		fmt.Printf("\nTotal: %d records\n", total.Total)
		for _, lang := range langKeys(total.PerLanguage) {
			fmt.Printf("  %s: %d\n", lang, total.PerLanguage[lang])
		}
		return nil
	}
	return c
}

func detectLang(det *langdetect.Detector, text string) string {
	if strings.TrimSpace(text) == "" {
		return "unknown"
	}
	d := det.Detect(text)
	if det.IsUnknown(d) {
		return "unknown"
	}
	return d.Code
}

func langSplitCSV(ctx context.Context, path string, fo *writer.FanOut, det *langdetect.Detector, textField string, delim rune, noHeader bool, count *int) error {
	src, err := csvsplit.Stream(ctx, csvsplit.Options{
		Path: path, Delimiter: delim, NoHeader: noHeader, TextField: textField,
		TrimSpaces: true, SampleLimit: 200,
	})
	if err != nil {
		return err
	}
	for rec := range src.Records {
		*count++
		text, _ := writer.ExtractCSVText(rec, src.Header, src.FieldName)
		if err := fo.WriteCSV(src.Header, rec.Values, detectLang(det, text)); err != nil {
			return err
		}
	}
	return <-src.Errors
}

func langSplitJSONL(ctx context.Context, path string, fo *writer.FanOut, det *langdetect.Detector, textField string, count *int) error {
	src, err := jsonlsplit.Stream(ctx, jsonlsplit.Options{Path: path, TextField: textField, SampleLimit: 5000})
	if err != nil {
		return err
	}
	for rec := range src.Records {
		*count++
		text, _ := writer.ReadJSONLText(rec, src.FieldName)
		if err := fo.WriteJSONL(rec.Values, rec.Order, detectLang(det, text)); err != nil {
			return err
		}
	}
	return <-src.Errors
}

func pickFormat(path, want string) writer.Format {
	switch strings.ToLower(want) {
	case "csv":
		return writer.FormatCSV
	case "jsonl", "ndjson":
		return writer.FormatJSONL
	}
	return writer.DetectFormat(path)
}

// langKeys sorts language codes, "unknown" last.
func langKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if (keys[i] == "unknown") != (keys[j] == "unknown") {
			return keys[j] == "unknown"
		}
		return keys[i] < keys[j]
	})
	return keys
}
