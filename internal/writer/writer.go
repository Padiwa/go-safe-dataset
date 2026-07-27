package writer

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/xolo/go-safe-dataset/internal/csvsplit"
	"github.com/xolo/go-safe-dataset/internal/jsonlsplit"
)

type Format int

const (
	FormatCSV Format = iota
	FormatJSONL
)

type Stats struct {
	PerLanguage map[string]int
	Total       int
	Unknown     int
}

type FanOut struct {
	OutputDir string
	BaseName  string
	Format    Format
	Force     bool

	mu         sync.Mutex
	writers    map[string]*os.File
	csvWriters map[string]*csv.Writer
	csvHeaders map[string][]string
	opened     map[string]bool
	stats      Stats
}

func NewFanOut(outputDir, baseName string, format Format, force bool) (*FanOut, error) {
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return nil, fmt.Errorf("création %s: %w", outputDir, err)
	}
	return &FanOut{
		OutputDir:  outputDir,
		BaseName:   baseName,
		Format:     format,
		Force:      force,
		writers:    map[string]*os.File{},
		csvWriters: map[string]*csv.Writer{},
		csvHeaders: map[string][]string{},
		opened:     map[string]bool{},
		stats:      Stats{PerLanguage: map[string]int{}},
	}, nil
}

func (f *FanOut) path(lang string) string {
	ext := "csv"
	if f.Format == FormatJSONL {
		ext = "jsonl"
	}
	return filepath.Join(f.OutputDir, fmt.Sprintf("%s.%s.%s", f.BaseName, lang, ext))
}

func (f *FanOut) ensure(lang string, header []string) error {
	if f.Format != FormatCSV {
		return nil
	}
	if f.opened[lang] {
		return nil
	}
	p := f.path(lang)
	if !f.Force {
		if _, err := os.Stat(p); err == nil {
			return fmt.Errorf("fichier de sortie existant: %s (utiliser -force)", p)
		}
	}
	tmp := p + ".tmp"
	fp, err := os.Create(tmp)
	if err != nil {
		return err
	}
	cw := csv.NewWriter(fp)
	if err := cw.Write(header); err != nil {
		fp.Close()
		os.Remove(tmp)
		return err
	}
	f.writers[lang] = fp
	f.csvWriters[lang] = cw
	f.csvHeaders[lang] = header
	f.opened[lang] = true
	return nil
}

func (f *FanOut) WriteCSV(header []string, row []string, lang string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if lang == "" {
		lang = "unknown"
	}
	if err := f.ensure(lang, header); err != nil {
		return err
	}
	cw := f.csvWriters[lang]
	if err := cw.Write(row); err != nil {
		return err
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return err
	}
	f.stats.Total++
	f.stats.PerLanguage[lang]++
	if lang == "unknown" {
		f.stats.Unknown++
	}
	return nil
}

func (f *FanOut) WriteJSONL(obj map[string]json.RawMessage, order []string, lang string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if lang == "" {
		lang = "unknown"
	}
	p := f.path(lang)
	if !f.Force {
		if !f.opened[lang] {
			if _, err := os.Stat(p); err == nil {
				return fmt.Errorf("fichier de sortie existant: %s (utiliser -force)", p)
			}
		}
	}
	if !f.opened[lang] {
		if err := os.MkdirAll(f.OutputDir, 0o755); err != nil {
			return err
		}
		fp, err := os.Create(p + ".tmp")
		if err != nil {
			return err
		}
		f.writers[lang] = fp
		f.opened[lang] = true
	}
	fp := f.writers[lang]
	extra := []string{}
	if order == nil {
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		order = keys
	}
	extra = append(extra, order...)
	merged := make([]any, 0, len(extra))
	seen := map[string]bool{}
	for _, k := range extra {
		if seen[k] {
			continue
		}
		seen[k] = true
		if v, ok := obj[k]; ok {
			merged = append(merged, rawMessageToAny(v))
		} else {
			merged = append(merged, nil)
		}
	}
	keys := make([]string, 0, len(merged))
	for _, item := range merged {
		_ = item
	}
	_ = keys
	ordered := make(map[string]json.RawMessage, len(merged))
	for _, k := range extra {
		if v, ok := obj[k]; ok {
			ordered[k] = v
		}
	}
	buf, err := json.Marshal(ordered)
	if err != nil {
		return err
	}
	if _, err := fp.Write(append(buf, '\n')); err != nil {
		return err
	}
	f.stats.Total++
	f.stats.PerLanguage[lang]++
	if lang == "unknown" {
		f.stats.Unknown++
	}
	return nil
}

func rawMessageToAny(r json.RawMessage) any {
	var v any
	if err := json.Unmarshal(r, &v); err != nil {
		return string(r)
	}
	return v
}

func (f *FanOut) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var errs []string
	for lang, cw := range f.csvWriters {
		cw.Flush()
		if err := cw.Error(); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", lang, err))
		}
	}
	for lang, fp := range f.writers {
		if err := fp.Close(); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", lang, err))
		}
	}
	for lang := range f.writers {
		p := f.path(lang)
		if _, err := os.Stat(p + ".tmp"); err == nil {
			if err := os.Rename(p+".tmp", p); err != nil {
				errs = append(errs, fmt.Sprintf("rename %s: %v", lang, err))
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("fermeture: %s", strings.Join(errs, "; "))
	}
	return nil
}

func (f *FanOut) Stats() Stats {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := Stats{Total: f.stats.Total, Unknown: f.stats.Unknown, PerLanguage: map[string]int{}}
	for k, v := range f.stats.PerLanguage {
		out.PerLanguage[k] = v
	}
	return out
}

func buildCSVRow(header []string, row []string, fieldName string, lang string) []string {
	return row
}

func buildJSONLObject(values map[string]json.RawMessage, order []string) (map[string]json.RawMessage, []string) {
	return values, order
}

func DetectFormat(path string) Format {
	pl := strings.ToLower(path)
	if strings.HasSuffix(pl, ".jsonl") || strings.HasSuffix(pl, ".ndjson") {
		return FormatJSONL
	}
	return FormatCSV
}

func ReadCSVRowText(row []string, header []string, fieldName string) (string, bool) {
	if fieldName == "" {
		if len(row) > 0 {
			return row[0], true
		}
		return "", false
	}
	for i, h := range header {
		if h == fieldName {
			if i < len(row) {
				return row[i], true
			}
			return "", false
		}
	}
	return "", false
}

func ReadJSONLText(rec jsonlsplit.Record, fieldName string) (string, bool) {
	if v, ok := rec.Values[fieldName]; ok {
		var s string
		if err := json.Unmarshal(v, &s); err == nil {
			return s, true
		}
		return string(v), true
	}
	for _, k := range rec.Order {
		if k == fieldName {
			if v, ok := rec.Values[k]; ok {
				var s string
				if err := json.Unmarshal(v, &s); err == nil {
					return s, true
				}
				return string(v), true
			}
		}
	}
	return "", false
}

func ExtractCSVText(rec csvsplit.Record, header []string, fieldName string) (string, bool) {
	return ReadCSVRowText(rec.Values, header, fieldName)
}

var _ = io.EOF
var _ = buildCSVRow
var _ = buildJSONLObject
