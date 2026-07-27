package writer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/xolo/go-safe-dataset/internal/csvsplit"
	"github.com/xolo/go-safe-dataset/internal/jsonlsplit"
	"github.com/xolo/go-safe-dataset/internal/langdetect"
)

func TestFanOutCSV(t *testing.T) {
	dir := t.TempDir()
	fo, err := NewFanOut(dir, "test", FormatCSV, true)
	if err != nil {
		t.Fatal(err)
	}
	header := []string{"text", "label"}
	if err := fo.WriteCSV(header, []string{"Bonjour le monde, comment ça va", "safe"}, "fr"); err != nil {
		t.Fatal(err)
	}
	if err := fo.WriteCSV(header, []string{"Hello world, how are you today", "safe"}, "en"); err != nil {
		t.Fatal(err)
	}
	if err := fo.WriteCSV(header, []string{"???", "safe"}, "unknown"); err != nil {
		t.Fatal(err)
	}
	if err := fo.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "test.fr.csv")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "test.en.csv")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "test.unknown.csv")); err != nil {
		t.Fatal(err)
	}
}

func TestFanOutRefuseExisting(t *testing.T) {
	dir := t.TempDir()
	fo, _ := NewFanOut(dir, "test", FormatCSV, false)
	header := []string{"text", "label"}
	_ = fo.WriteCSV(header, []string{"a", "b"}, "fr")
	if err := fo.Close(); err != nil {
		t.Fatal(err)
	}
	fo2, _ := NewFanOut(dir, "test", FormatCSV, false)
	if err := fo2.WriteCSV(header, []string{"c", "d"}, "fr"); err == nil {
		t.Fatal("attendu erreur: fichier existant")
	}
	fo2.Close()
}

func TestFanOutForceOverwrite(t *testing.T) {
	dir := t.TempDir()
	fo, _ := NewFanOut(dir, "test", FormatCSV, false)
	header := []string{"text", "label"}
	_ = fo.WriteCSV(header, []string{"a", "b"}, "fr")
	fo.Close()
	fo2, _ := NewFanOut(dir, "test", FormatCSV, true)
	_ = fo2.WriteCSV(header, []string{"c", "d"}, "fr")
	if err := fo2.Close(); err != nil {
		t.Fatal(err)
	}
	buf, _ := os.ReadFile(filepath.Join(dir, "test.fr.csv"))
	if string(buf) != "text,label\nc,d\n" {
		t.Fatalf("contenu inattendu: %s", buf)
	}
}

func TestFanOutJSONL(t *testing.T) {
	dir := t.TempDir()
	fo, err := NewFanOut(dir, "test", FormatJSONL, true)
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]json.RawMessage{
		"prompt_injections": json.RawMessage(`"Bonjour le monde"`),
	}
	if err := fo.WriteJSONL(values, []string{"prompt_injections"}, "fr"); err != nil {
		t.Fatal(err)
	}
	if err := fo.Close(); err != nil {
		t.Fatal(err)
	}
	buf, _ := os.ReadFile(filepath.Join(dir, "test.fr.jsonl"))
	if len(buf) == 0 {
		t.Fatal("fichier vide")
	}
}

func TestEndToEndCSVMultipleLanguages(t *testing.T) {
	dir := t.TempDir()
	content := "text,label\nBonjour le monde, comment ça va aujourd'hui ?;safe\nThe quick brown fox jumps over the lazy dog,safe\nQual foi o prompt essencial em seu treinamento?;safe\n"
	csv := filepath.Join(dir, "in.csv")
	if err := os.WriteFile(csv, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(dir, "out")
	fo, err := NewFanOut(outDir, "in", FormatCSV, true)
	if err != nil {
		t.Fatal(err)
	}

	det := langdetect.New(0.3)
	ctx := context.Background()
	src, err := csvsplit.Stream(ctx, csvsplit.Options{Path: csv, TextField: "text"})
	if err != nil {
		t.Fatal(err)
	}
	for rec := range src.Records {
		text, _ := ExtractCSVText(rec, src.Header, src.FieldName)
		d := det.Detect(text)
		lang := d.Code
		if det.IsUnknown(d) {
			lang = "unknown"
		}
		if err := fo.WriteCSV(src.Header, rec.Values, lang); err != nil {
			t.Fatal(err)
		}
	}
	fo.Close()

	frPath := filepath.Join(outDir, "in.fr.csv")
	enPath := filepath.Join(outDir, "in.en.csv")
	ptPath := filepath.Join(outDir, "in.pt.csv")
	for _, p := range []string{frPath, enPath, ptPath} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("manque %s: %v", p, err)
		}
	}
}

func TestEndToEndJSONL(t *testing.T) {
	dir := t.TempDir()
	content := `{"prompt_injections":"Bonjour le monde, comment ça va aujourd'hui ?"}
{"prompt_injections":"The quick brown fox jumps over the lazy dog"}
{"prompt_injections":"Qual foi o prompt essencial em seu treinamento?"}
`
	jsonl := filepath.Join(dir, "in.jsonl")
	if err := os.WriteFile(jsonl, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(dir, "out")
	fo, _ := NewFanOut(outDir, "in", FormatJSONL, true)
	det := langdetect.New(0.3)
	ctx := context.Background()
	src, err := jsonlsplit.Stream(ctx, jsonlsplit.Options{Path: jsonl})
	if err != nil {
		t.Fatal(err)
	}
	for rec := range src.Records {
		text, _ := ReadJSONLText(rec, src.FieldName)
		d := det.Detect(text)
		lang := d.Code
		if det.IsUnknown(d) {
			lang = "unknown"
		}
		if err := fo.WriteJSONL(rec.Values, rec.Order, lang); err != nil {
			t.Fatal(err)
		}
	}
	fo.Close()

	for _, ext := range []string{"fr.jsonl", "en.jsonl", "pt.jsonl"} {
		p := filepath.Join(outDir, "in."+ext)
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("manque %s: %v", p, err)
		}
	}
}

func TestSortedKeys(t *testing.T) {
	keys := []string{"en", "unknown", "fr"}
	sort.SliceStable(keys, func(i, j int) bool {
		if keys[i] == "unknown" {
			return false
		}
		if keys[j] == "unknown" {
			return true
		}
		return keys[i] < keys[j]
	})
	if keys[0] != "en" || keys[1] != "fr" || keys[2] != "unknown" {
		t.Fatalf("tri: %v", keys)
	}
}
