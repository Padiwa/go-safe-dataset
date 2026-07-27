package csvsplit

import (
	"bufio"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"

	"github.com/xolo/go-safe-dataset/internal/identify"
)

type Record struct {
	Values []string
}

type Source struct {
	Header    []string
	FieldName string
	Records   <-chan Record
	Errors    <-chan error
}

type Options struct {
	Path        string
	Delimiter   rune
	HasHeader   bool
	NoHeader    bool
	TextField   string
	CommentChar rune
	TrimSpaces  bool
	SampleLimit int
}

func SniffDelimiter(path string) (rune, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64*1024)
	line, err := r.ReadString('\n')
	if err != nil && err != io.EOF {
		return 0, err
	}
	if line == "" {
		return ',', nil
	}
	candidates := []rune{',', ';', '\t', '|'}
	best := rune(',')
	bestCount := 0
	bestConsistency := 0.0
	for _, c := range candidates {
		count := strings.Count(line, string(c))
		if count == 0 {
			continue
		}
		consistency := 0.0
		if count > 0 {
			consistency = 1.0
		}
		if count > bestCount || (count == bestCount && consistency > bestConsistency) {
			best = c
			bestCount = count
			bestConsistency = consistency
		}
	}
	return best, nil
}

func splitRune(s string) (field string, rest string, found bool) {
	inQuote := false
	for i, r := range s {
		if r == '"' {
			inQuote = !inQuote
			continue
		}
		if !inQuote && unicode.IsSpace(r) {
			return s[:i], s[i:], true
		}
	}
	return s, "", false
}

func detectHeader(path string, delim rune) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.Comma = delim
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	first, err := r.Read()
	if err != nil {
		return false, err
	}
	if len(first) <= 1 {
		if len(first) == 1 {
			values := make([]string, len(first))
			copy(values, first)
			if !identify.LooksLikeProse(values[0]) {
				return true, nil
			}
		}
		return false, nil
	}
	values := make([]string, len(first))
	copy(values, first)
	return identify.LooksLikeHeader(values), nil
}

func Stream(ctx context.Context, opts Options) (*Source, error) {
	f, err := os.Open(opts.Path)
	if err != nil {
		return nil, err
	}
	delim := opts.Delimiter
	if delim == 0 {
		delim, err = SniffDelimiter(opts.Path)
		if err != nil {
			f.Close()
			return nil, err
		}
	}
	hasHeader := opts.HasHeader
	if !opts.NoHeader && !opts.HasHeader {
		detected, err := detectHeader(opts.Path, delim)
		if err != nil {
			f.Close()
			return nil, err
		}
		hasHeader = detected
	}
	if opts.NoHeader {
		hasHeader = false
	}

	recCh := make(chan Record, 64)
	errCh := make(chan error, 1)

	header := []string{}
	var fieldName string

	if hasHeader {
		rf, err := os.Open(opts.Path)
		if err != nil {
			f.Close()
			return nil, err
		}
		rs := bufio.NewReader(rf)
		firstLine, _ := rs.ReadString('\n')
		rf.Close()
		csvReader := csv.NewReader(strings.NewReader(firstLine))
		csvReader.Comma = delim
		csvReader.LazyQuotes = true
		csvReader.FieldsPerRecord = -1
		row, err := csvReader.Read()
		if err != nil {
			f.Close()
			return nil, err
		}
		header = make([]string, len(row))
		for i, c := range row {
			header[i] = strings.TrimSpace(c)
		}
	}

	samples := []identify.FieldSample{}
	for i, h := range header {
		samples = append(samples, identify.FieldSample{Name: h, Index: i})
	}

	if len(samples) > 0 {
		limit := opts.SampleLimit
		if limit <= 0 {
			limit = 200
		}
		collected := 0
		sampleBuf := make([][]string, 0, limit)
		rs2, err := os.Open(opts.Path)
		if err != nil {
			f.Close()
			return nil, err
		}
		br := bufio.NewReader(rs2)
		if hasHeader {
			br.ReadString('\n')
		}
		cr := csv.NewReader(br)
		cr.Comma = delim
		cr.LazyQuotes = true
		cr.FieldsPerRecord = -1
		for collected < limit {
			row, err := cr.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				break
			}
			cp := append([]string(nil), row...)
			sampleBuf = append(sampleBuf, cp)
			collected++
		}
		rs2.Close()
		for i := range samples {
			for _, row := range sampleBuf {
				v := ""
				if i < len(row) {
					v = row[i]
				}
				samples[i].Values = append(samples[i].Values, v)
			}
		}
		fieldName, err = identify.ChooseField(samples, opts.TextField)
		if err != nil {
			f.Close()
			close(recCh)
			close(errCh)
			return nil, err
		}
	}

	r := csv.NewReader(f)
	r.Comma = delim
	r.LazyQuotes = true
	r.FieldsPerRecord = -1
	r.ReuseRecord = true
	if hasHeader {
		if _, err := r.Read(); err != nil {
			f.Close()
			return nil, fmt.Errorf("relecture en-tête: %w", err)
		}
	}

	go func() {
		defer f.Close()
		defer close(recCh)
		defer close(errCh)
		line := 0
		if hasHeader {
			line = 1
		}
		for {
			select {
			case <-ctx.Done():
				errCh <- ctx.Err()
				return
			default:
			}
			row, err := r.Read()
			if err == io.EOF {
				return
			}
			if err != nil {
				errCh <- fmt.Errorf("ligne %d: %w", line+1, err)
				return
			}
			line++
			if opts.TrimSpaces {
				for i := range row {
					row[i] = strings.TrimSpace(row[i])
				}
			}
			cp := append([]string(nil), row...)
			select {
			case recCh <- Record{Values: cp}:
			case <-ctx.Done():
				errCh <- ctx.Err()
				return
			}
		}
	}()

	return &Source{
		Header:    header,
		FieldName: fieldName,
		Records:   recCh,
		Errors:    errCh,
	}, nil
}

func RowHasField(row []string, fieldName string, header []string) (string, bool) {
	if len(header) == 0 {
		if fieldName == "" {
			if len(row) > 0 {
				return row[0], true
			}
			return "", false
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
