package cli

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/parquet-go/parquet-go"

	"github.com/xolo/go-safe-dataset/internal/csvsplit"
	"github.com/xolo/go-safe-dataset/internal/record"
)

func convertCmd() *Command {
	c := &Command{
		Name:    "convert",
		Summary: "convert CSV / TSV / Parquet / JSON to JSONL",
		Usage: `Usage: go-safe-dataset convert [options] FILE

Converts a CSV, TSV, Parquet, JSON (array of objects) or JSONL file to JSONL.
The format is taken from the file extension, unless --format is given.

Options:
  -o FILE             output file (default: standard output)
  --format F          auto | csv | tsv | parquet | json | jsonl (default: auto)
  --delimiter D       CSV delimiter: , ; tab | or any single character
                      (default: auto-detected)
  --no-header         the CSV has no header line
  --columns a,b       column names (without header: default col1,col2,...;
                      with a header: replaces the header names)
  --split-last        unquoted "text<delim>label" CSV: split each line on the
                      LAST delimiter into two columns (default text,label)

Examples:
  go-safe-dataset convert train.parquet -o train.jsonl
  go-safe-dataset convert --no-header --split-last --delimiter ';' data.csv -o data.jsonl
`,
	}
	c.Run = func(args []string) error {
		fs := newFlagSet(c)
		out := fs.String("o", "", "")
		format := fs.String("format", "auto", "")
		delim := fs.String("delimiter", "", "")
		noHeader := fs.Bool("no-header", false, "")
		var columns listFlag
		fs.Var(&columns, "columns", "")
		splitLast := fs.Bool("split-last", false, "")
		pos, err := parse(c, fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return usageError(c, "exactly one input file is expected")
		}
		input := pos[0]
		f := strings.ToLower(*format)
		if f == "auto" {
			f = formatFromExt(input)
		}
		if f == "" {
			return usageError(c, "unknown format for %s, use --format", input)
		}

		dst, err := record.CreateOutput(*out, []string{input})
		if err != nil {
			return err
		}
		defer dst.Close()
		w := record.NewWriter(dst)

		switch f {
		case "csv", "tsv":
			d, err := parseDelim(*delim)
			if err != nil {
				return usageError(c, "%v", err)
			}
			if d == 0 {
				if f == "tsv" {
					d = '\t'
				} else if input != record.Stdin {
					if d, err = csvsplit.SniffDelimiter(input); err != nil {
						return err
					}
				} else {
					d = ','
				}
			}
			err = convertCSV(input, d, *noHeader, *splitLast, columns, w)
		case "parquet":
			err = convertParquet(input, w)
		case "json":
			err = convertJSONArray(input, w)
		case "jsonl", "ndjson":
			ro := &readOpts{}
			err = ro.each([]string{input}, func(_ string, rec *record.Record) error { return w.Write(rec) })
		default:
			return usageError(c, "unsupported format: %s", f)
		}
		if err != nil {
			return err
		}
		if err := w.Flush(); err != nil {
			return err
		}
		infof("%d records written", w.Count())
		return nil
	}
	return c
}

func formatFromExt(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".csv":
		return "csv"
	case ".tsv", ".tab":
		return "tsv"
	case ".parquet", ".pq":
		return "parquet"
	case ".json":
		return "json"
	case ".jsonl", ".ndjson":
		return "jsonl"
	}
	return ""
}

func parseDelim(s string) (rune, error) {
	switch strings.ToLower(s) {
	case "":
		return 0, nil
	case "tab", `\t`:
		return '\t', nil
	}
	r := []rune(s)
	if len(r) != 1 {
		return 0, fmt.Errorf("invalid delimiter: %q", s)
	}
	return r[0], nil
}

func convertCSV(path string, delim rune, noHeader, splitLast bool, columns []string, w *record.Writer) error {
	in, err := record.OpenInput(path)
	if err != nil {
		return err
	}
	defer in.Close()

	if splitLast {
		return convertSplitLast(in, delim, noHeader, columns, w)
	}

	r := csv.NewReader(bufio.NewReaderSize(in, 1024*1024))
	r.Comma = delim
	r.LazyQuotes = true
	r.FieldsPerRecord = -1
	r.ReuseRecord = false

	var header []string
	skipped := 0
	line := 0
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("%s: %w", in.Name, err)
		}
		line++
		if line == 1 && len(row) > 0 {
			row[0] = strings.TrimPrefix(row[0], "\uFEFF")
		}
		if header == nil {
			switch {
			case noHeader && len(columns) > 0:
				header = columns
			case noHeader:
				for i := range row {
					header = append(header, fmt.Sprintf("col%d", i+1))
				}
			default:
				header = make([]string, len(row))
				for i, h := range row {
					header[i] = strings.TrimSpace(h)
				}
				if len(columns) > 0 {
					if len(columns) != len(header) {
						return fmt.Errorf("--columns gives %d names but the header has %d columns", len(columns), len(header))
					}
					header = columns
				}
				continue
			}
		}
		if len(row) == 1 && strings.TrimSpace(row[0]) == "" {
			continue
		}
		if len(row) != len(header) {
			skipped++
			pos, _ := r.FieldPos(0)
			warnf("%s:%d: %d columns instead of %d, line skipped", in.Name, pos, len(row), len(header))
			continue
		}
		rec := record.New()
		for i, h := range header {
			rec.SetString(h, strings.TrimSpace(row[i]))
		}
		if err := w.Write(rec); err != nil {
			return err
		}
	}
	if skipped > 0 {
		warnf("%d lines skipped", skipped)
	}
	return nil
}

func convertSplitLast(in *record.Input, delim rune, noHeader bool, columns []string, w *record.Writer) error {
	names := []string{"text", "label"}
	if len(columns) > 0 {
		if len(columns) != 2 {
			return errors.New("--split-last produces 2 columns: --columns must give 2 names")
		}
		names = columns
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	d := string(delim)
	line := 0
	skipped := 0
	for sc.Scan() {
		line++
		s := strings.TrimRight(sc.Text(), "\r")
		if line == 1 {
			s = strings.TrimPrefix(s, "\uFEFF")
			if !noHeader {
				continue
			}
		}
		if strings.TrimSpace(s) == "" {
			continue
		}
		i := strings.LastIndex(s, d)
		if i < 0 {
			skipped++
			warnf("%s:%d: delimiter not found, line skipped", in.Name, line)
			continue
		}
		rec := record.New()
		rec.SetString(names[0], strings.TrimSpace(s[:i]))
		rec.SetString(names[1], strings.TrimSpace(s[i+len(d):]))
		if err := w.Write(rec); err != nil {
			return err
		}
	}
	if skipped > 0 {
		warnf("%d lines skipped", skipped)
	}
	return sc.Err()
}

func convertParquet(path string, w *record.Writer) error {
	if path == record.Stdin {
		return errors.New("Parquet cannot be read from standard input")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	pf, err := parquet.OpenFile(f, st.Size())
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	var order []string
	for _, field := range pf.Schema().Fields() {
		order = append(order, field.Name())
	}
	r := parquet.NewReader(pf)
	defer r.Close()
	for {
		row := map[string]any{}
		err := r.Read(&row)
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		rec := record.New()
		for _, k := range order {
			v, ok := row[k]
			if !ok {
				continue
			}
			if b, isBytes := v.([]byte); isBytes {
				v = string(b)
			}
			if err := rec.Set(k, v); err != nil {
				return fmt.Errorf("%s: field %s: %w", path, k, err)
			}
		}
		if err := w.Write(rec); err != nil {
			return err
		}
	}
	return nil
}

func convertJSONArray(path string, w *record.Writer) error {
	in, err := record.OpenInput(path)
	if err != nil {
		return err
	}
	defer in.Close()
	dec := json.NewDecoder(bufio.NewReader(in))
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("%s: %w", in.Name, err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return fmt.Errorf("%s: a JSON array is expected (for JSONL, use --format jsonl)", in.Name)
	}
	i := 0
	for dec.More() {
		i++
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return fmt.Errorf("%s: item %d: %w", in.Name, i, err)
		}
		rec, err := record.Parse(raw)
		if err != nil {
			return fmt.Errorf("%s: item %d: %w", in.Name, i, err)
		}
		if err := w.Write(rec); err != nil {
			return err
		}
	}
	return nil
}
