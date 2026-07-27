package main

import (
	"context"
	"flag"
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
	"github.com/xolo/go-safe-dataset/internal/writer"
)

const usage = `dataset-split - tri par langue de datasets multilingues (CSV/JSONL)

Usage:
  dataset-split -input PATTERN [-input PATTERN ...] -output-dir DIR [options]

Options:
  -input           Motif(s) fichier ou glob (séparés par des virgules ou passés plusieurs fois)
  -output-dir      Répertoire de sortie (un fichier par langue, suffixe .<lang>.<ext>)
  -text-field      Champ texte à utiliser (par défaut: inférence)
  -delimiter       Délimiteur CSV (, ; \t |) - par défaut: auto-détection
  -no-header       Le CSV d'entrée n'a pas d'en-tête
  -min-confidence  Seuil de confiance whatlanggo (0..1, défaut 0.5)
  -force           Écrase les fichiers de sortie existants
  -format          csv | jsonl | auto (défaut: auto)
  -quiet           N'affiche pas le résumé par fichier
`

func main() {
	var (
		inputs        multiFlag
		outputDirFlag string
		textField     string
		delimFlag     string
		noHeader      bool
		minConfidence float64
		force         bool
		formatFlag    string
		quiet         bool
		help          bool
	)
	flag.Var(&inputs, "input", "Motif de fichier (répétable, séparateurs virgules acceptés)")
	flag.StringVar(&outputDirFlag, "output-dir", "", "Répertoire de sortie")
	flag.StringVar(&textField, "text-field", "", "Champ texte (vide = inférence)")
	flag.StringVar(&delimFlag, "delimiter", "", "Délimiteur CSV (',', ';', '\\t', '|')")
	flag.BoolVar(&noHeader, "no-header", false, "Le CSV n'a pas d'en-tête")
	flag.Float64Var(&minConfidence, "min-confidence", 0.5, "Seuil de confiance whatlanggo")
	flag.BoolVar(&force, "force", false, "Écrase les fichiers de sortie existants")
	flag.StringVar(&formatFlag, "format", "auto", "Format de sortie: csv, jsonl ou auto")
	flag.BoolVar(&quiet, "quiet", false, "Supprime le résumé détaillé")
	flag.BoolVar(&help, "help", false, "Affiche l'aide")
	flag.BoolVar(&help, "h", false, "Affiche l'aide")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()

	if help {
		fmt.Print(usage)
		os.Exit(0)
	}
	if outputDirFlag == "" || len(inputs) == 0 {
		flag.Usage()
		os.Exit(2)
	}

	delim, err := parseDelimiter(delimFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	patterns := inputs.flatten()
	files, err := inputexpand.Expand(patterns)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, "aucun fichier à traiter")
		os.Exit(1)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	det := langdetect.New(minConfidence)

	totalStats := writer.Stats{PerLanguage: map[string]int{}}

	for _, path := range files {
		if err := ctx.Err(); err != nil {
			break
		}
		format := pickFormat(path, formatFlag)
		base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		fo, err := writer.NewFanOut(outputDirFlag, base, format, force)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fileTotal := 0
		if err := processFile(ctx, path, format, fo, det, textField, delim, noHeader, &fileTotal); err != nil {
			_ = fo.Close()
			fmt.Fprintf(os.Stderr, "%s: %v\n", path, err)
			os.Exit(1)
		}
		if err := fo.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", path, err)
			os.Exit(1)
		}
		stats := fo.Stats()
		mergeStats(&totalStats, stats)
		if !quiet {
			fmt.Printf("%s -> %d enregistrements\n", path, fileTotal)
			for _, lang := range sortedKeys(stats.PerLanguage) {
				fmt.Printf("  %s: %d\n", lang, stats.PerLanguage[lang])
			}
		}
	}

	fmt.Printf("\nTotal: %d enregistrements\n", totalStats.Total)
	for _, lang := range sortedKeys(totalStats.PerLanguage) {
		fmt.Printf("  %s: %d\n", lang, totalStats.PerLanguage[lang])
	}
	if totalStats.Unknown > 0 {
		fmt.Printf("  (inconnu: %d)\n", totalStats.Unknown)
	}
}

func processFile(
	ctx context.Context,
	path string,
	format writer.Format,
	fo *writer.FanOut,
	det *langdetect.Detector,
	textField string,
	delim rune,
	noHeader bool,
	count *int,
) error {
	if format == writer.FormatJSONL {
		return processJSONL(ctx, path, fo, det, textField, count)
	}
	return processCSV(ctx, path, fo, det, textField, delim, noHeader, count)
}

func processCSV(
	ctx context.Context,
	path string,
	fo *writer.FanOut,
	det *langdetect.Detector,
	textField string,
	delim rune,
	noHeader bool,
	count *int,
) error {
	opts := csvsplit.Options{
		Path:        path,
		Delimiter:   delim,
		NoHeader:    noHeader,
		TextField:   textField,
		TrimSpaces:  true,
		SampleLimit: 200,
	}
	src, err := csvsplit.Stream(ctx, opts)
	if err != nil {
		return err
	}
	for rec := range src.Records {
		*count++
		text, ok := writer.ExtractCSVText(rec, src.Header, src.FieldName)
		if !ok {
			text = ""
		}
		lang := ""
		if strings.TrimSpace(text) != "" {
			d := det.Detect(text)
			if det.IsUnknown(d) {
				lang = "unknown"
			} else {
				lang = d.Code
			}
		} else {
			lang = "unknown"
		}
		if err := fo.WriteCSV(src.Header, rec.Values, lang); err != nil {
			return err
		}
	}
	select {
	case err := <-src.Errors:
		if err != nil {
			return err
		}
	default:
	}
	return nil
}

func processJSONL(
	ctx context.Context,
	path string,
	fo *writer.FanOut,
	det *langdetect.Detector,
	textField string,
	count *int,
) error {
	opts := jsonlsplit.Options{
		Path:        path,
		TextField:   textField,
		SampleLimit: 5000,
	}
	src, err := jsonlsplit.Stream(ctx, opts)
	if err != nil {
		return err
	}
	for rec := range src.Records {
		*count++
		text, ok := writer.ReadJSONLText(rec, src.FieldName)
		if !ok {
			text = ""
		}
		lang := ""
		if strings.TrimSpace(text) != "" {
			d := det.Detect(text)
			if det.IsUnknown(d) {
				lang = "unknown"
			} else {
				lang = d.Code
			}
		} else {
			lang = "unknown"
		}
		if err := fo.WriteJSONL(rec.Values, rec.Order, lang); err != nil {
			return err
		}
	}
	select {
	case err := <-src.Errors:
		if err != nil {
			return err
		}
	default:
	}
	return nil
}

func parseDelimiter(s string) (rune, error) {
	if s == "" {
		return 0, nil
	}
	switch strings.ToLower(s) {
	case ",":
		return ',', nil
	case ";":
		return ';', nil
	case "tab":
		return '\t', nil
	case `\` + "t":
		return '\t', nil
	case "|":
		return '|', nil
	default:
		if len([]rune(s)) == 1 {
			return []rune(s)[0], nil
		}
		return 0, fmt.Errorf("délimiteur invalide: %q", s)
	}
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

func mergeStats(dst *writer.Stats, src writer.Stats) {
	dst.Total += src.Total
	dst.Unknown += src.Unknown
	for k, v := range src.PerLanguage {
		dst.PerLanguage[k] += v
	}
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	// tri stable: inconnues en dernier
	sort.SliceStable(keys, func(i, j int) bool {
		if keys[i] == "unknown" {
			return false
		}
		if keys[j] == "unknown" {
			return true
		}
		return keys[i] < keys[j]
	})
	return keys
}

type multiFlag []string

func (m *multiFlag) String() string {
	return strings.Join(*m, ",")
}

func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func (m *multiFlag) flatten() []string {
	var out []string
	for _, v := range *m {
		for _, p := range strings.Split(v, ",") {
			p = strings.TrimSpace(p)
			if p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}
